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
	"context"
	"expvar"
	"fmt"
	"log"
	"sync"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/otelcol"
	"go.opentelemetry.io/collector/service"
	"go.opentelemetry.io/collector/service/telemetry"
	"gopkg.in/yaml.v2"
)

const (
	effectiveConfigVar = "splunk.config.effective"
	omittedValue       = "[OMITTED]"
	redactedValue      = "[REDACTED]"
)

var receiverCreatorType = component.MustNewType("receiver_creator")

var _ confmap.Converter = (*ExpvarConverter)(nil)

var (
	expvarConverterInstance *ExpvarConverter
	expvarConverterOnce     sync.Once
)

type ExpvarConverter struct {
	componentFactories func() (otelcol.Factories, error)
	effective          string
	effectiveMutex     sync.RWMutex
}

// GetExpvarConverter returns the singleton instance of expvarConverter that publishes
// "splunk.config.effective": a string with the effective configuration being used by the collector.
// All the sensitive values are redacted.
// A componentFactories function is used only on the first call.
func GetExpvarConverter(componentFactories func() (otelcol.Factories, error)) *ExpvarConverter {
	expvarConverterOnce.Do(func() {
		expvarConverterInstance = &ExpvarConverter{
			componentFactories: componentFactories,
		}

		expvar.Publish(effectiveConfigVar, expvar.Func(func() any {
			instance := expvarConverterInstance
			instance.effectiveMutex.RLock()
			defer instance.effectiveMutex.RUnlock()
			return instance.effective
		}))
	})

	return expvarConverterInstance
}

func (e *ExpvarConverter) Convert(_ context.Context, conf *confmap.Conf) error {
	cfg, err := redactedYAML(e.componentFactories, conf.ToStringMap())
	if err != nil {
		// Exposing the effective config is a diagnostic feature, it must not prevent the collector from starting.
		log.Printf("WARNING: Unable to update %q, keeping the previous value: %v", effectiveConfigVar, err)
		return nil
	}
	e.effectiveMutex.Lock()
	defer e.effectiveMutex.Unlock()
	e.effective = cfg
	return nil
}

// redactedYAML unmarshals the component sections of the already resolved config into the typed configs
// of their factories and encodes them back, so that `configopaque` types redact sensitive values.
func redactedYAML(factories func() (otelcol.Factories, error), config map[string]any) (string, error) {
	components, err := factories()
	if err != nil {
		return "", fmt.Errorf("failed to create component factories: %w", err)
	}

	conf := confmap.NewFromStringMap(config)

	typed := make(map[string]any)
	err = unmarshalComponents(conf, "receivers", components.Receivers, typed)
	if err != nil {
		return "", err
	}
	err = unmarshalComponents(conf, "processors", components.Processors, typed)
	if err != nil {
		return "", err
	}
	err = unmarshalComponents(conf, "exporters", components.Exporters, typed)
	if err != nil {
		return "", err
	}
	err = unmarshalComponents(conf, "connectors", components.Connectors, typed)
	if err != nil {
		return "", err
	}
	err = unmarshalComponents(conf, "extensions", components.Extensions, typed)
	if err != nil {
		return "", err
	}
	err = unmarshalService(conf, components.Telemetry, typed)
	if err != nil {
		return "", err
	}

	redacted := confmap.New()
	err = redacted.Marshal(typed)
	if err != nil {
		return "", fmt.Errorf("failed to marshal redacted config: %w", err)
	}

	result := redacted.ToStringMap()
	addOmittedTemplates(conf, result)
	redactPlainSecrets(result)

	out, err := yaml.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("failed to encode config as yaml: %w", err)
	}

	return string(out), nil
}

// plainSecretPaths lists secrets that are plain strings in their component configs, so typed marshaling can't redact them.
// The Kafka ones can be dropped once https://github.com/open-telemetry/opentelemetry-collector-contrib/issues/53896 is fixed.
var plainSecretPaths = map[string]map[string][][]string{
	"receivers": {
		"kafka":        kafkaPasswordPaths,
		"kafkametrics": kafkaPasswordPaths,
	},
	"exporters": {
		"kafka":             kafkaPasswordPaths,
		"splunk_ta_hec_out": {{"token"}},
	},
}

var kafkaPasswordPaths = [][]string{
	{"auth", "sasl", "password"},
	{"auth", "kerberos", "password"},
}

// redactPlainSecrets replaces the values at plainSecretPaths with a redaction marker.
func redactPlainSecrets(result map[string]any) {
	for section, byType := range plainSecretPaths {
		components, _ := result[section].(map[string]any)
		for name, cfg := range components {
			id := component.ID{}
			if id.UnmarshalText([]byte(name)) != nil {
				continue
			}
			for _, path := range byType[id.Type().String()] {
				redactPath(cfg, path)
			}
		}
	}
}

func redactPath(node any, path []string) {
	m, ok := node.(map[string]any)
	if !ok {
		return
	}
	if len(path) == 1 {
		if v, ok := m[path[0]].(string); ok && v != "" {
			m[path[0]] = redactedValue
		}
		return
	}
	redactPath(m[path[0]], path[1:])
}

func addOmittedTemplates(conf *confmap.Conf, result map[string]any) {
	receivers, _ := result["receivers"].(map[string]any)
	for name, cfg := range receivers {
		id := component.ID{}
		if id.UnmarshalText([]byte(name)) != nil || id.Type() != receiverCreatorType {
			continue
		}
		templates, ok := conf.Get("receivers::" + name + "::receivers").(map[string]any)
		if !ok || len(templates) == 0 {
			continue
		}
		omitted := make(map[string]any, len(templates))
		for templateID := range templates {
			omitted[templateID] = map[string]any{"config": omittedValue}
		}
		cfgMap, ok := cfg.(map[string]any)
		if !ok {
			cfgMap = make(map[string]any)
			receivers[name] = cfgMap
		}
		cfgMap["receivers"] = omitted
	}
}

func unmarshalService(conf *confmap.Conf, telemetryFactory telemetry.Factory, out map[string]any) error {
	if !conf.IsSet("service") {
		return nil
	}
	section, err := conf.Sub("service")
	if err != nil {
		return fmt.Errorf("failed to read \"service\": %w", err)
	}
	cfg := service.Config{Telemetry: telemetryFactory.CreateDefaultConfig()}
	if err = section.Unmarshal(&cfg); err != nil {
		return fmt.Errorf("failed to unmarshal \"service\": %w", err)
	}
	out["service"] = cfg
	return nil
}

func unmarshalComponents[F configFactory](conf *confmap.Conf, key string, factories map[component.Type]F, out map[string]any) error {
	section, err := conf.Sub(key)
	if err != nil {
		return fmt.Errorf("failed to read %q: %w", key, err)
	}

	ids := make(map[component.ID]map[string]any)
	if err = section.Unmarshal(&ids); err != nil {
		return fmt.Errorf("failed to read %q: %w", key, err)
	}
	if len(ids) == 0 {
		return nil
	}

	configs := make(map[component.ID]component.Config, len(ids))
	for id := range ids {
		factory, ok := factories[id.Type()]
		if !ok {
			return fmt.Errorf("unknown type: %q for id: %q in %q", id.Type(), id, key)
		}

		sub, err := section.Sub(id.String())
		if err != nil {
			return fmt.Errorf("failed to read %q in %q: %w", id, key, err)
		}

		cfg := factory.CreateDefaultConfig()
		if err = sub.Unmarshal(&cfg); err != nil {
			return fmt.Errorf("failed to unmarshal %q in %q: %w", id, key, err)
		}
		configs[id] = cfg
	}

	out[key] = configs
	return nil
}

type configFactory interface {
	CreateDefaultConfig() component.Config
}
