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

	"go.opentelemetry.io/collector/confmap"

	"github.com/signalfx/splunk-otel-collector/internal/extension/configsourcetelemetryextension"
)

// InjectConfigSourceTelemetryExtension is a confmap.Converter that automatically injects
// the config_source_telemetry extension into the service config.
func InjectConfigSourceTelemetryExtension(_ context.Context, in *confmap.Conf) error {
	return injectExtension(in, configsourcetelemetryextension.TypeStr)
}
