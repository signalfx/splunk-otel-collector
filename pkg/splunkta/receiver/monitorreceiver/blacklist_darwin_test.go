// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package monitorreceiver

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/entry"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/fileconsumer/attrs"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
)

func TestGlobalBlacklistRespectsVolumeCaseSensitivity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "Private.log")
	require.NoError(t, os.WriteFile(path, nil, 0o600))
	_, err := os.Stat(filepath.Join(dir, "private.log"))
	caseSensitive := errors.Is(err, os.ErrNotExist)
	if !caseSensitive {
		require.NoError(t, err)
	}
	t.Logf("case-sensitive test directory: %t", caseSensitive)

	resolved, err := filepath.EvalSymlinks(path)
	require.NoError(t, err)
	for _, tt := range []struct {
		prefix  string
		allowed bool
	}{
		{"Private", false},
		{"private", caseSensitive},
	} {
		t.Run(tt.prefix, func(t *testing.T) {
			built, err := newBlacklistOperator([]string{filepath.Join(dir, tt.prefix)}).Build(componenttest.NewNopTelemetrySettings())
			require.NoError(t, err)
			op := built.(*blacklistOperator)
			e := &entry.Entry{Attributes: map[string]any{attrs.LogFilePath: path, attrs.LogFilePathResolved: resolved}}
			require.Equal(t, tt.allowed, op.allowed(e, nil))
		})
	}
}
