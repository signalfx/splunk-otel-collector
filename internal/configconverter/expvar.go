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
	"gopkg.in/yaml.v2"
)

const effectiveConfigVar = "splunk.config.effective"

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
	if service := conf.Get("service"); service != nil {
		typed["service"] = service
	}

	redacted := confmap.New()
	err = redacted.Marshal(typed)
	if err != nil {
		return "", fmt.Errorf("failed to marshal redacted config: %w", err)
	}

	out, err := yaml.Marshal(redacted.ToStringMap())
	if err != nil {
		return "", fmt.Errorf("failed to encode config as yaml: %w", err)
	}

	return string(out), nil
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
