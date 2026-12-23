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

package configconverter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"expvar"
	"log"
	"os"
	"strings"
	"testing"

	"github.com/open-telemetry/opentelemetry-collector-contrib/exporter/kafkaexporter"
	"github.com/open-telemetry/opentelemetry-collector-contrib/extension/headerssetterextension"
	"github.com/open-telemetry/opentelemetry-collector-contrib/receiver/kafkametricsreceiver"
	"github.com/open-telemetry/opentelemetry-collector-contrib/receiver/kafkareceiver"
	"github.com/open-telemetry/opentelemetry-collector-contrib/receiver/receivercreator"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/exporter/otlpexporter"
	"go.opentelemetry.io/collector/extension"
	"go.opentelemetry.io/collector/otelcol"
	"go.opentelemetry.io/collector/receiver"
	"go.opentelemetry.io/collector/receiver/otlpreceiver"
	"go.opentelemetry.io/collector/service/telemetry/otelconftelemetry"
	"gopkg.in/yaml.v2"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/exporter/splunktahecout"
)

func TestGetExpvarConverter(t *testing.T) {
	converter1 := GetExpvarConverter(testFactories(t))
	converter2 := GetExpvarConverter(testFactories(t))

	// Verify both calls return the same instance (singleton)
	assert.Same(t, converter1, converter2)

	// Verify the converter is properly initialized
	assert.NotNil(t, converter1)
	assert.NotNil(t, converter1.effective)
	assert.Nil(t, expvar.Get("splunk.config.initial"))

	// Verify expvar variables are published
	effectiveVar := expvar.Get("splunk.config.effective")
	assert.NotNil(t, effectiveVar)
}

func TestExpvarConverter_Convert(t *testing.T) {
	converter := GetExpvarConverter(testFactories(t))

	configData := map[string]any{
		"receivers": map[string]any{
			"otlp": map[string]any{
				"protocols": map[string]any{
					"grpc": nil,
					"http": nil,
				},
			},
		},
		"exporters": map[string]any{
			"otlp": map[string]any{
				"headers": map[string]any{
					"secret": "top_secret",
				},
				"endpoint": "localhost:4137",
			},
		},
		"service": map[string]any{
			"pipelines": map[string]any{
				"traces": map[string]any{
					"receivers": []any{"otlp"},
					"exporters": []any{"otlp"},
				},
			},
		},
	}

	conf := confmap.NewFromStringMap(configData)
	err := converter.Convert(context.Background(), conf)

	require.NoError(t, err)

	given := publishedEffectiveConfig(t)
	assert.NotContains(t, given, "top_secret")
	assert.Contains(t, given, "[REDACTED]")
	assert.Contains(t, given, "localhost:4137")
}

func TestExpvarConverter_ConvertInvalidConfig(t *testing.T) {
	converter := GetExpvarConverter(testFactories(t))

	configData := map[string]any{
		"receivers": map[string]any{
			"otlp": map[string]any{
				"protocols": map[string]any{
					"grpc": nil,
					"http": nil,
				},
			},
		},
		"exporters": map[string]any{
			"otlp": map[string]any{
				"headers": map[string]any{
					"secret": "top_secret",
				},
				"endpoint": "localhost:4137",
			},
			"debug": nil,
		},
		"service": map[string]any{
			"pipelines": map[string]any{
				"traces": map[string]any{
					"receivers": []any{"otlp"},
					"exporters": []any{"debug"},
				},
			},
		},
	}

	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	conf := confmap.NewFromStringMap(configData)
	err := converter.Convert(context.Background(), conf)

	require.NoError(t, err)
	assert.Contains(t, logs.String(), "WARNING")
	assert.Contains(t, logs.String(), "debug")
	assert.NotContains(t, logs.String(), "top_secret")
	assert.NotContains(t, publishedEffectiveConfig(t), "top_secret")
}

func TestExpvarConverter_ConvertKeepsLastSuccessful(t *testing.T) {
	converter := GetExpvarConverter(testFactories(t))

	configData := map[string]any{
		"receivers": map[string]any{
			"otlp": map[string]any{
				"protocols": map[string]any{
					"grpc": nil,
					"http": nil,
				},
			},
		},
		"exporters": map[string]any{
			"otlp": map[string]any{
				"headers": map[string]any{
					"secret": "top_secret",
				},
				"endpoint": "localhost:4137",
			},
		},
		"service": map[string]any{
			"pipelines": map[string]any{
				"traces": map[string]any{
					"receivers": []any{"otlp"},
					"exporters": []any{"otlp"},
				},
			},
		},
	}

	conf := confmap.NewFromStringMap(configData)
	err := converter.Convert(context.Background(), conf)

	require.NoError(t, err)

	before := publishedEffectiveConfig(t)

	conf = confmap.NewFromStringMap(map[string]any{
		"exporters": map[string]any{
			"unknown": map[string]any{},
		},
	})
	err = converter.Convert(context.Background(), conf)
	require.NoError(t, err)
	assert.Equal(t, before, publishedEffectiveConfig(t))
}

func TestExpvarConverter_Convert_EmptyConfig(t *testing.T) {
	converter := GetExpvarConverter(testFactories(t))

	conf := confmap.NewFromStringMap(map[string]any{})
	err := converter.Convert(context.Background(), conf)

	require.NoError(t, err)
	assert.NotEmpty(t, converter.effective)
}

func TestExpvarConverter_SingletonPersistence(t *testing.T) {
	// First access creates the singleton
	converter1 := GetExpvarConverter(testFactories(t))

	conf := confmap.NewFromStringMap(map[string]any{
		"exporters": map[string]any{
			"otlp": map[string]any{
				"endpoint": "localhost:8888",
			},
		},
	})
	err := converter1.Convert(context.Background(), conf)
	require.NoError(t, err)

	// Second access should return the same instance with preserved state
	converter2 := GetExpvarConverter(testFactories(t))
	assert.Same(t, converter1, converter2)
	assert.Contains(t, converter2.effective, "localhost:8888")
}

func TestRedactedYAML_OpaqueValuesRedacted(t *testing.T) {
	getComponentFactories := testFactories(t)

	config := map[string]any{
		"receivers": map[string]any{
			"otlp": map[string]any{},
		},
		"exporters": map[string]any{
			"otlp": map[string]any{
				"endpoint": "localhost:4317",
				"headers": map[string]any{
					"token": "top_secret",
				},
			},
		},
		"service": map[string]any{
			"pipelines": map[string]any{
				"traces": map[string]any{
					"receivers": []any{"otlp"},
					"exporters": []any{"otlp"},
				},
			},
		},
	}

	out, err := redactedYAML(getComponentFactories, config)
	require.NoError(t, err)
	assert.NotContains(t, out, "top_secret")
	assert.Contains(t, out, "[REDACTED]")
	assert.Contains(t, out, "localhost:4317")
}

func TestRedactedYAML_InvalidConfig(t *testing.T) {
	getComponentFactories := testFactories(t)

	config := map[string]any{
		"receivers": map[string]any{
			"otlp": map[string]any{},
		},
		"exporters": map[string]any{
			"signalfx": map[string]any{
				"secret": "top_secret",
			},
		},
		"service": map[string]any{
			"pipelines": map[string]any{
				"traces": map[string]any{
					"receivers": []any{"otlp"},
					"exporters": []any{"signalfx"},
				},
			},
		},
	}

	out, err := redactedYAML(getComponentFactories, config)
	require.Error(t, err)
	require.ErrorContains(t, err, "unknown type: \"signalfx\"")
	assert.NotContains(t, err.Error(), "top_secret")
	assert.Empty(t, out)
}

func TestRedactedYAML_InvalidFactories(t *testing.T) {
	getComponentFactories := func() (otelcol.Factories, error) {
		return otelcol.Factories{}, errors.New("factories error")
	}

	config := map[string]any{
		"receivers": map[string]any{
			"otlp": map[string]any{},
		},
		"exporters": map[string]any{
			"otlp": map[string]any{
				"endpoint": "localhost:4317",
				"headers": map[string]any{
					"token": "top_secret",
				},
			},
		},
		"service": map[string]any{
			"pipelines": map[string]any{
				"traces": map[string]any{
					"receivers": []any{"otlp"},
					"exporters": []any{"otlp"},
				},
			},
		},
	}

	out, err := redactedYAML(getComponentFactories, config)
	require.Error(t, err)
	require.ErrorContains(t, err, "factories error")
	assert.Empty(t, out)
}

func TestRedactedYAML_HeadersSetterRedacted(t *testing.T) {
	getComponentFactories := testFactories(t)
	config := map[string]any{
		"extensions": map[string]any{
			"headers_setter": map[string]any{
				"headers": []any{
					map[string]any{
						"action":        "upsert",
						"key":           "X-SF-TOKEN",
						"from_context":  "X-SF-TOKEN",
						"default_value": "SHOULD_NOT_BE_VISIBLE",
					},
				},
			},
		},
		"service": map[string]any{
			"extensions": []any{"headers_setter"},
		},
	}

	out, err := redactedYAML(getComponentFactories, config)
	require.NoError(t, err)
	assert.NotContains(t, out, "SHOULD_NOT_BE_VISIBLE")
	assert.Contains(t, out, "X-SF-TOKEN")
	assert.Contains(t, out, "[REDACTED]")
}

func TestRedactedYAML_ServiceTelemetryHeadersRedacted(t *testing.T) {
	config := map[string]any{
		"service": map[string]any{
			"telemetry": map[string]any{
				"metrics": map[string]any{
					"level": "detailed",
					"readers": []any{
						map[string]any{
							"periodic": map[string]any{
								"exporter": map[string]any{
									"otlp": map[string]any{
										"protocol": "http/protobuf",
										"endpoint": "https://ingest.example.com",
										"headers": []any{
											map[string]any{"name": "X-SF-TOKEN", "value": "SHOULD_NOT_BE_VISIBLE"},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	out, err := redactedYAML(testFactories(t), config)
	require.NoError(t, err)
	assert.NotContains(t, out, "SHOULD_NOT_BE_VISIBLE")
	assert.Contains(t, out, "X-SF-TOKEN")
	assert.Contains(t, out, "https://ingest.example.com")
}

func TestRedactedYAML_ReceiverCreatorTemplatesOmitted(t *testing.T) {
	config := map[string]any{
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
						"config": map[string]any{"connectionString": "postgres://u:SHOULD_NOT_BE_VISIBLE@h"}, //nolint:gosec // test fixture, not a real credential
					},
				},
			},
		},
	}

	out, err := redactedYAML(testFactories(t), config)
	require.NoError(t, err)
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

func TestRedactedYAML_PlainSecretsRedacted(t *testing.T) {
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

	out, err := redactedYAML(testFactories(t), config)
	require.NoError(t, err)
	assert.NotContains(t, out, secret)
	assert.Equal(t, 7, strings.Count(out, "[REDACTED]"))
	assert.Contains(t, out, "https://hec.example.com")
}

func TestRedactedYAML_DollarSignsPreserved(t *testing.T) {
	// Values arrive already expanded, so `$${env:HOME}` in the user config is the literal `${env:HOME}` here.
	tests := map[string]string{
		"escaped reference": "${env:HOME}:4317",
		"lone dollar":       "host$name:4317",
		"trailing dollar":   "host$",
		"double dollar":     "host$$name:4317",
		"escaped default":   "${env:UNSET_VAR:-fallback}:4317",
	}

	for name, endpoint := range tests {
		t.Run(name, func(t *testing.T) {
			config := map[string]any{
				"receivers": map[string]any{"otlp": map[string]any{}},
				"exporters": map[string]any{
					"otlp": map[string]any{"endpoint": endpoint},
				},
				"service": map[string]any{
					"pipelines": map[string]any{
						"traces": map[string]any{
							"receivers": []any{"otlp"},
							"exporters": []any{"otlp"},
						},
					},
				},
			}

			out, err := redactedYAML(testFactories(t), config)
			require.NoError(t, err)

			var parsed struct {
				Exporters struct {
					OTLP struct {
						Endpoint string `yaml:"endpoint"`
					} `yaml:"otlp"`
				} `yaml:"exporters"`
			}
			require.NoError(t, yaml.Unmarshal([]byte(out), &parsed))
			assert.Equal(t, endpoint, parsed.Exporters.OTLP.Endpoint)
		})
	}
}

func TestRedactedYAML_DollarSignsInListsPreserved(t *testing.T) {
	config := map[string]any{
		"extensions": map[string]any{
			"headers_setter": map[string]any{
				"headers": []any{
					map[string]any{
						"action":       "upsert",
						"key":          "X-${env:HOME}",
						"from_context": "X-$ctx",
					},
				},
			},
		},
		"service": map[string]any{
			"extensions": []any{"headers_setter"},
		},
	}

	out, err := redactedYAML(testFactories(t), config)
	require.NoError(t, err)
	assert.Contains(t, out, "X-${env:HOME}")
	assert.Contains(t, out, "X-$ctx")
}

func publishedEffectiveConfig(t *testing.T) string {
	t.Helper()
	var out string
	require.NoError(t, json.Unmarshal([]byte(expvar.Get("splunk.config.effective").String()), &out))
	return out
}

func testFactories(t *testing.T) func() (otelcol.Factories, error) {
	t.Helper()
	exporters, err := otelcol.MakeFactoryMap[exporter.Factory](otlpexporter.NewFactory(), kafkaexporter.NewFactory(), splunktahecout.NewFactory())
	require.NoError(t, err)
	receivers, err := otelcol.MakeFactoryMap[receiver.Factory](otlpreceiver.NewFactory(), receivercreator.NewFactory(), kafkareceiver.NewFactory(), kafkametricsreceiver.NewFactory())
	require.NoError(t, err)
	extensions, err := otelcol.MakeFactoryMap[extension.Factory](headerssetterextension.NewFactory())
	require.NoError(t, err)

	return func() (otelcol.Factories, error) {
		return otelcol.Factories{
			Exporters:  exporters,
			Receivers:  receivers,
			Extensions: extensions,
			Telemetry:  otelconftelemetry.NewFactory(),
		}, nil
	}
}
