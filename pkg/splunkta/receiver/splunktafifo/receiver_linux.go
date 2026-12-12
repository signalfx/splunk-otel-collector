// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package splunktafifo

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/adapter"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/input/namedpipe"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/receiver"
	"go.uber.org/zap"
	"golang.org/x/sys/unix"
)

const fifoRetryInterval = time.Second

var errFIFOMissing = errors.New("FIFO path does not exist")

type fifoReceiver struct {
	next     consumer.Logs
	running  receiver.Logs
	stopWait context.CancelFunc
	waitDone chan struct{}
	cfg      Config
	settings receiver.Settings
}

func createLogs(_ context.Context, set receiver.Settings, cfg component.Config, next consumer.Logs) (receiver.Logs, error) {
	c := cfg.(*Config)
	if err := c.Validate(); err != nil {
		return nil, err
	}
	set.Logger = set.Logger.With(zap.String("fifo", c.Path))
	return &fifoReceiver{cfg: *c, settings: set, next: next}, nil
}

func (r *fifoReceiver) Start(ctx context.Context, host component.Host) error {
	if r.waitDone != nil || r.running != nil {
		return errors.New("FIFO receiver is already running")
	}
	running, err := r.startFIFO(ctx, host)
	if !errors.Is(err, errFIFOMissing) {
		r.running = running
		return err
	}

	r.settings.Logger.Warn("FIFO is missing; waiting for the pipe to be created")
	waitCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	r.stopWait = cancel
	r.waitDone = make(chan struct{})
	go r.waitForFIFO(waitCtx, host)
	return nil
}

func (r *fifoReceiver) waitForFIFO(ctx context.Context, host component.Host) {
	defer close(r.waitDone)
	ticker := time.NewTicker(fifoRetryInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if ctx.Err() != nil {
				return
			}
			running, err := r.startFIFO(ctx, host)
			if errors.Is(err, errFIFOMissing) {
				continue
			}
			if err != nil {
				r.settings.Logger.Error("Could not start FIFO receiver", zap.Error(err))
			}
			r.running = running
			return
		}
	}
}

func (r *fifoReceiver) startFIFO(ctx context.Context, host component.Host) (receiver.Logs, error) {
	// Anchor the existing FIFO before the upstream operator checks, chmods,
	// and opens its path. All three operations then target the same inode.
	fd, err := unix.Open(r.cfg.Path, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return nil, errFIFOMissing
	}
	if err != nil {
		return nil, fmt.Errorf("open FIFO %q: %w", r.cfg.Path, err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, fmt.Errorf("stat FIFO %q: %w", r.cfg.Path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFIFO {
		return nil, fmt.Errorf("path %q is not a named pipe", r.cfg.Path)
	}

	input := namedpipe.NewConfig()
	input.Path = fmt.Sprintf("/proc/self/fd/%d", fd)
	input.Permissions = st.Mode & 0o777
	input.Encoding = "utf-8"
	input.TrimConfig.PreserveLeading = true
	input.TrimConfig.PreserveTrailing = true

	next, err := consumer.NewLogs(r.consumeLogs)
	if err != nil {
		return nil, err
	}
	factory := adapter.NewFactory(fifoStanza{input: input}, component.StabilityLevelAlpha)
	logs, err := factory.CreateLogs(ctx, r.settings, &r.cfg, next)
	if err != nil {
		return nil, err
	}
	if err := logs.Start(ctx, host); err != nil {
		return nil, errors.Join(fmt.Errorf("start FIFO %q: %w", r.cfg.Path, err), logs.Shutdown(ctx))
	}
	return logs, nil
}

func (r *fifoReceiver) Shutdown(ctx context.Context) error {
	if r.waitDone != nil {
		r.stopWait()
		select {
		case <-r.waitDone:
			r.waitDone = nil
			r.stopWait = nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if r.running == nil {
		return nil
	}
	running := r.running
	r.running = nil
	return running.Shutdown(ctx)
}

func (r *fifoReceiver) consumeLogs(ctx context.Context, logs plog.Logs) error {
	source := r.cfg.Source
	if source == "" {
		source = r.cfg.Path
	}
	metadata := map[string]string{
		"com.splunk.source":     source,
		"com.splunk.sourcetype": r.cfg.Sourcetype,
		"com.splunk.index":      r.cfg.Index,
		"host.name":             r.cfg.Host,
	}
	for _, resource := range logs.ResourceLogs().All() {
		for _, scope := range resource.ScopeLogs().All() {
			for _, record := range scope.LogRecords().All() {
				for name, value := range metadata {
					if value != "" {
						record.Attributes().PutStr(name, value)
					}
				}
			}
		}
	}
	return r.next.ConsumeLogs(ctx, logs)
}

type fifoStanza struct {
	input *namedpipe.Config
}

func (fifoStanza) Type() component.Type                  { return component.MustNewType(TypeStr) }
func (fifoStanza) CreateDefaultConfig() component.Config { return &Config{} }

func (f fifoStanza) InputConfig(component.Config) operator.Config {
	return operator.NewConfig(f.input)
}

func (fifoStanza) BaseConfig(component.Config) adapter.BaseConfig {
	return adapter.BaseConfig{}
}
