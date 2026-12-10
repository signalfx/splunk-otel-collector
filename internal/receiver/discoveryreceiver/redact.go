// Copyright  Splunk, Inc.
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

package discoveryreceiver

import (
	"strings"

	"github.com/spf13/cast"
)

func redactConfig(cfg map[string]any) map[string]any {
	redactedConfig := make(map[string]any)

	for k, v := range cfg {
		redactedConfig[k] = redactValue(k, v)
	}

	return redactedConfig
}

func redactValue(k string, v any) any {
	switch value := v.(type) {
	case map[string]any:
		v = redactConfig(value)
	case map[any]any:
		v = redactConfig(cast.ToStringMap(value))
	case []any:
		redacted := make([]any, len(value))
		for i, vi := range value {
			redacted[i] = redactValue(k, vi)
		}
		v = redacted
	default:
		if shouldRedactKey(k) && v != nil {
			v = "[REDACTED]"
		}
	}
	return v
}

func shouldRedactKey(k string) bool {
	keyFragments := []string{
		"access",
		"api_key",
		"apikey",
		"auth",
		"credential",
		"creds",
		"login",
		"password",
		"pwd",
		"token", // Any key containing "token" will be redacted
		"user",
	}

	lowerCaseKey := strings.ToLower(k)
	for _, fragment := range keyFragments {
		if strings.Contains(lowerCaseKey, fragment) {
			return true
		}
	}

	return false
}
