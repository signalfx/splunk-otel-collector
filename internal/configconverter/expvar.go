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
	"sync"

	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/otelcol"
	"gopkg.in/yaml.v2"
)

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

		expvar.Publish("splunk.config.effective", expvar.Func(func() any {
			instance := expvarConverterInstance
			instance.effectiveMutex.RLock()
			defer instance.effectiveMutex.RUnlock()
			return instance.effective
		}))
	})

	return expvarConverterInstance
}

func (e *ExpvarConverter) Convert(ctx context.Context, conf *confmap.Conf) error {
	cfg, err := redactedYAML(ctx, e.componentFactories, conf.ToStringMap())
	if err != nil {
		return err
	}
	e.effectiveMutex.Lock()
	defer e.effectiveMutex.Unlock()
	e.effective = cfg
	return nil
}

const staticScheme = "static"

type staticConfigProvider struct {
	data map[string]any
}

func (e staticConfigProvider) Retrieve(_ context.Context, _ string, _ confmap.WatcherFunc) (*confmap.Retrieved, error) {
	return confmap.NewRetrieved(e.data)
}

func (e staticConfigProvider) Scheme() string {
	return staticScheme
}

func (e staticConfigProvider) Shutdown(_ context.Context) error {
	return nil
}

func newStaticConfigFactory(data map[string]any) confmap.ProviderFactory {
	return confmap.NewProviderFactory(func(_ confmap.ProviderSettings) confmap.Provider {
		return staticConfigProvider{data: data}
	})
}

func redactedYAML(ctx context.Context, factories func() (otelcol.Factories, error), config map[string]any) (string, error) {
	components, err := factories()
	if err != nil {
		return "", fmt.Errorf("failed to create component factories: %w", err)
	}

	provider, err := otelcol.NewConfigProvider(otelcol.ConfigProviderSettings{
		ResolverSettings: confmap.ResolverSettings{
			URIs:              []string{staticScheme + ":effective"},
			ProviderFactories: []confmap.ProviderFactory{newStaticConfigFactory(config)},
		},
	})
	if err != nil {
		return "", fmt.Errorf("failed to create config: %w", err)
	}

	defer func() {
		_ = provider.Shutdown(ctx)
	}()

	cfg, err := provider.Get(ctx, components)
	if err != nil {
		return "", fmt.Errorf("failed to get config: %w", err)
	}

	redacted := confmap.New()
	err = redacted.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("failed to marshal redacted config: %w", err)
	}

	out, err := yaml.Marshal(redacted.ToStringMap())
	if err != nil {
		return "", fmt.Errorf("failed to encode config as yaml: %w", err)
	}

	return string(out), nil
}
