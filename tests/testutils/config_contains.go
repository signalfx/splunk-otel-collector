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
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// RequireConfigContains asserts that every value in expected is present in actual.
func RequireConfigContains(tb testing.TB, expected, actual any) {
	tb.Helper()
	require.Empty(tb, configDiff("", expected, actual), "effective config doesn't contain the expected values")
}

func configDiff(path string, expected, actual any) []string {
	switch exp := expected.(type) {
	case nil:
		// presence is checked by the caller
		return nil
	case map[string]any:
		if len(exp) == 0 {
			return nil
		}
		act, ok := actual.(map[string]any)
		if !ok {
			return []string{fmt.Sprintf("%s: expected a map, got %T (%v)", path, actual, actual)}
		}
		var diffs []string
		for _, key := range sortedKeys(exp) {
			child := joinPath(path, key)
			actVal, found := act[key]
			if !found {
				diffs = append(diffs, child+": missing")
				continue
			}
			diffs = append(diffs, configDiff(child, exp[key], actVal)...)
		}
		return diffs
	case []any:
		act, ok := actual.([]any)
		if !ok {
			return []string{fmt.Sprintf("%s: expected a list, got %T (%v)", path, actual, actual)}
		}
		if len(exp) != len(act) {
			return []string{fmt.Sprintf("%s: expected %d items, got %d (%v)", path, len(exp), len(act), act)}
		}
		var diffs []string
		for i := range exp {
			diffs = append(diffs, configDiff(fmt.Sprintf("%s[%d]", path, i), exp[i], act[i])...)
		}
		return diffs
	default:
		if !assert.ObjectsAreEqualValues(expected, actual) {
			return []string{fmt.Sprintf("%s: expected %v (%T), got %v (%T)", path, expected, expected, actual, actual)}
		}
		return nil
	}
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
