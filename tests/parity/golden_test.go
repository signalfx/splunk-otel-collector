// Copyright Splunk, Inc.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package parity

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProject(t *testing.T) {
	ts := time.Date(2026, 9, 23, 12, 0, 0, 0, time.UTC)
	full := Record{
		Time:       ts,
		Raw:        "hi",
		Host:       "myhost",
		Source:     "/tmp/foo.txt",
		Sourcetype: "too_small",
		Index:      "parity",
		Fields: map[string]string{
			"punct":     "...",
			"linecount": "1",
			"date_hour": "12",
			"date_wday": "wednesday",
		},
	}

	tests := []struct {
		want   Record
		name   string
		filter Expected
	}{
		{
			name:   "empty filter keeps nothing but time",
			filter: Expected{},
			want:   Record{Time: ts},
		},
		{
			name: "only the selected fields",
			filter: Expected{
				Raw:  true,
				Host: true,
			},
			want: Record{
				Time: ts,
				Raw:  "hi",
				Host: "myhost",
			},
		},
		{
			name: "all typed fields",
			filter: Expected{
				Raw:        true,
				Host:       true,
				Source:     true,
				Sourcetype: true,
				Index:      true,
			},
			want: Record{
				Time:       ts,
				Raw:        "hi",
				Host:       "myhost",
				Source:     "/tmp/foo.txt",
				Sourcetype: "too_small",
				Index:      "parity",
			},
		},
		{
			name: "fields selected by exact name",
			filter: Expected{
				Fields: []string{"punct"},
			},
			want: Record{
				Time:   ts,
				Fields: map[string]string{"punct": "..."},
			},
		},
		{
			name: "fields selected by glob",
			filter: Expected{
				Fields: []string{"date_*"},
			},
			want: Record{
				Time: ts,
				Fields: map[string]string{
					"date_hour": "12",
					"date_wday": "wednesday",
				},
			},
		},
		{
			name: "glob matching no key yields nothing",
			filter: Expected{
				Fields: []string{"missing_*"},
			},
			want: Record{Time: ts},
		},
		{
			name: "malformed glob matches nothing rather than erroring",
			filter: Expected{
				Fields: []string{"[unclosed"},
			},
			want: Record{Time: ts},
		},
		{
			name: "patterns union",
			filter: Expected{
				Fields: []string{"punct", "linecount"},
			},
			want: Record{
				Time: ts,
				Fields: map[string]string{
					"punct":     "...",
					"linecount": "1",
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := project(full, tt.filter)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestWriteGoldenMatchesValidator pins the invariant the whole design leans on:
// the fields the filter writes into a golden are exactly the fields the validator
// then compares, so one filter governs both generation and validation. Record's
// omitempty tags alone would not achieve this, because a capture arrives with
// source, sourcetype and index populated whether or not the case selects them.
func TestWriteGoldenMatchesValidator(t *testing.T) {
	filter := Expected{
		Raw:    true,
		Host:   true,
		Fields: []string{"punct"},
	}
	captured := Record{
		Raw:        "initial text",
		Host:       "myhost",
		Source:     "/tmp/foo.txt",
		Sourcetype: "too_small",
		Index:      "parity",
		Fields: map[string]string{
			"punct":     "...",
			"linecount": "1",
		},
	}

	file := filepath.Join(t.TempDir(), GoldenFile)
	require.NoError(t, WriteGolden(file, []Record{captured}, filter))
	golden, err := LoadGolden(file)
	require.NoError(t, err)
	want := []Record{
		{
			Raw:  "initial text",
			Host: "myhost",
			Fields: map[string]string{
				"punct": "...",
			},
		},
	}
	assert.Equal(t, want, golden)

	// A candidate differing on every unselected field still matches: the collector
	// sets its own sourcetype, which really does diverge from UF in practice.
	candidate := Record{
		Raw:        "initial text",
		Host:       "myhost",
		Source:     "/other/path",
		Sourcetype: "otel",
		Index:      "parity",
		Fields: map[string]string{
			"punct":     "...",
			"linecount": "99",
		},
	}
	res := (SubsetValidator{}).Validate(golden, []Record{candidate})
	assert.True(t, res.Match, "unselected fields should be ignored")

	// A candidate differing on a selected field does not.
	candidate.Fields["punct"] = "!!!"
	res = (SubsetValidator{}).Validate(golden, []Record{candidate})
	assert.False(t, res.Match, "selected punct differs")
}

func TestGoldenRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), GoldenFile)
	// Time must not survive the round trip: Record.Time is json:"-".
	recs := []Record{
		{
			Time: time.Now(),
			Raw:  "hi",
			Host: "myhost",
			Fields: map[string]string{
				"punct": "...",
			},
		},
	}
	filter := Expected{
		Raw:    true,
		Host:   true,
		Fields: []string{"punct"},
	}
	require.NoError(t, WriteGolden(path, recs, filter))

	b, err := os.ReadFile(path)
	require.NoError(t, err)
	want := `[
  {
    "fields": {
      "punct": "..."
    },
    "raw": "hi",
    "host": "myhost"
  }
]
`
	assert.Equal(t, want, string(b))

	got, err := LoadGolden(path)
	require.NoError(t, err)
	wantRecs := []Record{
		{
			Raw:  "hi",
			Host: "myhost",
			Fields: map[string]string{
				"punct": "...",
			},
		},
	}
	assert.Equal(t, wantRecs, got)
}

func TestLoadGoldenMissing(t *testing.T) {
	_, err := LoadGolden(filepath.Join(t.TempDir(), GoldenFile))
	require.Error(t, err, "expected error for missing golden")
}

func TestLoadGoldenMalformed(t *testing.T) {
	path := filepath.Join(t.TempDir(), GoldenFile)
	require.NoError(t, os.WriteFile(path, []byte("{not json"), 0o600))
	_, err := LoadGolden(path)
	require.Error(t, err, "expected parse error for malformed golden")
}
