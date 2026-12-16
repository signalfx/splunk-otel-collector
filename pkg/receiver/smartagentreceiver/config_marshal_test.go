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

package smartagentreceiver

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"
	"gopkg.in/yaml.v2"

	"github.com/signalfx/signalfx-agent/pkg/monitors/elasticsearch/stats"
)

func newElasticsearchConfig(t *testing.T) *Config {
	t.Helper()
	cfg := CreateDefaultConfig().(*Config)
	require.NoError(t, cfg.Unmarshal(confmap.NewFromStringMap(map[string]any{
		"type":             "elasticsearch",
		"host":             "localhost",
		"port":             "9200",
		"username":         "someuser",
		"password":         "supersecret",
		"intervalSeconds":  5,
		"dimensionClients": []any{"signalfx"},
	})))
	return cfg
}

func marshalConfig(t *testing.T, cfg *Config) map[string]any {
	t.Helper()
	conf := confmap.New()
	require.NoError(t, conf.Marshal(map[string]any{"smartagent": cfg}))
	return conf.ToStringMap()["smartagent"].(map[string]any)
}

func TestConfigMarshalIncludesMonitorSettings(t *testing.T) {
	got := marshalConfig(t, newElasticsearchConfig(t))

	assert.Equal(t, "elasticsearch", got["type"])
	assert.Equal(t, "localhost", got["host"])
	assert.Equal(t, "9200", got["port"])
	assert.Equal(t, 5, got["intervalSeconds"])
	assert.Equal(t, []any{"signalfx"}, got["dimensionClients"])
	assert.Contains(t, got, "endpoint")
}

func TestConfigMarshalRedactsSensitiveValues(t *testing.T) {
	got := marshalConfig(t, newElasticsearchConfig(t))

	assert.Equal(t, "[REDACTED]", got["username"])
	assert.Equal(t, "[REDACTED]", got["password"])

	out, err := yaml.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(out), "supersecret")
	assert.NotContains(t, string(out), "someuser")
}

func TestConfigMarshalDoesNotModifyConfig(t *testing.T) {
	cfg := newElasticsearchConfig(t)

	marshalConfig(t, cfg)

	monitorConfig := cfg.monitorConfig.(*stats.Config)
	assert.Equal(t, "supersecret", monitorConfig.Password)
	assert.Equal(t, "someuser", monitorConfig.Username)
}

func TestConfigMarshalWithoutMonitorConfig(t *testing.T) {
	cfg := CreateDefaultConfig().(*Config)
	cfg.MonitorType = "elasticsearch"
	cfg.Endpoint = "localhost:9200"

	got := marshalConfig(t, cfg)

	assert.Equal(t, "elasticsearch", got["type"])
	assert.Equal(t, "localhost:9200", got["endpoint"])
	assert.NotContains(t, got, "host")
	assert.NotContains(t, got, "password")
}

func TestConfigMarshalRedactsConnectionString(t *testing.T) {
	cfg := CreateDefaultConfig().(*Config)
	require.NoError(t, cfg.Unmarshal(confmap.NewFromStringMap(map[string]any{
		"type":             "sql",
		"dbDriver":         "postgres",
		"connectionString": "host=db user=collector password=supersecret",
		"queries":          []any{},
	})))

	got := marshalConfig(t, cfg)

	assert.Equal(t, "[REDACTED]", got["connectionString"])
	assert.Equal(t, "[REDACTED]", got["dbDriver"])
}

func TestConfigMarshalRedactsRequestBody(t *testing.T) {
	cfg := CreateDefaultConfig().(*Config)
	require.NoError(t, cfg.Unmarshal(confmap.NewFromStringMap(map[string]any{
		"type":        "http",
		"host":        "localhost",
		"port":        80,
		"method":      "POST",
		"requestBody": `{"password":"supersecret"}`,
	})))

	got := marshalConfig(t, cfg)

	assert.Equal(t, "[REDACTED]", got["requestBody"])
	assert.Equal(t, "[REDACTED]", got["method"])
	assert.Equal(t, "localhost", got["host"])
}

func TestConfigMarshalRedactsCookieHeader(t *testing.T) {
	cfg := CreateDefaultConfig().(*Config)
	require.NoError(t, cfg.Unmarshal(confmap.NewFromStringMap(map[string]any{
		"type":        "http",
		"host":        "localhost",
		"port":        80,
		"httpHeaders": map[string]any{"Cookie": "session=supersecret"},
	})))

	out, err := yaml.Marshal(marshalConfig(t, cfg))
	require.NoError(t, err)

	assert.NotContains(t, string(out), "supersecret")
}

func TestConfigMarshalRedactsURLCredentials(t *testing.T) {
	cfg := CreateDefaultConfig().(*Config)
	require.NoError(t, cfg.Unmarshal(confmap.NewFromStringMap(map[string]any{
		"type": "supervisor",
		"url":  "http://collector:supersecret@localhost:9001/RPC2",
	})))

	got := marshalConfig(t, cfg)

	assert.Equal(t, "[REDACTED]", got["url"])
}

func TestConfigMarshalRedactsHostUserInfo(t *testing.T) {
	cfg := CreateDefaultConfig().(*Config)
	require.NoError(t, cfg.Unmarshal(confmap.NewFromStringMap(map[string]any{
		"type": "supervisor",
		"host": "collector:supersecret@localhost",
	})))

	got := marshalConfig(t, cfg)

	assert.Equal(t, "[REDACTED]", got["host"])
}

func TestConfigMarshalReducesEndpoint(t *testing.T) {
	cfg := CreateDefaultConfig().(*Config)
	cfg.MonitorType = "supervisor"
	cfg.Endpoint = "http://collector:supersecret@localhost:9001/RPC2?token=x"

	got := marshalConfig(t, cfg)

	assert.Equal(t, "http://localhost:9001", got["endpoint"])
}
