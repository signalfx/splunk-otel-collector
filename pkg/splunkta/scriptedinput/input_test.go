// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package scriptedinput

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/entry"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/helper"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/testutil"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

func TestParseInterval(t *testing.T) {
	interval, err := parseInterval(nil)
	require.NoError(t, err)
	require.Equal(t, time.Minute, interval)

	for _, tc := range []struct {
		value string
		err   string
		want  time.Duration
	}{
		{value: "-1", want: -time.Second},
		{value: "0"},
		{value: "1.25", want: 1250 * time.Millisecond},
		{value: "-0.001", err: "-1 or nonnegative"},
		{value: "NaN", err: "finite number"},
		{value: "-Inf", err: "finite number"},
		{value: "+Inf", err: "finite number"},
		{value: "9223372036.854776", err: "supported range"},
		{value: "ten", err: "finite number"},
		{value: "", err: "finite number"},
	} {
		t.Run(strconv.Quote(tc.value), func(t *testing.T) {
			got, err := parseInterval(&conf.Param{Value: tc.value})
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestScriptedInputStartValidation(t *testing.T) {
	for _, tc := range []struct {
		param conf.Param
		err   string
	}{
		{param: conf.Param{Name: "interval", Value: "NaN"}, err: "interval must be a finite number"},
		{param: conf.Param{Name: "passAuth", Value: "session-user"}, err: "passAuth requires a Splunk session"},
	} {
		t.Run(tc.param.Name, func(t *testing.T) {
			si := &ScriptedInput{}
			si.cfg.Configuration.Stanza = conf.Stanza{
				Name:   "script://./test.sh",
				Params: conf.Params{tc.param},
			}
			err := si.Start(nil)
			require.ErrorContains(t, err, "scripted input script://./test.sh: "+tc.err)
			require.NotContains(t, err.Error(), tc.param.Value)
			require.Nil(t, si.done)
		})
	}
}

func TestScriptedInputDisabled(t *testing.T) {
	for _, disabled := range []string{"1", "true"} {
		t.Run(disabled, func(t *testing.T) {
			si := &ScriptedInput{}
			si.cfg.Configuration.Stanza = conf.Stanza{
				Name: "script://./missing.sh",
				Params: conf.Params{
					{Name: "disabled", Value: disabled},
					{Name: "interval", Value: "invalid"},
					{Name: "passAuth", Value: "unsupported"},
				},
			}
			require.NoError(t, si.Start(nil))
			require.Nil(t, si.done)
			require.NoError(t, si.Stop())
		})
	}
}

func TestScriptedInputRunsOnceAtStartup(t *testing.T) {
	cfg := testScriptConfig(t, `printf '\nfirst\n\n second \n'
printf '%s\n' ran >> "$0.calls"`)
	cfg.Attributes = map[string]helper.ExprStringConfig{"source": "script-stdout"}
	o, err := cfg.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	si := o.(*ScriptedInput)
	output := testutil.NewFakeOutput(t)
	si.OutputOperators = []operator.Operator{output}

	require.NoError(t, si.Start(nil))
	t.Cleanup(func() { stopScript(t, si) })
	waitForCompletion(t, si)

	calls, err := os.ReadFile(filepath.Join(si.cfg.AppDir, "test.sh.calls"))
	require.NoError(t, err)
	require.Equal(t, "ran\n", string(calls))
	require.Len(t, output.Received, 2)
	for _, body := range []string{"first", " second "} {
		record := <-output.Received
		require.Equal(t, body, record.Body)
		require.Equal(t, "script-stdout", record.Attributes["source"])
	}
}

func TestScriptedInputDrainsNormalExitDespiteBackpressure(t *testing.T) {
	cfg := testScriptConfig(t, `printf 'first\n'
while [ ! -f "$0.continue" ]; do sleep 0.01; done
printf 'middle\n'
sleep 0.2
printf 'last\n'
touch "$0.exited"`)
	o, err := cfg.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	si := o.(*ScriptedInput)
	output := &blockingOutput{FakeOutput: testutil.NewFakeOutput(t), release: make(chan struct{})}
	si.OutputOperators = []operator.Operator{output}

	const grace = 100 * time.Millisecond
	command := filepath.Join(cfg.AppDir, "test.sh")
	finished := make(chan error, 1)
	ctx := t.Context()
	go func() { finished <- si.execute(ctx, command, grace) }()
	output.ExpectBody(t, "first")
	require.NoError(t, os.WriteFile(command+".continue", nil, 0o600))
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(command + ".exited")
		return statErr == nil
	}, 5*time.Second, 20*time.Millisecond)

	// Keep the first downstream write blocked past the shutdown grace, even
	// though the script has already written the final records and exited.
	select {
	case err := <-finished:
		t.Fatalf("script finished while its output was blocked: %v", err)
	case <-time.After(3 * grace):
	}
	close(output.release)
	output.ExpectBody(t, "middle")
	output.ExpectBody(t, "last")
	select {
	case err := <-finished:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("script did not finish after downstream resumed")
	}
}

type blockingOutput struct {
	*testutil.FakeOutput
	release chan struct{}
}

func (o *blockingOutput) Process(ctx context.Context, record *entry.Entry) error {
	if err := o.FakeOutput.Process(ctx, record); err != nil {
		return err
	}
	select {
	case <-o.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestScriptedInputShutdownLetsTermHandlerWrite(t *testing.T) {
	cfg := testScriptConfig(t, `set -e
trap 'printf "cleanup\n"; touch "$0.stopped"; exit 0' TERM
touch "$0.ready"
while :; do sleep 0.1; done`)
	o, err := cfg.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	si := o.(*ScriptedInput)
	output := testutil.NewFakeOutput(t)
	si.OutputOperators = []operator.Operator{output}

	require.NoError(t, si.Start(nil))
	t.Cleanup(func() { stopScript(t, si) })
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(si.cfg.AppDir, "test.sh.ready"))
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)

	stopScript(t, si)
	require.FileExists(t, filepath.Join(si.cfg.AppDir, "test.sh.stopped"))
	output.ExpectBody(t, "cleanup")
}

func TestScriptedInputShutdownBoundsChildAndInheritedStdout(t *testing.T) {
	cfg := testScriptConfig(t, `trap '' TERM
sleep 30 &
printf '%d\n' "$!" > "$0.child"
wait`)
	o, err := cfg.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	si := o.(*ScriptedInput)

	require.NoError(t, si.Start(nil))
	t.Cleanup(func() { stopScript(t, si) })
	var pid int
	require.Eventually(t, func() bool {
		content, readErr := os.ReadFile(filepath.Join(si.cfg.AppDir, "test.sh.child"))
		if readErr == nil && len(content) != 0 && content[len(content)-1] == '\n' {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(content)))
		}
		return pid > 0
	}, 5*time.Second, 20*time.Millisecond)
	child, err := os.FindProcess(pid)
	require.NoError(t, err)
	t.Cleanup(func() { _ = child.Kill() })

	started := time.Now()
	stopScript(t, si)
	require.GreaterOrEqual(t, time.Since(started), shutdownGraceTime)
}

func TestScriptedInputOversizedRecordRetriesWithBackoff(t *testing.T) {
	cfg := testScriptConfig(t, `if [ -f "$0.calls" ]; then
  printf 'recovered\n'
  exec sleep 30
fi
touch "$0.calls"
head -c 1048577 /dev/zero | tr '\000' x
exec sleep 30`)
	cfg.Configuration.Stanza.Params = conf.Params{{Name: "interval", Value: "0"}}
	settings := componenttest.NewNopTelemetrySettings()
	core, logs := observer.New(zap.ErrorLevel)
	settings.Logger = zap.New(core)
	o, err := cfg.Build(settings)
	require.NoError(t, err)
	si := o.(*ScriptedInput)
	output := testutil.NewFakeOutput(t)
	si.OutputOperators = []operator.Operator{output}

	require.NoError(t, si.Start(nil))
	t.Cleanup(func() { stopScript(t, si) })
	select {
	case record := <-output.Received:
		require.Equal(t, "recovered", record.Body)
	case <-time.After(10 * time.Second):
		t.Fatal("script never retried")
	}
	failures := logs.FilterMessage("Scripted input failed").All()
	require.Len(t, failures, 1)
	failure := failures[0]
	require.Equal(t, cfg.Configuration.Stanza.Name, failure.ContextMap()["input"])
	require.Contains(t, failure.ContextMap()["error"], "read script stdout: bufio.Scanner: token too long")
	require.GreaterOrEqual(t, time.Since(failure.Time), time.Second)
}

func TestScriptedInputStartFailureRedactsCommandArguments(t *testing.T) {
	cfg := NewConfig()
	cfg.AppDir = t.TempDir()
	cfg.Configuration.Stanza = conf.Stanza{
		Name:   "script://./test.sh --token=some-secret",
		Params: conf.Params{{Name: "interval", Value: "-1"}},
	}
	settings := componenttest.NewNopTelemetrySettings()
	core, logs := observer.New(zap.ErrorLevel)
	settings.Logger = zap.New(core)
	o, err := cfg.Build(settings)
	require.NoError(t, err)
	si := o.(*ScriptedInput)
	require.NoError(t, si.Start(nil))
	t.Cleanup(func() { stopScript(t, si) })
	waitForCompletion(t, si)

	failures := logs.FilterMessage("Scripted input failed").All()
	require.Len(t, failures, 1)
	details := failures[0].ContextMap()
	require.Regexp(t, `^script://<[0-9a-f]{8}>$`, details["input"])
	require.Contains(t, details["error"], "start executable")
	require.NotContains(t, details["error"], "some-secret")
}

func stopScript(t *testing.T, si *ScriptedInput) {
	t.Helper()
	stopped := make(chan error, 1)
	go func() { stopped <- si.Stop() }()
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-time.After(shutdownGraceTime + 5*time.Second):
		t.Fatal("script did not stop")
	}
}

func waitForCompletion(t *testing.T, si *ScriptedInput) {
	t.Helper()
	select {
	case <-si.done:
	case <-time.After(shutdownGraceTime + 5*time.Second):
		t.Fatal("script did not finish")
	}
}

func testScriptConfig(t *testing.T, body string) *Config {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fixture requires a Unix shell")
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "test.sh"), []byte("#!/bin/sh\n"+body+"\n"), 0o700))

	config := NewConfig()
	config.AppDir = dir
	config.Configuration.Stanza = conf.Stanza{
		Name:   "script://./test.sh",
		Params: conf.Params{{Name: "interval", Value: "-1"}},
	}
	return config
}
