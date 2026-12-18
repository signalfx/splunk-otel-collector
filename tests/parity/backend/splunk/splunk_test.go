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

package splunk

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfigWithDefaults(t *testing.T) {
	clearParityEnv(t)
	c := Config{}.withDefaults()
	assert.Equal(t, defaultImage, c.Image)
	assert.Equal(t, defaultUser, c.User)
	assert.Equal(t, defaultPassword, c.Password)
	assert.Equal(t, 5*time.Minute, c.StartupTimeout)
	assert.GreaterOrEqual(t, len(c.Token), 36)
	custom := Config{Image: "img", Password: "pw", Token: "tok", StartupTimeout: time.Second}.withDefaults()
	assert.Equal(t, "img", custom.Image)
	assert.Equal(t, "pw", custom.Password)
	assert.Equal(t, "tok", custom.Token)
	assert.Equal(t, time.Second, custom.StartupTimeout)
}

func TestStr(t *testing.T) {
	cases := []struct {
		in   any
		want string
	}{
		{
			in:   "hello",
			want: "hello",
		},
		{
			in:   []any{"a", "b"},
			want: "a",
		}, // multivalued: first value
		{
			in:   []any{},
			want: "[]",
		}, // empty multivalue falls through to fmt.Sprint
		{
			in:   nil,
			want: "",
		},
		{
			in:   42,
			want: "42",
		},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, str(c.in))
	}
}

func TestResultToRecord(t *testing.T) {
	r := resultToRecord(map[string]any{
		"_raw":       "line",
		"host":       "h",
		"source":     "s",
		"sourcetype": "st",
		"index":      "i",
		"_time":      "2026-09-23T10:00:00Z",
	})
	assert.Equal(t, "line", r.Raw)
	assert.Equal(t, "h", r.Host)
	assert.Equal(t, "s", r.Source)
	assert.Equal(t, "st", r.Sourcetype)
	assert.Equal(t, "i", r.Index)
	assert.False(t, r.Time.IsZero(), "_time not parsed")
	assert.Empty(t, r.Fields)

	// A malformed _time is ignored, leaving the zero value.
	got := resultToRecord(map[string]any{"_time": "not-a-time"})
	assert.True(t, got.Time.IsZero(), "bad _time should stay zero")
}

// TestResultToRecordFields checks the dynamic search fields a case can select
// land in Record.Fields, and that Splunk's volatile internals do not.
func TestResultToRecordFields(t *testing.T) {
	r := resultToRecord(map[string]any{
		"_raw":        "line",
		"host":        "h",
		"punct":       "--_",
		"linecount":   "1",
		"date_wday":   "wednesday",
		"multivalued": []any{"first", "second"},
		"_bkt":        "main~0~ABC",
		"_cd":         "0:1",
		"_indextime":  "1790000000",
	})
	want := map[string]string{
		"punct":       "--_",
		"linecount":   "1",
		"date_wday":   "wednesday",
		"multivalued": "first",
	}
	assert.Equal(t, want, r.Fields)
}

func TestHECAndMgmtURL(t *testing.T) {
	s := New(Config{Token: "11111111-1111-1111-1111-111111111111"})
	s.hecBase = "https://example.com:8088"
	s.mgmtBase = "https://example.com:8089"

	hec := s.HEC()
	assert.Equal(t, "https://example.com:8088", hec.Endpoint)
	assert.Equal(t, "11111111-1111-1111-1111-111111111111", hec.Token)
	assert.Equal(t, "https://example.com:8089", s.mgmtURL())
}

// newTestSplunk returns a Splunk backend whose management API is served by h
// over TLS, so the REST client paths can run without Docker.
func newTestSplunk(t *testing.T, h http.Handler) *Splunk {
	t.Helper()
	clearParityEnv(t)
	ts := httptest.NewTLSServer(h)
	t.Cleanup(ts.Close)
	s := New(Config{Password: "pw", Token: "tok"})
	s.mgmtBase = ts.URL
	return s
}

// searchMux serves the three-step search job flow (create, poll, read events)
// and records the SPL it was asked to run.
func searchMux(capturedSPL *string, eventsBody string) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/services/search/jobs", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		*capturedSPL = r.FormValue("search")
		_, _ = w.Write([]byte(`{"sid":"S1"}`))
	})
	mux.HandleFunc("/services/search/jobs/S1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"entry":[{"content":{"isDone":true}}]}`))
	})
	mux.HandleFunc("/services/search/jobs/S1/events", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(eventsBody))
	})
	return mux
}

func TestSearch(t *testing.T) {
	var spl string
	s := newTestSplunk(t, searchMux(&spl, `{"results":[{"_raw":"hi","host":"h","index":"i"}]}`))

	recs, err := s.Search(context.Background(), "search index=i")
	require.NoError(t, err)
	require.Len(t, recs, 1)
	assert.Equal(t, "hi", recs[0].Raw)
	assert.Equal(t, "h", recs[0].Host)
	assert.Equal(t, "i", recs[0].Index)
	assert.Equal(t, "search index=i", spl)
}

func TestClean(t *testing.T) {
	var spl string
	s := newTestSplunk(t, searchMux(&spl, `{"results":[]}`))

	require.NoError(t, s.Clean(context.Background(), "index=i"))
	assert.Contains(t, spl, "| delete")
}

func TestSearchNoSid(t *testing.T) {
	s := newTestSplunk(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`)) // no sid
	}))
	_, err := s.Search(context.Background(), "x")
	require.Error(t, err, "expected error when no sid is returned")
}

func TestCreateIndex(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		wantErr bool
	}{
		{
			name:    "created",
			status:  http.StatusCreated,
			wantErr: false,
		},
		{
			name:    "already exists",
			status:  http.StatusConflict,
			wantErr: false,
		},
		{
			name:    "server error",
			status:  http.StatusInternalServerError,
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotName string
			mux := http.NewServeMux()
			mux.HandleFunc("/services/data/indexes", func(w http.ResponseWriter, r *http.Request) {
				_ = r.ParseForm()
				gotName = r.FormValue("name")
				w.WriteHeader(tt.status)
			})
			s := newTestSplunk(t, mux)
			err := s.createIndex(context.Background(), "myidx")
			if tt.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, "myidx", gotName)
		})
	}
}

func TestStopNilContainer(t *testing.T) {
	require.NoError(t, New(Config{}).Stop(context.Background()))
}

func TestConfigEnv(t *testing.T) {
	clearParityEnv(t)
	t.Setenv(EnvHECURL, "http://splunk:8088")
	t.Setenv(EnvMgmtURL, "https://splunk:8089")
	t.Setenv(EnvToken, "env-token")
	t.Setenv(EnvPassword, "env-pw")

	c := Config{}.withDefaults()
	assert.Equal(t, "http://splunk:8088", c.HECURL)
	assert.Equal(t, "https://splunk:8089", c.MgmtURL)
	assert.Equal(t, "env-token", c.Token)
	assert.Equal(t, "env-pw", c.Password)
}

func TestConfigExternalSkipsContainerDefaults(t *testing.T) {
	clearParityEnv(t)
	c := Config{HECURL: "http://splunk:8088", MgmtURL: "https://splunk:8089"}.withDefaults()
	require.True(t, c.external())
	assert.Empty(t, c.Password)
	assert.Empty(t, c.Token)
	assert.Empty(t, c.Image)
	assert.Zero(t, c.StartupTimeout)
	assert.Equal(t, defaultUser, c.User)
}

func TestConfigValidate(t *testing.T) {
	clearParityEnv(t)
	const hec, mgmt = "http://splunk:8088", "https://splunk:8089"

	tests := []struct {
		name    string
		wantErr string
		cfg     Config
	}{
		{
			name:    "container defaults",
			wantErr: "",
			cfg:     Config{},
		},
		{
			name:    "external complete",
			wantErr: "",
			cfg: Config{
				HECURL:   hec,
				MgmtURL:  mgmt,
				Password: "pw",
				Token:    defaultToken,
			},
		},
		{
			name:    "hec without mgmt",
			wantErr: EnvMgmtURL,
			cfg: Config{
				HECURL: hec,
			},
		},
		{
			name:    "mgmt without hec",
			wantErr: EnvHECURL,
			cfg: Config{
				MgmtURL: mgmt,
			},
		},
		{
			name:    "no password",
			wantErr: EnvPassword,
			cfg: Config{
				HECURL:  hec,
				MgmtURL: mgmt,
				Token:   defaultToken,
			},
		},
		{
			name:    "no token",
			wantErr: EnvToken,
			cfg: Config{
				HECURL:   hec,
				MgmtURL:  mgmt,
				Password: "pw",
			},
		},
		{
			name:    "short token",
			wantErr: ">= 36",
			cfg: Config{
				HECURL:   hec,
				MgmtURL:  mgmt,
				Password: "pw",
				Token:    "short",
			},
		},
		{
			name:    "zero guid",
			wantErr: "all-zeros",
			cfg: Config{
				HECURL:   hec,
				MgmtURL:  mgmt,
				Password: "pw",
				Token:    zeroGUID,
			},
		},
		{
			name:    "schemeless",
			wantErr: "scheme",
			cfg: Config{
				HECURL:   "splunk:8088",
				MgmtURL:  mgmt,
				Password: "pw",
				Token:    defaultToken,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.withDefaults().validate()
			if tt.wantErr == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
			}
		})
	}
}

func TestStartExternalSkipsContainer(t *testing.T) {
	clearParityEnv(t)
	var created []string
	mux := http.NewServeMux()
	mux.HandleFunc("/services/data/indexes", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if user, pass, _ := r.BasicAuth(); user != "svc" || pass != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		created = append(created, r.FormValue("name"))
		w.WriteHeader(http.StatusCreated)
	})
	ts := httptest.NewTLSServer(mux)
	t.Cleanup(ts.Close)

	s := New(Config{
		HECURL:   "http://hec.example.com:8088",
		MgmtURL:  ts.URL,
		User:     "svc",
		Password: "pw",
		Token:    defaultToken,
		Indexes: []string{
			"parity_a",
			"parity_b",
		},
	})
	require.NoError(t, s.Start(context.Background()))
	require.Nil(t, s.container)
	hec := s.HEC()
	assert.Equal(t, "http://hec.example.com:8088", hec.Endpoint)
	assert.Equal(t, defaultToken, hec.Token)
	assert.Equal(t, []string{"parity_a", "parity_b"}, created)
	require.NoError(t, s.Stop(context.Background()))
}

func TestStartExternalTrimsTrailingSlash(t *testing.T) {
	clearParityEnv(t)
	s := New(Config{
		HECURL:   "https://hec.example.com:8088/",
		MgmtURL:  "https://mgmt.example.com:8089/",
		Password: "pw",
		Token:    defaultToken,
	})
	require.NoError(t, s.Start(context.Background()))
	assert.Equal(t, "https://hec.example.com:8088", s.HEC().Endpoint)
	assert.Equal(t, "https://mgmt.example.com:8089", s.mgmtURL())
}

func TestSearchUsesConfiguredUser(t *testing.T) {
	clearParityEnv(t)
	var gotUser, spl string
	inner := searchMux(&spl, `{"results":[]}`)
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUser, _, _ = r.BasicAuth()
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)

	s := New(Config{
		HECURL:   "http://hec.example.com:8088",
		MgmtURL:  ts.URL,
		User:     "svc",
		Password: "pw",
		Token:    defaultToken,
	})
	require.NoError(t, s.Start(context.Background()))
	_, err := s.Search(context.Background(), "search index=i")
	require.NoError(t, err)
	assert.Equal(t, "svc", gotUser)
}

func clearParityEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{EnvHECURL, EnvMgmtURL, EnvToken, EnvUser, EnvPassword, EnvImage} {
		t.Setenv(k, "")
	}
}
