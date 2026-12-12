// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package splunktafifo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/input/namedpipe"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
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
	for _, path := range []string{regular, link} {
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

func TestFIFOOpensAfterCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "delayed.pipe")
	sink := &consumertest.LogsSink{}
	factory := NewFactory()
	r, err := factory.CreateLogs(t.Context(), receivertest.NewNopSettings(factory.Type()), &Config{
		Path: path, Index: "test-index",
	}, sink)
	require.NoError(t, err)

	startCtx, cancel := context.WithCancel(t.Context())
	require.NoError(t, r.Start(startCtx, componenttest.NewNopHost()))
	cancel()
	t.Cleanup(func() {
		ctx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		require.NoError(t, r.Shutdown(ctx))
	})

	require.NoError(t, unix.Mkfifo(path, 0o600))
	var writer *os.File
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var openErr error
		writer, openErr = os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK, 0)
		require.NoError(c, openErr)
	}, 5*time.Second, 10*time.Millisecond)
	_, err = writer.WriteString("created after startup\n")
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	require.Eventually(t, func() bool { return sink.LogRecordCount() == 1 }, 5*time.Second, 10*time.Millisecond)
	record := sink.AllLogs()[0].ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0)
	require.Equal(t, "created after startup", record.Body().Str())
	require.Equal(t, map[string]any{"com.splunk.source": path, "com.splunk.index": "test-index"}, record.Attributes().AsRaw())
}

func TestFIFOStopsWaitingOnShutdown(t *testing.T) {
	path := filepath.Join(t.TempDir(), "absent.pipe")
	factory := NewFactory()
	r, err := factory.CreateLogs(t.Context(), receivertest.NewNopSettings(factory.Type()), &Config{Path: path}, consumertest.NewNop())
	require.NoError(t, err)
	require.NoError(t, r.Start(t.Context(), componenttest.NewNopHost()))
	require.ErrorContains(t, r.Start(t.Context(), componenttest.NewNopHost()), "already running")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, r.Shutdown(ctx))
	require.NoError(t, r.Shutdown(ctx))
	require.NoFileExists(t, path)
}

func TestFIFOOversizedLineKeepsSuffix(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oversized.pipe")
	require.NoError(t, unix.Mkfifo(path, 0o600))
	sink := &consumertest.LogsSink{}
	factory := NewFactory()
	set := receivertest.NewNopSettings(factory.Type())
	core, observed := observer.New(zap.WarnLevel)
	set.Logger = zap.New(core)
	r, err := factory.CreateLogs(t.Context(), set, &Config{Path: path}, sink)
	require.NoError(t, err)
	require.NoError(t, r.Start(t.Context(), componenttest.NewNopHost()))
	t.Cleanup(func() {
		require.NoError(t, r.Shutdown(context.Background()))
	})

	writer, err := os.OpenFile(path, os.O_WRONLY|unix.O_NONBLOCK, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = writer.Close() })
	require.NoError(t, writer.SetWriteDeadline(time.Now().Add(8*time.Second)))
	_, err = writer.WriteString(strings.Repeat("x", namedpipe.DefaultMaxLogSize) + "suffix\nnormal line\n")
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	require.Eventually(t, func() bool { return sink.LogRecordCount() == 2 }, 5*time.Second, 10*time.Millisecond)
	var got []string
	for _, logs := range sink.AllLogs() {
		for _, resources := range logs.ResourceLogs().All() {
			for _, scope := range resources.ScopeLogs().All() {
				for _, record := range scope.LogRecords().All() {
					got = append(got, record.Body().Str())
				}
			}
		}
	}
	require.Equal(t, []string{"suffix", "normal line"}, got)
	messages := observed.FilterMessage("error processing named pipe").All()
	require.Len(t, messages, 1)
	require.Equal(t, path, messages[0].ContextMap()["fifo"])
	require.Contains(t, messages[0].ContextMap()["error"], "token too long")
}
