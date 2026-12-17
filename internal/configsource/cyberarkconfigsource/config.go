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

package cyberarkconfigsource

import (
	"time"

	"go.opentelemetry.io/collector/config/configtls"

	"github.com/signalfx/splunk-otel-collector/internal/configsource"
)

// Config holds the configuration for the creation of CyberArk config source objects.
type Config struct {
	CCP                         *CCPConfig `mapstructure:"ccp,omitempty"`
	configsource.SourceSettings `mapstructure:",squash"`
	Object                      string        `mapstructure:"object,omitempty"`
	AppID                       string        `mapstructure:"app_id"`
	Safe                        string        `mapstructure:"safe,omitempty"`
	Folder                      string        `mapstructure:"folder,omitempty"`
	BinaryPath                  string        `mapstructure:"binary_path,omitempty"`
	Query                       string        `mapstructure:"query,omitempty"`
	Reason                      string        `mapstructure:"reason,omitempty"`
	RetrievalMode               string        `mapstructure:"retrieval_mode,omitempty"`
	Timeout                     time.Duration `mapstructure:"timeout,omitempty"`
	PollInterval                time.Duration `mapstructure:"poll_interval,omitempty"`
	AutoRefresh                 bool          `mapstructure:"auto_refresh,omitempty"`
}

// CCPConfig contains connection settings specific to the Central Credential Provider.
type CCPConfig struct {
	Endpoint      string                 `mapstructure:"endpoint"`
	RequestMethod string                 `mapstructure:"request_method,omitempty"`
	TLS           configtls.ClientConfig `mapstructure:"tls,omitempty"`
}
