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
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func joinCPFields(values ...string) []byte {
	return []byte(strings.Join(values, outputDelimiter) + "\n")
}

func TestCPRetriever(t *testing.T) {
	query := "Safe=db;Address=db.example;VirtualUsername=collector"
	r := newCPRetriever(&Config{AppID: "collector", Query: query, Reason: "monitoring"})
	r.runner = func(_ context.Context, name string, args ...string) ([]byte, error) {
		assert.Equal(t, defaultBinaryPath, name)
		assert.Contains(t, args, "Query="+query)
		assert.Contains(t, args, "AppDescs.AppID=collector")
		assert.Contains(t, args, "Reason=monitoring")
		assert.Contains(t, args, "FailRequestOnPasswordChange=true")
		assert.Contains(t, args, "QueryFormat=Exact")
		return joinCPFields("  p${env:SECRET}\n", "svc", "<na>", "<null>", "5432", "db", "safe", "Root", "false"), nil
	}
	fields, err := r.retrieve(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "  p${env:SECRET}\n", fields["Password"])
	assert.Empty(t, fields["Database"])
	assert.NotContains(t, fields, "Address")
	assert.Equal(t, "svc", fields["UserName"])
	assert.NotContains(t, fields, "PasswordChangeInProcess")
}

func TestCPBuildFixedQuery(t *testing.T) {
	for _, folder := range []string{"", "Nested"} {
		r := newCPRetriever(&Config{AppID: "collector", Safe: "DBSecrets", Folder: folder, Object: "prod-db"})
		args := r.buildArgs()
		assert.Equal(t, "GetPassword", args[0])
		want := "Query=Safe=DBSecrets;Object=prod-db"
		if folder != "" {
			want = "Query=Safe=DBSecrets;Folder=Nested;Object=prod-db"
		}
		assert.Contains(t, args, want)
		switch runtime.GOOS {
		case "windows":
			assert.Contains(t, args, "/d")
		default:
			assert.Contains(t, args, "-d")
		}
		assert.Contains(t, args, outputDelimiter)
	}
}

func TestCPInvalidResponses(t *testing.T) {
	for _, tt := range []struct {
		name   string
		kind   failureKind
		output []byte
	}{
		{name: "wrong_field_count", output: joinCPFields("value", "svc"), kind: failureResponse},
		{name: "active_rotation", output: joinCPFields("value", "svc", "", "", "", "", "", "", "true"), kind: failureRotation},
		{name: "bad_flag", output: joinCPFields("value", "svc", "", "", "", "", "", "", "invalid"), kind: failureResponse},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseCPOutput(tt.output)
			require.Error(t, err)
			assert.Equal(t, tt.kind, retrievalFailure(err).kind)
		})
	}
}

func TestCPSDKErrorIsSanitized(t *testing.T) {
	r := newCPRetriever(&Config{})
	r.runner = func(context.Context, string, ...string) ([]byte, error) {
		return nil, errors.New("unexpected secret")
	}
	_, err := r.retrieve(t.Context())
	require.Error(t, err)
	assert.Equal(t, failureSDK, retrievalFailure(err).kind)
	assert.NotContains(t, err.Error(), "unexpected secret")
}

func TestExecCommandRunner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mock SDK uses a POSIX shell")
	}
	out, err := execCommandRunner(t.Context(), "sh", "-c", "printf hello")
	require.NoError(t, err)
	assert.Equal(t, "hello", string(out))
	out, err = execCommandRunner(t.Context(), "sh", "-c", "printf 'APPAP282E secret-value\\n' >&2; exit 1")
	require.Error(t, err)
	assert.Nil(t, out)
	assert.Equal(t, failureRotation, retrievalFailure(err).kind)
	assert.Contains(t, err.Error(), "APPAP282E")
	assert.NotContains(t, err.Error(), "secret-value")
}

func TestCPRetrieverReportsProviderAndContextErrors(t *testing.T) {
	r := newCPRetriever(&Config{})
	expected := &retrievalError{kind: failureAuth, code: "APPAP306E"}
	r.runner = func(context.Context, string, ...string) ([]byte, error) {
		return nil, expected
	}
	_, err := r.retrieve(t.Context())
	require.ErrorIs(t, err, expected)

	r.runner = func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = r.retrieve(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

func TestSDKOutputLimit(t *testing.T) {
	var output sdkOutput
	data := []byte(strings.Repeat("a", maxResponseBytes+16))
	written, err := output.Write(data)
	require.NoError(t, err)
	assert.Equal(t, len(data), written)
	assert.True(t, output.overflow)
	assert.Equal(t, maxResponseBytes, output.buffer.Len())
}

func TestCPExecUnknownErrorCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("mock SDK uses a POSIX shell")
	}
	_, err := execCommandRunner(t.Context(), "sh", "-c", "printf 'APPAP999E private response text' >&2; exit 1")
	require.Error(t, err)
	assert.Equal(t, failureSDK, retrievalFailure(err).kind)
	assert.NotContains(t, err.Error(), "private response text")
}
