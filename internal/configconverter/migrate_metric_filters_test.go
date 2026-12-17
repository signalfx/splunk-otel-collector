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
