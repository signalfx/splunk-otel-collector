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
	"context"
	"fmt"
	"strconv"
	"strings"

	"go.opentelemetry.io/collector/confmap"
)

type legacyMetricMatcher struct {
	MatchType string   `mapstructure:"match_type"`
	Names     []string `mapstructure:"metric_names"`
}

// MigrateLegacyMetricFilters preserves name-based filters after the upstream
// filter processor removed metrics.include and metrics.exclude.
func MigrateLegacyMetricFilters(_ context.Context, cfg *confmap.Conf) error {
	out := cfg.ToStringMap()
	processors, _ := out["processors"].(map[string]any)
	changed := false
	for id, raw := range processors {
		if kind, _, _ := strings.Cut(id, "/"); kind != "filter" {
			continue
		}
		processor, _ := raw.(map[string]any)
		metrics, _ := processor["metrics"].(map[string]any)
		include, hasInclude := metrics["include"]
		exclude, hasExclude := metrics["exclude"]
		if !hasInclude && !hasExclude {
			continue
		}
		delete(metrics, "include")
		delete(metrics, "exclude")
		if processor["metric_conditions"] != nil || len(metrics) != 0 {
			return fmt.Errorf("processor %q mixes legacy metric name filters and OTTL metric conditions", id)
		}

		includeConditions, err := legacyMetricConditions(include)
		if err != nil {
			return fmt.Errorf("processor %q metrics.include: %w", id, err)
		}
		excludeConditions, err := legacyMetricConditions(exclude)
		if err != nil {
			return fmt.Errorf("processor %q metrics.exclude: %w", id, err)
		}
		if len(includeConditions) != 0 {
			excludeConditions = append(excludeConditions, "not ("+strings.Join(includeConditions, " or ")+")")
		}
		delete(processor, "metrics")
		if len(excludeConditions) != 0 {
			conditions := make([]any, len(excludeConditions))
			for i, expression := range excludeConditions {
				conditions[i] = expression
			}
			processor["metric_conditions"] = conditions
		}
		changed = true
	}
	if changed {
		*cfg = *confmap.NewFromStringMap(out)
	}
	return nil
}

func legacyMetricConditions(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	fields, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("expected a map, got %T", raw)
	}
	var matcher legacyMetricMatcher
	if err := confmap.NewFromStringMap(fields).Unmarshal(&matcher); err != nil {
		return nil, err
	}
	var expression string
	switch matcher.MatchType {
	case "strict":
		expression = "metric.name == %s"
	case "regexp":
		expression = "IsMatch(metric.name, %s)"
	default:
		return nil, fmt.Errorf("unsupported match_type %q", matcher.MatchType)
	}
	conditions := make([]string, 0, len(matcher.Names))
	for _, name := range matcher.Names {
		conditions = append(conditions, fmt.Sprintf(expression, strconv.Quote(name)))
	}
	return conditions, nil
}
