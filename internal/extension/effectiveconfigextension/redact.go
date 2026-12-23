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
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
)

const (
	omittedValue  = "[OMITTED]"
	redactedValue = "[REDACTED]"
)

var receiverCreatorType = component.MustNewType("receiver_creator")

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

func addOmittedTemplates(unexpanded *confmap.Conf, result map[string]any) {
	if unexpanded == nil {
		return
	}
	receivers, _ := result["receivers"].(map[string]any)
	for name, cfg := range receivers {
		id := component.ID{}
		if id.UnmarshalText([]byte(name)) != nil || id.Type() != receiverCreatorType {
			continue
		}
		templates, ok := unexpanded.Get("receivers::" + name + "::receivers").(map[string]any)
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
