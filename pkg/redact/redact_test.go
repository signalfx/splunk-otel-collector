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

package redact

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMap(t *testing.T) {
	tests := map[string]struct {
		given    map[string]any
		expected map[string]any
	}{
		"Top level": {
			given: map[string]any{
				"password": "s3cr3t",
				"endpoint": "localhost:3306",
			},
			expected: map[string]any{
				"password": "[REDACTED]",
				"endpoint": "localhost:3306",
			},
		},
		"Connection string": {
			given: map[string]any{ //nolint:gosec // test fixture / placeholder, not a real credential
				"connectionString":  "host=db user=collector password=s3cr3t",
				"connection_string": "postgres://u:p@db",
				"maxConnections":    10,
			},
			expected: map[string]any{
				"connectionString":  "[REDACTED]",
				"connection_string": "[REDACTED]",
				"maxConnections":    10,
			},
		},
		"Cookie header": {
			given: map[string]any{
				"httpHeaders": map[string]any{"Cookie": "session=s3cr3t", "Accept": "text/html"},
			},
			expected: map[string]any{
				"httpHeaders": map[string]any{"Cookie": "[REDACTED]", "Accept": "text/html"},
			},
		},
		"URL with credentials": {
			given: map[string]any{
				"url":      "http://collector:s3cr3t@localhost:9001/RPC2",
				"endpoint": "http://localhost:9001",
				"note":     "mail me at a@b.c",
				"host":     "collector:s3cr3t@localhost",
				"addr":     "u:p@db:5432/x",
			},
			expected: map[string]any{
				"host":     "[REDACTED]@localhost",
				"addr":     "[REDACTED]@db:5432/x",
				"url":      "http://[REDACTED]@localhost:9001/RPC2",
				"endpoint": "http://localhost:9001",
				"note":     "mail me at a@b.c",
			},
		},
		"Nested map": {
			given: map[string]any{
				"auth": map[string]any{
					"username": "u",
					"password": "p",
				},
			},
			expected: map[string]any{
				"auth": map[string]any{
					"username": "[REDACTED]",
					"password": "[REDACTED]",
				},
			},
		},
		"List of maps": {
			given: map[string]any{
				"endpoints": []any{
					map[string]any{
						"token": "t",
						"url":   "x",
					},
				},
			},
			expected: map[string]any{
				"endpoints": []any{
					map[string]any{
						"token": "[REDACTED]",
						"url":   "x",
					},
				},
			},
		},
		"Non-string leaf": {
			given: map[string]any{
				"password": 12345,
			},
			expected: map[string]any{
				"password": "[REDACTED]",
			},
		},
		"Case insensitive": {
			given: map[string]any{
				"X-SF-Token": "t",
				"PASSWORD":   "p",
			},
			expected: map[string]any{
				"X-SF-Token": "[REDACTED]",
				"PASSWORD":   "[REDACTED]",
			},
		},
		"Nil": {
			given: map[string]any{
				"password": nil,
			},
			expected: map[string]any{
				"password": nil,
			},
		},
		"Scalar non-sensitive list": {
			given: map[string]any{
				"args": []any{"--foo", "--bar"},
			},
			expected: map[string]any{
				"args": []any{"--foo", "--bar"},
			},
		},
		"Scalar sensitive list": {
			given: map[string]any{
				"token": []any{"a", "b"},
			},
			expected: map[string]any{
				"token": []any{"[REDACTED]", "[REDACTED]"},
			},
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			redacted := Map(test.given)

			assert.Equal(t, test.expected, redacted)
		})
	}
}

func TestMap_OriginalNotMutated(t *testing.T) {
	cfg := map[string]any{
		"password": "s3cr3t",
		"endpoint": "localhost:3306",
	}

	Map(cfg)

	assert.Equal(t, "s3cr3t", cfg["password"])
}

func TestMapAllowing(t *testing.T) {
	given := map[string]any{ //nolint:gosec // test fixture / placeholder, not a real credential
		"type":        "http",
		"host":        "localhost",
		"port":        80,
		"useHTTPS":    true,
		"requestBody": `{"x":"y"}`,
		"httpHeaders": map[string]any{"X-Session": "s3cr3t"},
		"commands":    []any{"run", "--flag"},
		"Clients":     []any{"signalfx"},
		"password":    "s3cr3t",
		"url":         "http://u:p@localhost",
	}

	got := MapAllowing(given, "TYPE", "host", "clients")

	assert.Equal(t, map[string]any{
		"type":        "http",
		"host":        "localhost",
		"port":        80,
		"useHTTPS":    true,
		"requestBody": "[REDACTED]",
		"httpHeaders": map[string]any{"X-Session": "[REDACTED]"},
		"commands":    []any{"[REDACTED]", "[REDACTED]"},
		"Clients":     []any{"signalfx"},
		"password":    "[REDACTED]",
		"url":         "[REDACTED]",
	}, got)
}

func TestHost(t *testing.T) {
	assert.Equal(t, "localhost", Host("localhost"))
	assert.Equal(t, "db.example.com:5432", Host("db.example.com:5432"))
	assert.Equal(t, "[::1]:80", Host("[::1]:80"))
	assert.Equal(t, "[REDACTED]", Host("u:p@localhost"))
	assert.Equal(t, "[REDACTED]", Host("localhost/path"))
	assert.Equal(t, "[REDACTED]", Host("localhost?token=x"))
	assert.Equal(t, "[REDACTED]", Host(""))
}

func TestEndpoint(t *testing.T) {
	assert.Equal(t, "localhost:9200", Endpoint("localhost:9200"))
	assert.Equal(t, "http://localhost:9001", Endpoint("http://u:p@localhost:9001/RPC2?token=x#f"))
	assert.Equal(t, "https://example.com", Endpoint("https://example.com/a"))
	assert.Equal(t, "[REDACTED]", Endpoint("u:p@localhost"))
	assert.Equal(t, "[REDACTED]", Endpoint("localhost:9200/path"))
	assert.Equal(t, "[REDACTED]", Endpoint("http://"))
}
