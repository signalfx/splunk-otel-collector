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

package configsource

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/confmap/provider/envprovider"
	"go.opentelemetry.io/collector/confmap/provider/fileprovider"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"gopkg.in/yaml.v2"
)

const (
	mockOldPassword = "true"
	mockNewPassword = "  00123 ${env:CYBERARK_LITERAL} $$  "
)

func TestCyberArkMockRotationAndRecovery(t *testing.T) {
	for _, mode := range []string{"cp", "ccp"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("CYBERARK_LITERAL", "must remain unexpanded")
			t.Setenv("CYBERARK_OTHER_VALUE", "00123")
			dir := t.TempDir()
			settings := map[string]any{
				"retrieval_mode": mode, "app_id": "mock", "query": "Safe=test;VirtualUsername=active-monitor",
				"auto_refresh": true, "poll_interval": "15ms", "timeout": "1s",
			}
			setStage := configureCyberArkMock(t, mode, dir, settings)
			setStage(0)
			file := filepath.Join(dir, "collector.yaml")
			content, err := yaml.Marshal(map[string]any{
				"config_sources": map[string]any{"cyberark/sql": settings},
				"username":       "${cyberark/sql:UserName}",
				"password":       "${cyberark/sql:Password}",
				"embedded":       "prefix:${cyberark/sql:Password}:${env:CYBERARK_LITERAL}",
				"ordinary":       "${env:CYBERARK_OTHER_VALUE}",
			})
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(file, content, 0o600))

			core, logs := observer.New(zap.InfoLevel)
			wrapper := New(zap.NewNop(), nil)
			resolver, err := confmap.NewResolver(confmap.ResolverSettings{
				URIs: []string{file},
				ProviderFactories: []confmap.ProviderFactory{
					wrapper.Wrap(fileprovider.NewFactory()),
					wrapper.Wrap(envprovider.NewFactory()),
				},
				ProviderSettings: confmap.ProviderSettings{Logger: zap.New(core)},
				ConverterFactories: []confmap.ConverterFactory{
					wrapper.LiteralStringConverter(),
				},
			})
			require.NoError(t, err)
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				assert.NoError(t, resolver.Shutdown(ctx))
			})
			cfg, err := resolver.Resolve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "active-a", cfg.Get("username"))
			assert.Equal(t, mockOldPassword, cfg.Get("password"))

			for index, category := range []string{"provider_unavailable", "rotation_in_progress", "missing_property"} {
				setStage(index + 1)
				require.Eventually(t, func() bool {
					return logs.FilterLevelExact(zap.ErrorLevel).FilterField(zap.String("category", category)).Len() > 0
				}, 3*time.Second, 10*time.Millisecond)
				select {
				case err := <-resolver.Watch():
					t.Fatalf("failed attempt triggered a configuration event: %v", err)
				default:
				}
			}
			setStage(4)
			select {
			case err := <-resolver.Watch():
				require.NoError(t, err)
			case <-time.After(3 * time.Second):
				t.Fatal("expected reload after a usable credential change")
			}
			cfg, err = resolver.Resolve(t.Context())
			require.NoError(t, err)
			assert.Equal(t, "active-b", cfg.Get("username"))
			assert.Equal(t, mockNewPassword, cfg.Get("password"))
			assert.Equal(t, "prefix:"+mockNewPassword+":must remain unexpanded", cfg.Get("embedded"))
			var data struct {
				Ordinary string `mapstructure:"ordinary"`
			}
			require.NoError(t, cfg.Unmarshal(&data, confmap.WithIgnoreUnused()))
			assert.Equal(t, "00123", data.Ordinary)
			for _, entry := range logs.All() {
				assert.NotContains(t, entry.Message, "sensitive detail")
				assert.NotContains(t, entry.ContextMap(), "password")
			}
		})
	}
}

func configureCyberArkMock(t *testing.T, mode, dir string, cfg map[string]any) func(int) {
	t.Helper()
	if mode == "cp" {
		if runtime.GOOS == "windows" {
			t.Skip("mock SDK uses a POSIX shell")
		}
		sdk := filepath.Join(dir, "mock-sdk")
		require.NoError(t, os.WriteFile(sdk, []byte(`#!/bin/sh
{
    IFS= read -r status
    if [ "$status" = error ]; then
        cat >&2
        exit 1
    fi
    cat
} < "$0.state"
`), 0o700))
		cfg["binary_path"] = sdk
		return func(stage int) {
			t.Helper()
			frames := []string{
				mockSDKOutput(mockOldPassword, "active-a"),
				"error\nAPPAP007E sensitive detail\n",
				"error\nAPPAP282E sensitive detail\n",
				mockSDKOutput(mockNewPassword, "<na>"),
				mockSDKOutput(mockNewPassword, "active-b"),
			}
			temporary := sdk + ".next"
			require.NoError(t, os.WriteFile(temporary, []byte(frames[stage]), 0o600))
			require.NoError(t, os.Rename(temporary, sdk+".state"))
		}
	}
	var stage atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch stage.Load() {
		case 0:
			_ = json.NewEncoder(w).Encode(map[string]any{"Content": mockOldPassword, "UserName": "active-a"})
		case 1:
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{"ErrorCode": "APPAP007E", "ErrorMsg": "sensitive detail"})
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{"ErrorCode": "APPAP282E", "ErrorMsg": "sensitive detail"})
		case 3:
			_ = json.NewEncoder(w).Encode(map[string]any{"Content": mockNewPassword})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"Content": mockNewPassword, "UserName": "active-b"})
		}
	}))
	t.Cleanup(server.Close)
	ca := filepath.Join(dir, "ccp-ca.pem")
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600))
	cfg["ccp"] = map[string]any{"endpoint": server.URL + "/AIMWebService/api/Accounts", "tls": map[string]any{"ca_file": ca}}
	return func(value int) { stage.Store(int32(value)) }
}

func mockSDKOutput(password, user string) string {
	fields := []string{password, user, "db.example", "<na>", "<na>", "active-object", "test", "Root", "false"}
	return "ok\n" + strings.Join(fields, "@#@") + "\n"
}

func TestCyberArkMockMixedModes(t *testing.T) {
	dir := t.TempDir()
	local := map[string]any{"app_id": "mock", "safe": "test", "object": "active-a"}
	central := map[string]any{"app_id": "mock", "safe": "test", "object": "active-b", "retrieval_mode": "ccp"}
	configureCyberArkMock(t, "cp", dir, local)(0)
	configureCyberArkMock(t, "ccp", dir, central)(4)

	content, err := yaml.Marshal(map[string]any{
		"config_sources": map[string]any{"cyberark/local": local, "cyberark/central": central},
		"local":          "${cyberark/local:UserName}:${cyberark/local:Password}",
		"central":        "${cyberark/central:UserName}:${cyberark/central:Password}",
	})
	require.NoError(t, err)
	file := filepath.Join(dir, "mixed.yaml")
	require.NoError(t, os.WriteFile(file, content, 0o600))
	wrapper := New(zap.NewNop(), nil)
	resolver, err := confmap.NewResolver(confmap.ResolverSettings{
		URIs:               []string{file},
		ProviderFactories:  []confmap.ProviderFactory{wrapper.Wrap(fileprovider.NewFactory())},
		ConverterFactories: []confmap.ConverterFactory{wrapper.LiteralStringConverter()},
	})
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, resolver.Shutdown(context.Background())) })
	got, err := resolver.Resolve(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "active-a:"+mockOldPassword, got.Get("local"))
	assert.Equal(t, "active-b:"+mockNewPassword, got.Get("central"))
}

func TestCoalesceConfigSourceWatches(t *testing.T) {
	wrapper := New(zap.NewNop(), nil)
	received := make(chan *confmap.ChangeEvent, 1)
	notify := func(event *confmap.ChangeEvent) { received <- event }
	first, closeFirst := wrapper.coalesceWatches(notify)
	second, closeSecond := wrapper.coalesceWatches(notify)
	first(&confmap.ChangeEvent{})
	second(&confmap.ChangeEvent{})
	require.Len(t, received, 1)
	<-received
	closeFirst()
	closeSecond()
	second(&confmap.ChangeEvent{})
	require.Empty(t, received)

	afterReload, closeAfter := wrapper.coalesceWatches(notify)
	defer closeAfter()
	afterReload(&confmap.ChangeEvent{})
	assert.Len(t, received, 1)
}
