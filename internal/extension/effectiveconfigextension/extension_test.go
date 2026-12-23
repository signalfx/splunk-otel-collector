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

package effectiveconfigextension

import (
	"context"
	"expvar"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/extension/extensioncapabilities"
	"go.opentelemetry.io/collector/extension/extensiontest"
	"gopkg.in/yaml.v2"

	"github.com/signalfx/splunk-otel-collector/internal/extension/effectiveconfigextension/internal/metadata"
)

func TestEffectiveConfigExtension_NotifyConfigSnapshot(t *testing.T) {
	tests := []struct {
		name     string
		given    *confmap.Conf
		expected string
	}{
		{
			name:     "valid yaml",
			given:    confmap.NewFromStringMap(map[string]any{"foo": "bar"}),
			expected: "foo: bar\n",
		},
		{
			name:     "nil",
			given:    nil,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			extension := newEffectiveConfigExtension(extensiontest.NewNopSettings(metadata.Type))
			snapshot := extensioncapabilities.NewConfigSnapshot(tt.given, nil)

			err := extension.NotifyConfigSnapshot(context.Background(), snapshot)

			require.NoError(t, err)
			assert.Equal(t, tt.expected, extension.effectiveConfig())
		})
	}
}

func TestEffectiveConfigExtension_PublishExpvar(t *testing.T) {
	ctx := context.Background()
	ext := newEffectiveConfigExtension(extensiontest.NewNopSettings(metadata.Type))
	snapshot := extensioncapabilities.NewConfigSnapshot(confmap.NewFromStringMap(map[string]any{"foo": "bar"}), nil)

	require.NoError(t, ext.Start(ctx, componenttest.NewNopHost()))
	require.NoError(t, ext.NotifyConfigSnapshot(ctx, snapshot))

	v := expvar.Get(effectiveConfigVar)
	assert.Contains(t, v.String(), "foo")

	require.NoError(t, ext.Shutdown(ctx))
}

func TestEffectiveConfigExtension_PublishExpvarTwice(t *testing.T) {
	ctx := context.Background()

	ext := newEffectiveConfigExtension(extensiontest.NewNopSettings(metadata.Type))
	require.NoError(t, ext.Start(ctx, componenttest.NewNopHost()))
	snapshot := extensioncapabilities.NewConfigSnapshot(confmap.NewFromStringMap(map[string]any{"foo": 1}), nil)
	require.NoError(t, ext.NotifyConfigSnapshot(ctx, snapshot))

	ext2 := newEffectiveConfigExtension(extensiontest.NewNopSettings(metadata.Type))
	require.NoError(t, ext2.Start(ctx, componenttest.NewNopHost()))
	snapshot2 := extensioncapabilities.NewConfigSnapshot(confmap.NewFromStringMap(map[string]any{"baz": 2}), nil)
	require.NoError(t, ext2.NotifyConfigSnapshot(ctx, snapshot2))

	v := expvar.Get(effectiveConfigVar)
	assert.Contains(t, v.String(), "baz")

	require.NoError(t, ext.Shutdown(ctx))
	require.NoError(t, ext2.Shutdown(ctx))
}

func TestEffectiveConfigExtension_PlainSecretsRedacted(t *testing.T) {
	const secret = "SHOULD_NOT_BE_VISIBLE"
	kafkaSASL := func() map[string]any {
		return map[string]any{"auth": map[string]any{"sasl": map[string]any{"mechanism": "PLAIN", "username": "u", "password": secret}}}
	}
	kafkaKerberos := func() map[string]any {
		return map[string]any{"auth": map[string]any{"kerberos": map[string]any{"service_name": "kafka", "password": secret}}}
	}
	config := map[string]any{
		"receivers": map[string]any{
			"kafka":           kafkaSASL(),
			"kafka/kerberos":  kafkaKerberos(),
			"kafkametrics":    kafkaSASL(),
			"kafkametrics/kr": kafkaKerberos(),
		},
		"exporters": map[string]any{
			"kafka":             kafkaSASL(),
			"kafka/kerberos":    kafkaKerberos(),
			"splunk_ta_hec_out": map[string]any{"endpoint": "https://hec.example.com", "token": secret},
		},
	}
	snapshot := extensioncapabilities.NewConfigSnapshot(confmap.NewFromStringMap(config), nil)
	ext := newEffectiveConfigExtension(extensiontest.NewNopSettings(metadata.Type))

	require.NoError(t, ext.NotifyConfigSnapshot(context.Background(), snapshot))

	out := ext.effectiveConfig()
	assert.NotContains(t, out, secret)
	assert.Equal(t, 7, strings.Count(out, "[REDACTED]"))
	assert.Contains(t, out, "https://hec.example.com")
}

func TestEffectiveConfigExtension_ReceiverCreatorTemplatesOmitted(t *testing.T) {
	effective := map[string]any{
		"receivers": map[string]any{
			"receiver_creator/1": map[string]any{
				"watch_observers": []any{"host_observer"},
			},
		},
	}
	unexpanded := map[string]any{
		"receivers": map[string]any{
			"receiver_creator/1": map[string]any{
				"watch_observers": []any{"host_observer"},
				"receivers": map[string]any{
					"redis/1": map[string]any{
						"rule":   `type == "port" && port == 6379`,
						"config": map[string]any{"password": "SHOULD_NOT_BE_VISIBLE"},
					},
					"smartagent/postgresql": map[string]any{
						"rule":   `type == "port" && port == 5432`,
						"config": map[string]any{"connectionString": "postgres://u:SHOULD_NOT_BE_VISIBLE@h"},
					},
				},
			},
		},
	}

	snapshot := extensioncapabilities.NewConfigSnapshot(confmap.NewFromStringMap(effective), confmap.NewFromStringMap(unexpanded))
	ext := newEffectiveConfigExtension(extensiontest.NewNopSettings(metadata.Type))

	require.NoError(t, ext.NotifyConfigSnapshot(context.Background(), snapshot))
	out := ext.effectiveConfig()
	assert.NotContains(t, out, "SHOULD_NOT_BE_VISIBLE")
	assert.Contains(t, out, "watch_observers")

	var got map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(out), &got))
	templates := got["receivers"].(map[any]any)["receiver_creator/1"].(map[any]any)["receivers"]
	assert.Equal(t, map[any]any{
		"redis/1":               map[any]any{"config": "[OMITTED]"},
		"smartagent/postgresql": map[any]any{"config": "[OMITTED]"},
	}, templates)
}
