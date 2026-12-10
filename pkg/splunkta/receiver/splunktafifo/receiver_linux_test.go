// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package splunktafifo

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"
	"golang.org/x/sys/unix"
)

func TestFIFOReadsSuccessiveWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "feed.pipe")
	require.NoError(t, unix.Mkfifo(path, 0o600))
	sink := &consumertest.LogsSink{}
	factory := NewFactory()
	receiver, err := factory.CreateLogs(t.Context(), receivertest.NewNopSettings(factory.Type()), &Config{
		Path: path, Host: "EXPR(example)", Index: "test-index", Sourcetype: "test-type",
	}, sink)
	require.NoError(t, err)
	require.NoError(t, receiver.Start(t.Context(), componenttest.NewNopHost()))
	t.Cleanup(func() {
		require.NoError(t, receiver.Shutdown(t.Context()))
	})
	for _, line := range []string{" first writer \n", "second writer\n"} {
		writer, openErr := os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK, 0)
		require.NoError(t, openErr)
		_, err = writer.WriteString(line)
		require.NoError(t, err)
		require.NoError(t, writer.Close())
	}
	require.Eventually(t, func() bool {
		return sink.LogRecordCount() == 2
	}, 5*time.Second, 10*time.Millisecond)
	var got []string
	for _, logs := range sink.AllLogs() {
		for _, r := range logs.ResourceLogs().All() {
			for _, scope := range r.ScopeLogs().All() {
				for _, record := range scope.LogRecords().All() {
					got = append(got, record.Body().Str())
					require.Equal(t, map[string]any{
						"com.splunk.source": path, "host.name": "EXPR(example)",
						"com.splunk.index": "test-index", "com.splunk.sourcetype": "test-type",
					}, record.Attributes().AsRaw())
				}
			}
		}
	}
	require.Equal(t, []string{" first writer ", "second writer"}, got)
	after, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), after.Mode().Perm())
}

func TestFIFORejectsNonPipePaths(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "regular")
	require.NoError(t, os.WriteFile(regular, nil, 0o640))
	pipe := filepath.Join(dir, "pipe")
	require.NoError(t, unix.Mkfifo(pipe, 0o600))
	link := filepath.Join(dir, "link")
	require.NoError(t, os.Symlink(pipe, link))
	factory := NewFactory()
	for _, path := range []string{regular, link, filepath.Join(dir, "missing")} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			receiver, err := factory.CreateLogs(t.Context(), receivertest.NewNopSettings(factory.Type()), &Config{
				Path: path,
			}, consumertest.NewNop())
			require.NoError(t, err)
			require.Error(t, receiver.Start(t.Context(), componenttest.NewNopHost()))
			require.NoError(t, receiver.Shutdown(t.Context()))
		})
	}
	after, err := os.Stat(regular)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o640), after.Mode().Perm())
}
