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
	"net/url"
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
// Keys are sensitive if they contain one of the well-known fragments or equal (ignoring case)
// one of extraKeys; for the latter, every scalar below the key is redacted, whatever its own name.
func Map(m map[string]any, extraKeys ...string) map[string]any {
	r := redactor{extraKeys: make(map[string]struct{}, len(extraKeys))}
	for _, k := range extraKeys {
		r.extraKeys[strings.ToLower(k)] = struct{}{}
	}
	return r.mapValue(m, false)
}

type redactor struct {
	extraKeys map[string]struct{}
}

func (r redactor) mapValue(m map[string]any, force bool) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = r.value(k, v, force)
	}
	return out
}

// value returns a copy of v. Scalars under a sensitive key (or any key if force is set) are redacted,
// maps and lists are traversed and keep the key they were found under.
func (r redactor) value(key string, v any, force bool) any {
	if _, ok := r.extraKeys[strings.ToLower(key)]; ok {
		force = true
	}
	switch typed := v.(type) {
	case map[string]any:
		return r.mapValue(typed, force)
	case map[any]any:
		out := make(map[string]any, len(typed))
		for k, item := range typed {
			ks := fmt.Sprint(k)
			out[ks] = r.value(ks, item, force)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = r.value(key, item, force)
		}
		return out
	case nil:
		return nil
	default:
		if force || isSensitiveKey(key) {
			return redacted
		}
		if s, ok := v.(string); ok {
			return redactURLUserInfo(s)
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

// redactURLUserInfo replaces credentials embedded in a URL (scheme://user:password@host) with "[REDACTED]".
// Values that are not URLs with user information are returned unchanged.
func redactURLUserInfo(s string) string {
	if !strings.Contains(s, "://") || !strings.Contains(s, "@") {
		return s
	}
	u, err := url.Parse(s)
	if err != nil || u.User == nil {
		return s
	}
	u.User = nil
	return u.Scheme + "://" + redacted + "@" + strings.TrimPrefix(u.String(), u.Scheme+"://")
}
