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
	"regexp"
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
	return redactor{}.mapValue(m, false)
}

// MapAllowing is a stricter variant of Map for configurations whose keys cannot be enumerated.
// Besides the sensitive keys, every string below a key that is not in allowedKeys (compared
// ignoring case) is redacted, including strings inside maps and lists. Numbers and booleans are kept.
// The values of allowed keys are handled like in Map.
func MapAllowing(m map[string]any, allowedKeys ...string) map[string]any {
	r := redactor{strict: true, allowed: make(map[string]struct{}, len(allowedKeys))}
	for _, k := range allowedKeys {
		r.allowed[strings.ToLower(k)] = struct{}{}
	}
	return r.mapValue(m, false)
}

type redactor struct {
	allowed map[string]struct{}
	strict  bool
}

func (r redactor) mapValue(m map[string]any, allowed bool) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = r.value(k, v, allowed)
	}
	return out
}

// value returns a copy of v. Scalars under a sensitive key are redacted, maps and
// lists are traversed and keep the key they were found under.
func (r redactor) value(key string, v any, allowed bool) any {
	if _, ok := r.allowed[strings.ToLower(key)]; ok {
		allowed = true
	}
	switch typed := v.(type) {
	case map[string]any:
		return r.mapValue(typed, allowed)
	case map[any]any:
		out := make(map[string]any, len(typed))
		for k, item := range typed {
			ks := fmt.Sprint(k)
			out[ks] = r.value(ks, item, allowed)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = r.value(key, item, allowed)
		}
		return out
	case nil:
		return nil
	case string:
		if isSensitiveKey(key) || (r.strict && !allowed) {
			return redacted
		}
		return redactURLUserInfo(typed)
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

// redactURLUserInfo replaces credentials embedded in a URL or a host (user:password@host) with "[REDACTED]".
// Values that do not carry user information are returned unchanged.
func redactURLUserInfo(s string) string {
	if !strings.Contains(s, "@") {
		return s
	}
	if !strings.Contains(s, "://") {
		return redactAuthorityUserInfo(s)
	}
	u, err := url.Parse(s)
	if err != nil || u.User == nil {
		return s
	}
	u.User = nil
	return u.Scheme + "://" + redacted + "@" + strings.TrimPrefix(u.String(), u.Scheme+"://")
}

// redactAuthorityUserInfo handles values without a scheme, like "user:password@host:port/path".
// Text with whitespace is not treated as a host.
func redactAuthorityUserInfo(s string) string {
	authority, rest, hasPath := strings.Cut(s, "/")
	if strings.ContainsAny(authority, " \t\n") {
		return s
	}
	at := strings.LastIndex(authority, "@")
	if at < 0 {
		return s
	}
	out := redacted + authority[at:]
	if hasPath {
		out += "/" + rest
	}
	return out
}

var plainHost = regexp.MustCompile(`^([A-Za-z0-9._-]+|\[[0-9A-Fa-f:.]+\])(:[0-9]+)?$`)

// Host returns s if it is a plain host name or address with an optional port. Anything else,
// such as a value with user information, a path or a query, is replaced with "[REDACTED]".
func Host(s string) string {
	if plainHost.MatchString(s) {
		return s
	}
	return redacted
}

// Endpoint reduces a URL to its scheme, host and port, dropping user information, path, query and fragment.
// A value without a scheme must be a plain host with an optional port, see Host.
// Anything that cannot be reduced this way is replaced with "[REDACTED]".
func Endpoint(s string) string {
	if !strings.Contains(s, "://") {
		return Host(s)
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || Host(u.Host) == redacted {
		return redacted
	}
	return u.Scheme + "://" + u.Host
}
