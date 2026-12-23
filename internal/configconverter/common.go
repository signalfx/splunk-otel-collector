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
	"fmt"

	"go.opentelemetry.io/collector/confmap"
)

type convFact struct {
	conv confmap.Converter
}

func (cf *convFact) Create(confmap.ConverterSettings) confmap.Converter {
	return cf.conv
}

type conv struct {
	convertFunc func(context.Context, *confmap.Conf) error
}

func (c *conv) Convert(ctx context.Context, cfg *confmap.Conf) error {
	return c.convertFunc(ctx, cfg)
}

// ConverterFactoryFromFunc creates a ConverterFactory from a convert function.
func ConverterFactoryFromFunc(f func(context.Context, *confmap.Conf) error) confmap.ConverterFactory {
	return &convFact{conv: &conv{convertFunc: f}}
}

// ConverterFactoryFromConverter creates a ConverterFactory from a Converter.
func ConverterFactoryFromConverter(conv confmap.Converter) confmap.ConverterFactory {
	return &convFact{conv: conv}
}

// injectExtension is shared confmap.Converter that automatically injects
// the extension with given typeStr into the service config
func injectExtension(in *confmap.Conf, typeStr string) error {
	if in == nil {
		return nil
	}

	out := in.ToStringMap()

	service, serviceExtensions, err := getServiceExtensions(out)
	if err != nil {
		return err
	}

	extensions := map[string]any{}
	if raw, exists := out["extensions"]; exists && raw != nil {
		var ok bool
		if extensions, ok = raw.(map[string]any); !ok {
			return fmt.Errorf("extensions is of unexpected form (%T): %v", raw, raw)
		}
	}
	if _, exists := extensions[typeStr]; !exists {
		extensions[typeStr] = map[string]any{}
	}
	out["extensions"] = extensions

	service["extensions"] = appendUnique(serviceExtensions, []any{typeStr})
	out["service"] = service

	*in = *confmap.NewFromStringMap(out)
	return nil
}
