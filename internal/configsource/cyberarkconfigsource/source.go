// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cyberarkconfigsource

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"time"

	"go.opentelemetry.io/collector/confmap"
	"go.uber.org/zap"

	"github.com/signalfx/splunk-otel-collector/internal/configsource"
)

const (
	defaultSelectorField = "Password"
	initialRetryDelay    = 5 * time.Second
	initialResolveBudget = 45 * time.Second
	maxPollBackoff       = 5 * time.Minute
)

type errBadSelector struct{ error }

type retriever interface {
	retrieve(context.Context) (map[string]string, error)
}

type cyberarkConfigSource struct {
	retriever    retriever
	logger       *zap.Logger
	fields       map[string]string
	selected     map[string]struct{}
	pollInterval time.Duration
	timeout      time.Duration
	mu           sync.Mutex
	autoRefresh  bool
	watching     bool
}

func newConfigSource(ctx context.Context, cfg *Config, logger *zap.Logger) (configsource.ConfigSource, error) {
	r, err := newRetriever(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = zap.NewNop()
	}
	return &cyberarkConfigSource{
		logger:       logger.With(zap.String("retrieval_mode", cfg.RetrievalMode)),
		retriever:    r,
		autoRefresh:  cfg.AutoRefresh,
		pollInterval: cfg.PollInterval,
		timeout:      cfg.Timeout,
	}, nil
}

func newRetriever(ctx context.Context, cfg *Config) (retriever, error) {
	switch cfg.RetrievalMode {
	case retrievalModeCP:
		return newCPRetriever(cfg), nil
	case retrievalModeCCP:
		return newCCPRetriever(ctx, cfg)
	default:
		return nil, &errUnsupportedMode{errors.New("retrieval_mode must be cp or ccp")}
	}
}

// LiteralStringValues opts out of YAML and environment expansion for account properties.
func (*cyberarkConfigSource) LiteralStringValues() {}

func (c *cyberarkConfigSource) Retrieve(ctx context.Context, selector string, _ *confmap.Conf, watcher confmap.WatcherFunc) (*confmap.Retrieved, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := selector
	if key == "" {
		key = defaultSelectorField
	}
	if c.fields == nil {
		fields, err := c.initialFetch(ctx)
		if err != nil {
			c.closeIdleConnections()
			return nil, err
		}
		c.fields = fields
	}
	value, ok := c.fields[key]
	if !ok {
		if !c.watching {
			c.closeIdleConnections()
		}
		return nil, &errBadSelector{errors.New("requested CyberArk field has no value")}
	}

	var closeFunc confmap.CloseFunc
	if c.autoRefresh && watcher != nil {
		if c.selected == nil {
			c.selected = map[string]struct{}{}
		}
		c.selected[key] = struct{}{}
		if !c.watching {
			c.watching = true
			// A watch lasts until Close, beyond the initial request's deadline.
			closeFunc = c.startPolling(context.WithoutCancel(ctx), watcher)
		}
	} else if !c.watching {
		c.closeIdleConnections()
	}
	return confmap.NewRetrieved(value, confmap.WithRetrievedClose(closeFunc))
}

func (c *cyberarkConfigSource) closeIdleConnections() {
	if transport, ok := c.retriever.(interface{ closeIdleConnections() }); ok {
		transport.closeIdleConnections()
	}
}

func (c *cyberarkConfigSource) fetch(ctx context.Context) (map[string]string, error) {
	timeout := c.timeout
	if timeout == 0 {
		timeout = defaultTimeout
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fields, err := c.retriever.retrieve(requestCtx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if requestCtx.Err() != nil {
		return nil, &retrievalError{kind: failureTransient}
	}
	if err != nil {
		return nil, retrievalFailure(err)
	}
	if fields[defaultSelectorField] == "" {
		return nil, &retrievalError{kind: failureResponse}
	}
	return fields, nil
}

func (c *cyberarkConfigSource) initialFetch(ctx context.Context) (map[string]string, error) {
	ctx, cancel := context.WithTimeout(ctx, initialResolveBudget)
	defer cancel()
	fields, err := c.fetch(ctx)
	if err == nil || ctx.Err() != nil {
		return fields, err
	}
	failure := retrievalFailure(err)
	if failure.kind != failureRotation && failure.kind != failureTransient {
		return nil, err
	}
	delay := max(initialRetryDelay, failure.retryAfter)
	deadline, _ := ctx.Deadline()
	if time.Until(deadline) <= delay {
		return nil, err
	}
	c.logRetry(failure, delay)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		fields, err = c.fetch(ctx)
		if err == nil {
			c.logger.Info("CyberArk retrieval recovered")
		}
		return fields, err
	}
}

func (c *cyberarkConfigSource) logRetry(failure *retrievalError, delay time.Duration) {
	fields := []zap.Field{
		zap.String("category", string(failure.kind)),
		zap.Duration("retry_delay", delay),
	}
	if failure.operation != "" {
		fields = append(fields, zap.String("operation", failure.operation))
	}
	if failure.code != "" {
		fields = append(fields, zap.String("cyberark_code", failure.code))
	}
	if failure.status != 0 {
		fields = append(fields, zap.Int("http_status", failure.status))
	}
	c.logger.Error("CyberArk retrieval failed, retry scheduled", fields...)
}

func (c *cyberarkConfigSource) startPolling(ctx context.Context, watcher confmap.WatcherFunc) confmap.CloseFunc {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer c.closeIdleConnections()
		c.poll(ctx, watcher)
	}()
	return func(ctx context.Context) error {
		cancel()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (c *cyberarkConfigSource) poll(ctx context.Context, watcher confmap.WatcherFunc) {
	timer := time.NewTimer(c.pollInterval)
	defer timer.Stop()
	var delay time.Duration
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		latest, err := c.fetch(ctx)
		var changed bool
		if err == nil {
			changed, err = c.compare(latest)
		}
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failure := retrievalFailure(err)
			delay = c.nextRetry(delay, failure)
			jitter := min(delay/5, max(c.pollInterval, maxPollBackoff)-delay)
			// #nosec G404 -- jitter spreads credential polling and has no cryptographic role.
			wait := max(delay+rand.N(jitter+1), failure.retryAfter)
			c.logRetry(failure, wait)
			timer.Reset(wait)
			continue
		}
		if delay != 0 {
			c.logger.Info("CyberArk retrieval recovered")
			delay = 0
		}
		if changed {
			watcher(&confmap.ChangeEvent{})
			return
		}
		timer.Reset(c.pollInterval)
	}
}

func (c *cyberarkConfigSource) compare(latest map[string]string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	changed := false
	for key := range c.selected {
		v, ok := latest[key]
		if !ok {
			return false, &retrievalError{kind: failureProperty}
		}
		changed = changed || v != c.fields[key]
	}
	return changed, nil
}

func (c *cyberarkConfigSource) nextRetry(previous time.Duration, failure *retrievalError) time.Duration {
	if failure.kind == failureRotation && previous == 0 {
		return min(c.pollInterval, initialRetryDelay)
	}
	ceiling := max(c.pollInterval, maxPollBackoff)
	return max(c.pollInterval, min(previous, ceiling/2)*2)
}
