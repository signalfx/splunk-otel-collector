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
	configsource.SourceSettings `mapstructure:",squash"` // squash ensures fields are correctly decoded in embedded struct
	// RetrievalMode selects the local CP SDK or the CCP REST API. Defaults to "cp".
	RetrievalMode string `mapstructure:"retrieval_mode"`
	// BinaryPath is the path to the CLIPasswordSDK executable used in "cp" mode. It may
	// be an absolute path or a name resolvable on PATH. Defaults to "CLIPasswordSDK".
	BinaryPath string `mapstructure:"binary_path"`
	// AppID is the CyberArk Application ID (AppDescs.AppID) authorized to retrieve the
	// object. Required.
	AppID string `mapstructure:"app_id"`
	// Safe and Object identify a fixed account when Query is unset.
	Safe string `mapstructure:"safe"`
	// Folder is an optional folder within the safe for a fixed lookup.
	Folder string `mapstructure:"folder"`
	Object string `mapstructure:"object"`
	// Query is a Safe-scoped account query, mutually exclusive with Safe, Folder and Object.
	Query string `mapstructure:"query"`
	// Reason appears in the CyberArk audit log.
	Reason string `mapstructure:"reason"`
	// Timeout is the client deadline for one SDK command or HTTP request.
	Timeout time.Duration `mapstructure:"timeout"`
	CCP     *CCPConfig    `mapstructure:"ccp"`
	// AutoRefresh controls whether the config source watches for credential changes. When
	// false (the default) values are fetched once at config resolution and never watched.
	// When true a polling watcher re-fetches on PollInterval and triggers a collector
	// config reload when the retrieved values change.
	AutoRefresh bool `mapstructure:"auto_refresh"`
	// PollInterval is the interval at which the config source re-fetches the object when
	// AutoRefresh is true. Defaults to 1 minute. Ignored when AutoRefresh is false.
	PollInterval time.Duration `mapstructure:"poll_interval"`
}

// CCPConfig contains connection settings specific to the Central Credential Provider.
type CCPConfig struct {
	Endpoint      string                 `mapstructure:"endpoint"`
	RequestMethod string                 `mapstructure:"request_method"`
	TLS           configtls.ClientConfig `mapstructure:"tls"`
}
