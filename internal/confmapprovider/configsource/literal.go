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

package configsource

import (
	"context"
	"crypto/rand"
	"maps"
	"strings"
	"sync"

	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/confmap/xconfmap"
)

// LiteralStringConverter restores protected values after provider expansion and
// before other config converters read the configuration.
func (pw *ProviderWrapper) LiteralStringConverter() confmap.ConverterFactory {
	if pw.literals == nil {
		pw.literals = &literalValues{}
	}
	return confmap.NewConverterFactory(func(confmap.ConverterSettings) confmap.Converter {
		return pw.literals
	})
}

// A token holds the place of a literal across provider resolution. Escaping
// dollar signs alone is insufficient when an identical URI elsewhere in an
// interpolated string can cause the resolver to replace both occurrences.
func protectLiteral(protected map[string]string, value string) string {
	token := "__splunk_config_source_literal_" + rand.Text() + "__"
	protected[token] = value
	return token
}

type literalValues struct {
	values map[string]string
	mu     sync.Mutex
}

func (l *literalValues) add(values map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.values == nil {
		l.values = make(map[string]string, len(values))
	}
	maps.Copy(l.values, values)
}

func (l *literalValues) remove(values map[string]string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for token := range values {
		delete(l.values, token)
	}
}

func (l *literalValues) Convert(_ context.Context, conf *confmap.Conf) error {
	l.mu.Lock()
	values := l.values
	l.values = nil
	l.mu.Unlock()
	if len(values) == 0 {
		return nil
	}
	pairs := make([]string, 0, 2*len(values))
	for token, value := range values {
		pairs = append(pairs, token, value)
	}
	replacer := strings.NewReplacer(pairs...)
	data := xconfmap.ToStringMapRaw(conf)
	restoreLiterals(replacer, data)
	*conf = *confmap.NewFromStringMap(data)
	return nil
}

func restoreLiterals(replacer *strings.Replacer, value any) any {
	switch v := value.(type) {
	case string:
		return replacer.Replace(v)
	case map[string]any:
		for key, item := range v {
			v[key] = restoreLiterals(replacer, item)
		}
	case []any:
		for i, item := range v {
			v[i] = restoreLiterals(replacer, item)
		}
	case xconfmap.ExpandedValue:
		v.Value = restoreLiterals(replacer, v.Value)
		v.Original = replacer.Replace(v.Original)
		return v
	}
	return value
}
