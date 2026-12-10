// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package scriptedinput

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"time"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/helper"
	"go.uber.org/zap"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/script"
)

const (
	defaultInterval = time.Minute
	maxLineBytes    = 1024 * 1024
)

// ScriptedInput executes a configured command and reads its stdout.
type ScriptedInput struct {
	logger *zap.Logger
	cancel context.CancelFunc
	done   chan struct{}
	cfg    Config
	helper.InputOperator
}

func (si *ScriptedInput) Start(_ operator.Persister) error {
	stanza := &si.cfg.Configuration.Stanza
	if stanza.IsDisabled() {
		return nil
	}
	if param := stanza.Params.Get("passAuth"); param != nil && param.Value != "" {
		return errors.New("scripted input passAuth requires a Splunk session and is unsupported")
	}

	interval := defaultInterval
	var once bool
	if param := stanza.Params.Get("interval"); param != nil {
		seconds, err := strconv.ParseFloat(param.Value, 64)
		if err != nil || math.IsNaN(seconds) || seconds >= float64(math.MaxInt64)/float64(time.Second) {
			return errors.New("scripted input interval must be a finite number of seconds")
		}
		if seconds < 0 && seconds != -1 {
			return errors.New("scripted input interval must be -1 or nonnegative")
		}
		once = seconds == -1
		interval = time.Duration(seconds * float64(time.Second))
	}
	command, err := script.DetermineCommandName(si.cfg.BaseDir, si.cfg.Input)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	si.cancel = cancel
	si.done = make(chan struct{})
	go si.run(ctx, command, interval, once)
	return nil
}

func (si *ScriptedInput) Stop() error {
	if si.cancel != nil {
		si.cancel()
		<-si.done
	}
	return nil
}

func (si *ScriptedInput) run(ctx context.Context, command string, interval time.Duration, once bool) {
	defer close(si.done)
	for ctx.Err() == nil {
		delay := interval
		if err := si.execute(ctx, command); err != nil && ctx.Err() == nil {
			si.logger.Error("Scripted input failed", zap.Error(err))
			delay = max(delay, time.Second)
		}
		if once {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (si *ScriptedInput) execute(ctx context.Context, command string) error {
	// The configured path is passed as the executable itself. No shell is used.
	cmd := exec.CommandContext(ctx, command) //nolint:gosec // The configuration explicitly selects a local executable.
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	defer func() { _ = stdout.Close() }()
	if err := cmd.Start(); err != nil {
		return err
	}
	// A descendant may inherit stdout. Closing the pipe on cancellation allows
	// shutdown even if that descendant still holds the write end.
	stopClose := context.AfterFunc(ctx, func() { _ = stdout.Close() })
	defer stopClose()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), maxLineBytes)
	for scanner.Scan() {
		event, err := si.NewEntry(scanner.Text())
		if err != nil {
			si.logger.Error("Failed to create scripted input record", zap.Error(err))
			continue
		}
		if err := si.Write(ctx, event); err != nil {
			si.logger.Error("Failed to deliver scripted input record", zap.Error(err))
		}
	}
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("read script stdout: %w", err)
	}
	return cmd.Wait()
}
