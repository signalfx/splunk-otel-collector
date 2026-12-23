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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"

	"github.com/signalfx/splunk-otel-collector/internal/extension/configsourcetelemetryextension"
	"github.com/signalfx/splunk-otel-collector/internal/extension/effectiveconfigextension"
)

func TestInjectExtension(t *testing.T) {
	injectors := map[string]struct {
		inject  func(context.Context, *confmap.Conf) error
		typeStr string
	}{
		"config_source_telemetry": {inject: InjectConfigSourceTelemetryExtension, typeStr: configsourcetelemetryextension.TypeStr},
		"effective_config":        {inject: InjectEffectiveConfigExtension, typeStr: effectiveconfigextension.TypeStr},
	}

	for name, injector := range injectors {
		t.Run(name, func(t *testing.T) {
			t.Run("nil conf", func(t *testing.T) {
				require.NoError(t, injector.inject(t.Context(), nil))
			})

			t.Run("empty conf", func(t *testing.T) {
				conf := confmap.NewFromStringMap(map[string]any{})
				require.NoError(t, injector.inject(t.Context(), conf))

				extensions, ok := conf.ToStringMap()["extensions"].(map[string]any)
				require.True(t, ok)
				assert.Contains(t, extensions, injector.typeStr)
				assert.Equal(t, []any{injector.typeStr}, serviceExtensionsFromConf(t, conf))
			})

			t.Run("existing extensions are kept", func(t *testing.T) {
				conf := confmap.NewFromStringMap(map[string]any{
					"extensions": map[string]any{"health_check": map[string]any{}},
					"service":    map[string]any{"extensions": []any{"health_check"}},
				})
				require.NoError(t, injector.inject(t.Context(), conf))

				extensions, ok := conf.ToStringMap()["extensions"].(map[string]any)
				require.True(t, ok)
				assert.Contains(t, extensions, "health_check")
				assert.Contains(t, extensions, injector.typeStr)
				assert.Equal(t, []any{"health_check", injector.typeStr}, serviceExtensionsFromConf(t, conf))
			})

			t.Run("existing settings are not overwritten", func(t *testing.T) {
				conf := confmap.NewFromStringMap(map[string]any{
					"extensions": map[string]any{injector.typeStr: map[string]any{"custom": "value"}},
				})
				require.NoError(t, injector.inject(t.Context(), conf))

				extensions, ok := conf.ToStringMap()["extensions"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, map[string]any{"custom": "value"}, extensions[injector.typeStr])
			})

			t.Run("already present is not duplicated", func(t *testing.T) {
				conf := confmap.NewFromStringMap(map[string]any{
					"extensions": map[string]any{injector.typeStr: map[string]any{}},
					"service":    map[string]any{"extensions": []any{injector.typeStr}},
				})
				require.NoError(t, injector.inject(t.Context(), conf))
				require.NoError(t, injector.inject(t.Context(), conf))

				assert.Equal(t, []any{injector.typeStr}, serviceExtensionsFromConf(t, conf))
			})

			t.Run("invalid service", func(t *testing.T) {
				conf := confmap.NewFromStringMap(map[string]any{"service": "not-a-map"})
				err := injector.inject(t.Context(), conf)
				require.ErrorContains(t, err, "service is of unexpected form")
			})

			t.Run("invalid extensions", func(t *testing.T) {
				conf := confmap.NewFromStringMap(map[string]any{"extensions": "not-a-map"})
				err := injector.inject(t.Context(), conf)
				require.ErrorContains(t, err, "extensions is of unexpected form")
			})
		})
	}
}

func TestInjectExtensions_BothInjectors(t *testing.T) {
	conf := confmap.NewFromStringMap(map[string]any{})
	require.NoError(t, InjectConfigSourceTelemetryExtension(t.Context(), conf))
	require.NoError(t, InjectEffectiveConfigExtension(t.Context(), conf))

	assert.Equal(t,
		[]any{configsourcetelemetryextension.TypeStr, effectiveconfigextension.TypeStr},
		serviceExtensionsFromConf(t, conf))
}

func serviceExtensionsFromConf(t *testing.T, conf *confmap.Conf) []any {
	t.Helper()
	_, exts, err := getServiceExtensions(conf.ToStringMap())
	require.NoError(t, err)
	return exts
}
