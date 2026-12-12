// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package scriptedinput

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/helper"
	"go.uber.org/zap"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/script"
)

const (
	defaultInterval   = time.Minute
	runOnce           = -time.Second
	shutdownGraceTime = 5 * time.Second
	maxLineBytes      = 1024 * 1024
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
	name := scriptInputName(stanza.Name)
	if param := stanza.Params.Get("passAuth"); param != nil && param.Value != "" {
		return fmt.Errorf("scripted input %s: passAuth requires a Splunk session and is unsupported", name)
	}

	interval, err := parseInterval(stanza.Params.Get("interval"))
	if err != nil {
		return fmt.Errorf("scripted input %s: %w", name, err)
	}
	command, err := script.DetermineCommandName(si.cfg.BaseDir, si.cfg.Input)
	if err != nil {
		if name != stanza.Name {
			return fmt.Errorf("scripted input %s: cannot resolve executable path", name)
		}
		return fmt.Errorf("scripted input %s: %w", name, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	si.cancel = cancel
	si.done = make(chan struct{})
	go si.run(ctx, command, interval)
	return nil
}

// Script stanzas can contain arguments. Use a stable reference for targets that
// contain whitespace to keep arguments and their values out of diagnostics.
func scriptInputName(name string) string {
	if strings.IndexFunc(name, unicode.IsSpace) < 0 {
		return name
	}
	id := sha256.Sum256([]byte(name))
	return fmt.Sprintf("script://<%x>", id[:4])
}

func parseInterval(param *conf.Param) (time.Duration, error) {
	if param == nil {
		return defaultInterval, nil
	}
	seconds, err := strconv.ParseFloat(param.Value, 64)
	nanos := seconds * float64(time.Second)
	if err != nil || math.IsNaN(nanos) || math.IsInf(nanos, 0) || nanos >= float64(math.MaxInt64) {
		return 0, errors.New("interval must be a finite number of seconds within the supported range")
	}
	if seconds < 0 && seconds != -1 {
		return 0, errors.New("interval must be -1 or nonnegative")
	}
	return time.Duration(nanos), nil
}

func (si *ScriptedInput) Stop() error {
	if si.cancel != nil {
		si.cancel()
		<-si.done
	}
	return nil
}

func (si *ScriptedInput) run(ctx context.Context, command string, interval time.Duration) {
	defer close(si.done)
	for ctx.Err() == nil {
		delay := interval
		if err := si.execute(ctx, command, shutdownGraceTime); err != nil && ctx.Err() == nil {
			si.logger.Error("Scripted input failed", zap.Error(err))
			delay = max(delay, time.Second)
		}
		if interval == runOnce {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func (si *ScriptedInput) execute(ctx context.Context, command string, grace time.Duration) error {
	stdout, writer, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("open script stdout pipe: %w", err)
	}
	defer func() { _ = stdout.Close() }()

	// Use an owned pipe so reaping an exited script cannot interrupt reading
	// stdout, including when downstream is temporarily blocked.
	cmd := exec.CommandContext(ctx, command) //nolint:gosec // The configuration explicitly selects a local executable.
	cmd.Cancel = nil
	cmd.Stdout = writer
	err = cmd.Start()
	_ = writer.Close()
	if err != nil {
		// Both start error types can contain the executable path, including
		// any unsupported arguments appended to the stanza target.
		var pathErr *os.PathError
		var execErr *exec.Error
		switch {
		case errors.As(err, &pathErr):
			err = pathErr.Err
		case errors.As(err, &execErr):
			err = execErr.Err
		}
		return fmt.Errorf("start executable: %w", err)
	}
	finished := make(chan struct{})
	stopShutdown := context.AfterFunc(ctx, func() {
		_ = terminateProcess(cmd.Process)
		select {
		case <-finished:
		case <-time.After(grace):
			_ = cmd.Process.Kill()
			// A descendant can still hold the write end open after the script exits.
			_ = stdout.Close()
		}
	})
	defer func() {
		close(finished)
		stopShutdown()
	}()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 4096), maxLineBytes)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		event, err := si.NewEntry(line)
		if err != nil {
			si.logger.Error("Failed to create scripted input record", zap.Error(err))
			continue
		}
		if err := si.Write(ctx, event); err != nil {
			si.logger.Error("Failed to deliver scripted input record", zap.Error(err))
		}
	}
	if readErr := scanner.Err(); readErr != nil && ctx.Err() == nil {
		_ = cmd.Process.Kill()
		<-done
		return fmt.Errorf("read script stdout: %w", readErr)
	}
	return <-done
}
