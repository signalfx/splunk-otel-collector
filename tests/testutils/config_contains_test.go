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

package testutils

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConfigDiff(t *testing.T) {
	actual := map[string]any{
		"exporters": map[string]any{
			"otlp": map[string]any{
				"endpoint": "localhost:4317",
				"timeout":  "30s",
				"headers":  []any{map[string]any{"name": "X-SF-Token", "value": "[REDACTED]"}},
				"queue":    map[string]any{},
				"limit":    460,
			},
		},
		"nothing": nil,
	}

	tests := map[string]struct {
		expected map[string]any
		diffs    int
	}{
		"subset of keys": {
			expected: map[string]any{"exporters": map[string]any{"otlp": map[string]any{"endpoint": "localhost:4317"}}},
		},
		"missing key": {
			expected: map[string]any{"exporters": map[string]any{"otlp": map[string]any{"insecure": true}}},
			diffs:    1,
		},
		"different value": {
			expected: map[string]any{"exporters": map[string]any{"otlp": map[string]any{"endpoint": "other"}}},
			diffs:    1,
		},
		"nil expects the key": {
			expected: map[string]any{"nothing": nil, "exporters": map[string]any{"otlp": map[string]any{"queue": nil}}},
		},
		"nil with missing key": {
			expected: map[string]any{"exporters": map[string]any{"otlp": map[string]any{"absent": nil}}},
			diffs:    1,
		},
		"empty map expects the key": {
			expected: map[string]any{"exporters": map[string]any{"otlp": map[string]any{"queue": map[string]any{}}}},
		},
		"list of maps is matched by item": {
			expected: map[string]any{"exporters": map[string]any{"otlp": map[string]any{
				"headers": []any{map[string]any{"name": "X-SF-Token"}},
			}}},
		},
		"list with a different length": {
			expected: map[string]any{"exporters": map[string]any{"otlp": map[string]any{"headers": []any{}}}},
			diffs:    1,
		},
		"numeric types are converted": {
			expected: map[string]any{"exporters": map[string]any{"otlp": map[string]any{"limit": int64(460)}}},
		},
		"map expected but scalar found": {
			expected: map[string]any{"exporters": map[string]any{"otlp": map[string]any{"timeout": map[string]any{"a": "b"}}}},
			diffs:    1,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Len(t, configDiff("", test.expected, actual), test.diffs)
		})
	}
}
