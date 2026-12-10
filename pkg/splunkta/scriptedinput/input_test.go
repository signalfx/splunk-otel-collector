// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package scriptedinput

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

func TestScriptedInputRunsOnceAtStartup(t *testing.T) {
	tf := testScriptInput(t, "printf '%s\\n' ran >> \"$0.calls\"")
	require.NoError(t, tf.Start(nil))
	t.Cleanup(func() { require.NoError(t, tf.Stop()) })
	select {
	case <-tf.done:
	case <-time.After(5 * time.Second):
		t.Fatal("startup script did not exit")
	}
	output, err := os.ReadFile(filepath.Join(tf.cfg.AppDir, "test.sh.calls"))
	require.NoError(t, err)
	require.Equal(t, "ran\n", string(output))
}

func TestScriptedInputStopCancelsRunningScript(t *testing.T) {
	tf := testScriptInput(t, "touch \"$0.calls\"\nexec sleep 300")
	require.NoError(t, tf.Start(nil))
	t.Cleanup(func() { require.NoError(t, tf.Stop()) })
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(tf.cfg.AppDir, "test.sh.calls"))
		return err == nil
	}, 5*time.Second, 20*time.Millisecond)

	stopped := make(chan error, 1)
	go func() { stopped <- tf.Stop() }()
	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("script did not stop")
	}
}

func testScriptInput(t *testing.T, body string) *ScriptedInput {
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
	input, err := config.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	return input.(*ScriptedInput)
}
