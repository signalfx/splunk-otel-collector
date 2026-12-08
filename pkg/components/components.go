// Copyright Splunk, Inc.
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

// Package components provides the default Splunk OTel Collector component set.
package components

import (
	"maps"

	"go.opentelemetry.io/collector/featuregate"
	"go.opentelemetry.io/collector/otelcol"

	"github.com/signalfx/splunk-otel-collector/baseline"
	"github.com/signalfx/splunk-otel-collector/internal/exporter/splunkmodinputexporter"
	"github.com/signalfx/splunk-otel-collector/internal/extension/configsourcetelemetryextension"
	"github.com/signalfx/splunk-otel-collector/internal/extension/diskqueuestorageextension"
	"github.com/signalfx/splunk-otel-collector/internal/extension/splunkauthextension"
	"github.com/signalfx/splunk-otel-collector/internal/receiver/discoveryreceiver"
	"github.com/signalfx/splunk-otel-collector/internal/receiver/gnmireceiver"
	"github.com/signalfx/splunk-otel-collector/internal/receiver/promqlreceiver"
	"github.com/signalfx/splunk-otel-collector/internal/receiver/ptpreceiver"
	"github.com/signalfx/splunk-otel-collector/pkg/extension/oracleencodingextension"
	"github.com/signalfx/splunk-otel-collector/pkg/extension/smartagentextension"
	"github.com/signalfx/splunk-otel-collector/pkg/receiver/smartagentreceiver"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/exporter/splunkhecout"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunkbatch"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunkmonitor"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunkscript"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunktcp"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunkudp"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunkwineventlog"
)

const (
	enableTARunnerFeatureGateDescription = "When enabled, the collector supports working with .conf configuration files via the UF-native `splunk_*` receiver and exporter types. " +
		"When disabled (default), those components are not available and the collector will crash if it tries to run them."
	enableTARunnerFeatureGateID      = "enableTARunner"
	enableTARunnerFeatureGateVersion = "v0.158.0"
)

var enableTARunner = featuregate.GlobalRegistry().MustRegister(
	enableTARunnerFeatureGateID,
	featuregate.StageAlpha,
	featuregate.WithRegisterDescription(enableTARunnerFeatureGateDescription),
	featuregate.WithRegisterFromVersion(enableTARunnerFeatureGateVersion),
)

// NewSplunkBuilder returns the baseline component set with the default Splunk
// components added. Callers can add their own factories before calling Build.
func NewSplunkBuilder() *baseline.Baseline {
	b := baseline.NewBaseline()

	b.AddExporters(splunkmodinputexporter.NewFactory())
	b.AddExtensions(
		splunkauthextension.NewFactory(),
		configsourcetelemetryextension.NewFactory(),
		oracleencodingextension.NewFactory(),
		smartagentextension.NewFactory(),
		diskqueuestorageextension.NewFactory(),
	)
	b.AddReceivers(
		discoveryreceiver.NewFactory(),
		gnmireceiver.NewFactory(),
		promqlreceiver.NewFactory(),
		ptpreceiver.NewFactory(),
		smartagentreceiver.NewFactory(),
	)
	if enableTARunner.IsEnabled() {
		// These receivers are emitted from .conf configuration, not written by
		// hand in YAML.
		b.AddReceivers(
			splunkmonitor.NewFactory(),
			splunktcp.NewFactory(),
			splunkudp.NewFactory(),
			splunkscript.NewFactory(),
			splunkbatch.NewFactory(),
			splunkwineventlog.NewFactory(),
		)
		// hecout is experimental; tcpout is supplied by flavors that register
		// their own output mapper.
		b.AddExporters(splunkhecout.NewFactory())
	}

	return b
}

// Get returns the default Splunk OTel Collector component set.
func Get() (otelcol.Factories, error) {
	return NewSplunkBuilder().Build()
}

// ApplyTARunnerFeatureGate removes UF-native factories when the feature is disabled.
func ApplyTARunnerFeatureGate(factories otelcol.Factories) otelcol.Factories {
	if enableTARunner.IsEnabled() {
		return factories
	}

	factories.Exporters = maps.Clone(factories.Exporters)
	delete(factories.Exporters, splunkhecout.NewFactory().Type())

	factories.Receivers = maps.Clone(factories.Receivers)
	delete(factories.Receivers, splunkmonitor.NewFactory().Type())
	delete(factories.Receivers, splunktcp.NewFactory().Type())
	delete(factories.Receivers, splunkudp.NewFactory().Type())
	delete(factories.Receivers, splunkscript.NewFactory().Type())
	delete(factories.Receivers, splunkbatch.NewFactory().Type())
	delete(factories.Receivers, splunkwineventlog.NewFactory().Type())

	return factories
}
