// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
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

package cyberarkconfigsource

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.uber.org/zap"
)

func TestCyberArkFactory_CreateConfigSource(t *testing.T) {
	factory := NewFactory()
	assert.Equal(t, component.MustNewType("cyberark"), factory.Type())

	// baseCfg returns a minimal valid config that individual cases mutate.
	baseCfg := func() *Config {
		return &Config{
			RetrievalMode: retrievalModeCP,
			Timeout:       defaultTimeout,
			AppID:         "collector-app",
			Safe:          "DBSecrets",
			Object:        "prod-db",
			PollInterval:  defaultPollInterval,
		}
	}

	tests := []struct {
		mutate  func(*Config)
		wantErr error
		name    string
	}{
		{
			name:    "unsupported_mode",
			mutate:  func(c *Config) { c.RetrievalMode = "unsupported" },
			wantErr: &errUnsupportedMode{},
		},
		{
			name:    "missing_app_id",
			mutate:  func(c *Config) { c.AppID = "" },
			wantErr: &errMissingAppID{},
		},
		{
			name:    "missing_safe",
			mutate:  func(c *Config) { c.Safe = "" },
			wantErr: &errMissingSafe{},
		},
		{
			name:    "missing_object",
			mutate:  func(c *Config) { c.Object = "" },
			wantErr: &errMissingObject{},
		},
		{
			name: "auto_refresh_without_poll_interval",
			mutate: func(c *Config) {
				c.AutoRefresh = true
				c.PollInterval = 0
			},
			wantErr: &errNonPositivePollInterval{},
		},
		{
			name:   "success_static",
			mutate: func(*Config) {},
		},
		{
			name: "success_auto_refresh",
			mutate: func(c *Config) {
				c.AutoRefresh = true
				c.PollInterval = 30 * time.Second
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := baseCfg()
			tt.mutate(cfg)

			actual, err := factory.CreateConfigSource(context.Background(), cfg, zap.NewNop())
			if tt.wantErr != nil {
				require.Error(t, err)
				assert.Nil(t, actual)
			} else {
				require.NoError(t, err)
				assert.NotNil(t, actual)
			}
		})
	}
}

func TestCyberArkFactory_CreateDefaultConfig(t *testing.T) {
	cfg := NewFactory().CreateDefaultConfig().(*Config)
	assert.Equal(t, retrievalModeCP, cfg.RetrievalMode)
	assert.Empty(t, cfg.BinaryPath)
	assert.Equal(t, defaultPollInterval, cfg.PollInterval)
	assert.Equal(t, defaultTimeout, cfg.Timeout)
	assert.False(t, cfg.AutoRefresh)
}

func TestValidateSharedLookup(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  Config
		ok   bool
	}{
		{name: "fixed", cfg: Config{Safe: "dev", Object: "account"}, ok: true},
		{name: "dual account", cfg: Config{Query: "Safe=dev;Address=db.example;VirtualUsername=monitor"}, ok: true},
		{name: "query by user", cfg: Config{Query: "safe=dev;UserName=monitor;"}, ok: true},
		{name: "mixed", cfg: Config{Safe: "dev", Query: "Safe=dev;Object=account"}},
		{name: "query without safe", cfg: Config{Query: "UserName=monitor"}},
		{name: "blank query", cfg: Config{Query: " "}},
		{name: "duplicate property", cfg: Config{Query: "Safe=dev;Object=one;object=two"}},
		{name: "invalid fixed value", cfg: Config{Safe: "dev", Object: "account;Safe=other"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.validateLookup()
			if tt.ok {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestCCPRejectsInsecureOrAmbiguousSettings(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*Config)
		expect string
	}{
		{"binary path", func(c *Config) { c.BinaryPath = "/mock-sdk" }, "binary_path"},
		{"http", func(c *Config) { c.CCP.Endpoint = "http://ccp.example/api/Accounts" }, "HTTPS"},
		{"userinfo", func(c *Config) { c.CCP.Endpoint = "https://user:secret@ccp.example/api/Accounts" }, "HTTPS"},
		{"skip verification", func(c *Config) { c.CCP.TLS.InsecureSkipVerify = true }, "verify"},
		{"missing key", func(c *Config) { c.CCP.TLS.CertFile = "/mock-cert" }, "ccp.tls"},
		{"invalid method", func(c *Config) { c.CCP.RequestMethod = "put" }, "request_method"},
		{"nonpositive timeout", func(c *Config) { c.Timeout = 0 }, "timeout"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			factory := NewFactory()
			cfg := factory.CreateDefaultConfig().(*Config)
			cfg.RetrievalMode = retrievalModeCCP
			cfg.AppID, cfg.Safe, cfg.Object = "test", "dev", "sql"
			cfg.CCP = &CCPConfig{Endpoint: "https://ccp.example/api/Accounts"}
			tt.change(cfg)
			_, err := factory.CreateConfigSource(t.Context(), cfg, zap.NewNop())
			require.ErrorContains(t, err, tt.expect)
			assert.NotContains(t, err.Error(), "secret")
		})
	}
}

func TestCPAndCCPModeSettings(t *testing.T) {
	factory := NewFactory()
	cfg := factory.CreateDefaultConfig().(*Config)
	cfg.AppID, cfg.Safe, cfg.Object = "collector", "dev", "account"

	_, err := factory.CreateConfigSource(t.Context(), cfg, zap.NewNop())
	require.NoError(t, err)

	cfg.CCP = &CCPConfig{Endpoint: "https://ccp.example/api/Accounts"}
	_, err = factory.CreateConfigSource(t.Context(), cfg, zap.NewNop())
	require.ErrorContains(t, err, "require retrieval_mode: ccp")

	cfg.CCP = nil
	cfg.RetrievalMode = retrievalModeCCP
	_, err = factory.CreateConfigSource(t.Context(), cfg, zap.NewNop())
	require.ErrorContains(t, err, "ccp.endpoint is required")
}

func TestLookupValidationIdentifiesInvalidField(t *testing.T) {
	for _, tc := range []struct {
		want   string
		config Config
	}{
		{want: `duplicate property "object"`, config: Config{Query: "Safe=dev;Object=one;object=two"}},
		{want: "safe cannot contain control characters", config: Config{Safe: "dev\tteam", Object: "one"}},
		{want: "object cannot contain the query delimiter", config: Config{Safe: "dev", Object: "one;Other=two"}},
		{want: "property names cannot contain whitespace", config: Config{Query: "Safe=dev;User Name=one"}},
		{want: `property "object" cannot contain control characters`, config: Config{Query: "Safe=dev;Object=one\nother"}},
	} {
		err := tc.config.validateLookup()
		require.ErrorContains(t, err, tc.want)
	}
}
