// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package monitorreceiver

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestResolveBlacklistPathCachesResultsWithinBatch(t *testing.T) {
	core, logs := observer.New(zap.DebugLevel)
	settings := componenttest.NewNopTelemetrySettings()
	settings.Logger = zap.New(core)
	built, err := newBlacklistOperator(nil).Build(settings)
	require.NoError(t, err)
	op := built.(*blacklistOperator)

	path := filepath.Join(t.TempDir(), "rotated.log")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	resolved, err := filepath.EvalSymlinks(path)
	require.NoError(t, err)
	firstBatch := make(map[string]string)
	require.Equal(t, resolved, op.resolveFilePath(path, firstBatch))
	require.NoError(t, os.Remove(path))
	require.Equal(t, resolved, op.resolveFilePath(path, firstBatch))

	secondBatch := make(map[string]string)
	require.Empty(t, op.resolveFilePath(path, secondBatch))
	require.Empty(t, op.resolveFilePath(path, secondBatch))
	require.Equal(t, 1, logs.FilterMessage("Dropping monitor events because the file path could not be resolved").Len())

	require.NoError(t, os.WriteFile(path, nil, 0o600))
	require.Empty(t, op.resolveFilePath(path, secondBatch))
	require.Equal(t, resolved, op.resolveFilePath(path, nil))
}
