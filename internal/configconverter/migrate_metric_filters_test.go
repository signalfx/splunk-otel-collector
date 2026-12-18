// Copyright Splunk, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//       http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package configconverter

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"
)

func TestMigrateLegacyMetricFilters(t *testing.T) {
	cfg := confmap.NewFromStringMap(map[string]any{
		"processors": map[string]any{
			"filter/legacy": map[string]any{
				"metrics": map[string]any{
					"include": map[string]any{"match_type": "strict", "metric_names": []any{"metric.one", "metric.two"}},
					"exclude": map[string]any{"match_type": "regexp", "metric_names": []any{`^metric\.two$`}},
				},
			},
			"filter/empty": map[string]any{
				"metrics": map[string]any{"exclude": map[string]any{"match_type": "regexp", "metric_names": []any{}}},
			},
			"filter/current": map[string]any{"metric_conditions": []any{`metric.name == "existing"`}},
		},
	})

	require.NoError(t, MigrateLegacyMetricFilters(t.Context(), cfg))
	require.False(t, cfg.IsSet("processors::filter/legacy::metrics"))
	require.Equal(t, []any{
		`IsMatch(metric.name, "^metric\\.two$")`,
		`not (metric.name == "metric.one" or metric.name == "metric.two")`,
	}, cfg.Get("processors::filter/legacy::metric_conditions"))
	require.False(t, cfg.IsSet("processors::filter/empty::metrics"))
	require.False(t, cfg.IsSet("processors::filter/empty::metric_conditions"))
	require.Equal(t, []any{`metric.name == "existing"`}, cfg.Get("processors::filter/current::metric_conditions"))
}

func TestMigrateLegacyMetricFiltersLeavesExistingConfigAlone(t *testing.T) {
	cfg := confmap.NewFromStringMap(map[string]any{
		"processors": map[string]any{
			"batch": map[string]any{"send_batch_size": 256},
			"filter/current": map[string]any{
				"metric_conditions": []any{`metric.name == "existing"`},
			},
		},
	})
	want := cfg.ToStringMap()

	require.NoError(t, MigrateLegacyMetricFilters(t.Context(), cfg))
	require.Equal(t, want, cfg.ToStringMap())
}

func TestMigrateLegacyMetricFiltersRejectsInvalidConfig(t *testing.T) {
	strictMatcher := map[string]any{"match_type": "strict", "metric_names": []any{"metric.one"}}
	tests := []struct {
		name      string
		processor map[string]any
		wantError string
	}{
		{
			name: "legacy and modern conditions",
			processor: map[string]any{
				"metrics":           map[string]any{"include": strictMatcher},
				"metric_conditions": []any{`metric.name == "existing"`},
			},
			wantError: `processor "filter/test" mixes legacy metric name filters and OTTL metric conditions`,
		},
		{
			name: "legacy match and nested OTTL conditions",
			processor: map[string]any{"metrics": map[string]any{
				"exclude": strictMatcher,
				"metric":  []any{`name == "existing"`},
			}},
			wantError: `processor "filter/test" mixes legacy metric name filters and OTTL metric conditions`,
		},
		{
			name: "include must be a map",
			processor: map[string]any{"metrics": map[string]any{
				"include": []any{"metric.one"},
			}},
			wantError: `processor "filter/test" metrics.include: expected a map`,
		},
		{
			name: "exclude rejects unknown fields",
			processor: map[string]any{"metrics": map[string]any{
				"exclude": map[string]any{"match_type": "strict", "metric_name": "metric.one"},
			}},
			wantError: `processor "filter/test" metrics.exclude:`,
		},
		{
			name: "exclude rejects unsupported match type",
			processor: map[string]any{"metrics": map[string]any{
				"exclude": map[string]any{"match_type": "glob", "metric_names": []any{"metric.*"}},
			}},
			wantError: `processor "filter/test" metrics.exclude: unsupported match_type "glob"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := confmap.NewFromStringMap(map[string]any{
				"processors": map[string]any{"filter/test": tt.processor},
			})
			want := cfg.ToStringMap()

			require.ErrorContains(t, MigrateLegacyMetricFilters(t.Context(), cfg), tt.wantError)
			require.Equal(t, want, cfg.ToStringMap())
		})
	}
}
