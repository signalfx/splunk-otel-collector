// Copyright Splunk, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redact

import (
	"fmt"
	"strings"
)

const redacted = "[REDACTED]"

var sensitiveKeyFragments = []string{
	"access",
	"api_key",
	"apikey",
	"auth",
	"connection_string",
	"connectionstring",
	"cookie",
	"credential",
	"creds",
	"login",
	"password",
	"pwd",
	"secret",
	"token",
	"user",
}

// Map returns a copy of m where the values of sensitive keys are replaced with "[REDACTED]".
func Map(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = value(k, v)
	}
	return out
}

// value returns a copy of v. Scalars under a sensitive key are redacted, maps and
// lists are traversed and keep the key they were found under.
func value(key string, v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return Map(typed)
	case map[any]any:
		out := make(map[string]any, len(typed))
		for k, item := range typed {
			ks := fmt.Sprint(k)
			out[ks] = value(ks, item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = value(key, item)
		}
		return out
	case nil:
		return nil
	default:
		if isSensitiveKey(key) {
			return redacted
		}
		return v
	}
}

func isSensitiveKey(key string) bool {
	key = strings.ToLower(key)
	for _, fragment := range sensitiveKeyFragments {
		if strings.Contains(key, fragment) {
			return true
		}
	}
	return false
}
