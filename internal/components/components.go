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
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/exporter/splunktahecout"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunktabatch"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunktamonitor"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunktascript"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunktatcp"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunktaudp"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/splunktawineventlog"
)

const (
	enableTARunnerFeatureGateID = "enableTARunner"
)

var enableTARunner = featuregate.GlobalRegistry().MustRegister(
	enableTARunnerFeatureGateID,
	featuregate.StageAlpha,
	featuregate.WithRegisterDescription("When enabled, the collector supports working with .conf configuration files via the UF-native `splunk_*` receiver and exporter types. "+
		"When disabled (default), those components are not available and the collector will crash if it tries to run them."),
	featuregate.WithRegisterFromVersion("v0.158.0"),
)

// Get returns the public splunk-otel-collector component set: the shared,
// upstream-only baseline plus the Splunk-specific components. The resulting set
// is identical to what the collector shipped before the baseline split.
//
// The public collector is itself a flavor — it layers the Splunk delta below
// onto baseline.NewBaseline(), exactly as a private flavor (appd, UC) would
// layer its own delta. Feature-gated components are appended inline.
func Get() (otelcol.Factories, error) {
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
		// UF-native receiver types, one per input stanza scheme. Undocumented:
		// they exist to be emitted from a .conf config source, not written by
		// hand in YAML.
		b.AddReceivers(
			splunktamonitor.NewFactory(),
			splunktatcp.NewFactory(),
			splunktaudp.NewFactory(),
			splunktascript.NewFactory(),
			splunktabatch.NewFactory(),
			splunktawineventlog.NewFactory(),
		)

		// UF-native exporter types, one per output stanza kind. [hecout] is
		// experimental and can be removed at any time without notice; [tcpout] is
		// supplied by a flavor registering its own output mapper.
		b.AddExporters(splunktahecout.NewFactory())
	}

	return b.Build()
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
