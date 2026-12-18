// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package etwreceiver

import (
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/collector/confmap"
)

const configTestGUID = "22FB2CD6-0E7B-422B-A0C7-2FAD1FD0E716"

func decodeReceiverConfig(data map[string]any) (*Config, error) {
	cfg := defaultConfig()
	err := confmap.NewFromStringMap(data).Unmarshal(&cfg)
	return cfg, err
}

func TestConfigDefaults(t *testing.T) {
	cfg, err := decodeReceiverConfig(map[string]any{
		"providers": []any{map[string]any{"guid": configTestGUID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	effective, err := cfg.effectiveConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if effective.SessionName != "OtelCollectorETW" || effective.Mode != "standard" || effective.OnConflict != "replace" {
		t.Errorf("unexpected session defaults: %+v", effective)
	}
	if effective.Batching.MaxSize != 512 || effective.Batching.MaxDuration != 100*time.Millisecond {
		t.Errorf("unexpected batching defaults: %+v", effective.Batching)
	}
	got := effective.Providers[0]
	if got.Level != 4 || got.GUID != "22fb2cd6-0e7b-422b-a0c7-2fad1fd0e716" || got.Keywords != 0 || got.EnableInContainers || got.EventIDs != nil {
		t.Errorf("unexpected provider defaults: %+v", got)
	}
	if _, err := cfg.effectiveConfig("process"); err == nil || !strings.Contains(err.Error(), "session_name is required") {
		t.Errorf("named receiver without session name: %v", err)
	}
}

func TestConfigProviderSelection(t *testing.T) {
	ids := make([]any, 70)
	for i := range ids {
		ids[i] = 3 - i%3
	}
	cfg, err := decodeReceiverConfig(map[string]any{
		"session_name": "ETW-Config-Test",
		"session":      map[string]any{"on_conflict": "fail"},
		"batching":     map[string]any{"max_size": 25},
		"providers": []any{
			map[string]any{"name": "TestManifest", "kind": "manifest", "level": "warning", "keywords": "0xFFFFFFFFFFFFFFFF", "event_ids": ids, "enable_in_containers": true},
			map[string]any{"name": "TestTraceLogging", "kind": "tracelogging", "level": "verbose", "keywords": uint64(math.MaxUint64)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	effective, err := cfg.effectiveConfig("provider-test")
	if err != nil {
		t.Fatal(err)
	}
	if effective.SessionName != "ETW-Config-Test" || effective.OnConflict != "fail" || effective.Batching.MaxSize != 25 || effective.Batching.MaxDuration != 100*time.Millisecond {
		t.Errorf("unexpected session or batch settings: %+v", effective)
	}
	manifest := effective.Providers[0]
	if manifest.Name != "TestManifest" || manifest.Kind != "manifest" || manifest.Level != 3 || manifest.Keywords != math.MaxUint64 || !manifest.EnableInContainers || !slices.Equal(manifest.EventIDs, []uint16{1, 2, 3}) {
		t.Errorf("unexpected manifest provider: %+v", manifest)
	}
	tracelogging := effective.Providers[1]
	if tracelogging.Kind != "tracelogging" || tracelogging.Level != 5 || tracelogging.Keywords != math.MaxUint64 {
		t.Errorf("unexpected TraceLogging provider: %+v", tracelogging)
	}
}

func TestAttachConfig(t *testing.T) {
	cfg, err := decodeReceiverConfig(map[string]any{
		"session_name": "ExternalSession",
		"session":      map[string]any{"mode": "attach"},
		"batching":     map[string]any{"max_duration": "50ms"},
	})
	if err != nil {
		t.Fatal(err)
	}
	effective, err := cfg.effectiveConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if effective.Mode != "attach" || effective.SessionName != "ExternalSession" || effective.OnConflict != "" || effective.Batching.MaxSize != 512 || effective.Batching.MaxDuration != 50*time.Millisecond || len(effective.Providers) != 0 {
		t.Errorf("unexpected attach settings: %+v", effective)
	}
}

func TestInvalidConfig(t *testing.T) {
	providers := func(settings ...map[string]any) map[string]any {
		return map[string]any{"providers": settings}
	}
	named := func(settings map[string]any) map[string]any {
		settings["name"] = "TestManifest"
		return providers(settings)
	}
	withProvider := func(settings map[string]any) map[string]any {
		settings["providers"] = []any{map[string]any{"guid": configTestGUID}}
		return settings
	}
	tooMany := make([]any, 65)
	for i := range tooMany {
		tooMany[i] = i
	}
	for _, tc := range []struct {
		name string
		data map[string]any
		want string
	}{
		{"no providers", nil, "at least one provider"},
		{"no selector", providers(map[string]any{}), "exactly one of name or guid"},
		{"two selectors", named(map[string]any{"guid": configTestGUID}), "exactly one of name or guid"},
		{"blank provider", providers(map[string]any{"name": "  "}), "name must be nonblank"},
		{"braced GUID", providers(map[string]any{"guid": "{" + configTestGUID + "}"}), "canonical hyphenated form"},
		{"duplicate GUIDs", providers(map[string]any{"guid": configTestGUID}, map[string]any{"guid": strings.ToLower(configTestGUID)}), "duplicate provider guid"},
		{"kind with GUID", providers(map[string]any{"guid": configTestGUID, "kind": "manifest"}), "kind applies only"},
		{"unknown kind", named(map[string]any{"kind": "classic"}), "kind must be"},
		{"unknown level", named(map[string]any{"level": "debug"}), "level must be"},
		{"unknown key", named(map[string]any{"keyword": 1}), "invalid keys"},
		{"keyword overflow", named(map[string]any{"keywords": "0x10000000000000000"}), "64-bit unsigned integer"},
		{"keyword fractional", named(map[string]any{"keywords": 1.5}), "64-bit unsigned integer"},
		{"negative keyword", named(map[string]any{"keywords": -1}), "64-bit unsigned integer"},
		{"IDs on GUID", providers(map[string]any{"guid": configTestGUID, "event_ids": []any{1}}), "registered manifest provider"},
		{"IDs on hash", named(map[string]any{"kind": "tracelogging", "event_ids": []any{1}}), "registered manifest provider"},
		{"empty IDs", named(map[string]any{"event_ids": []any{}}), "1 through 64 unique IDs"},
		{"too many IDs", named(map[string]any{"event_ids": tooMany}), "1 through 64 unique IDs"},
		{"ID overflow", named(map[string]any{"event_ids": []any{65536}}), "16-bit unsigned integer"},
		{"ID fractional", named(map[string]any{"event_ids": []any{1.5}}), "16-bit unsigned integer"},
		{"batch overflow", withProvider(map[string]any{"batching": map[string]any{"max_size": 65537}}), "1 through 65535"},
		{"batch size zero", withProvider(map[string]any{"batching": map[string]any{"max_size": 0}}), "1 through 65535"},
		{"batch duration zero", withProvider(map[string]any{"batching": map[string]any{"max_duration": "0s"}}), "positive max_size and max_duration"},
		{"blank session name", withProvider(map[string]any{"session_name": " "}), "session_name must be a nonblank"},
		{"reserved session name", withProvider(map[string]any{"session_name": "nt kernel logger"}), "reserved for the kernel logger"},
		{"unsupported mode", withProvider(map[string]any{"session": map[string]any{"mode": "system"}}), "mode must be standard or attach"},
		{"unknown conflict policy", withProvider(map[string]any{"session": map[string]any{"on_conflict": "reuse"}}), "on_conflict must be replace or fail"},
		{"attach missing name", map[string]any{"session": map[string]any{"mode": "attach"}}, "session_name is required"},
		{"attach conflict policy", map[string]any{"session_name": "ExternalSession", "session": map[string]any{"mode": "attach", "on_conflict": "fail"}}, "attach mode cannot configure"},
		{"attach providers", withProvider(map[string]any{"session_name": "ExternalSession", "session": map[string]any{"mode": "attach"}}), "attach mode cannot configure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := decodeReceiverConfig(tc.data)
			if err == nil {
				err = cfg.Validate()
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
