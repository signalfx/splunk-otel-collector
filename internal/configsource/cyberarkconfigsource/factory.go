// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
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

package cyberarkconfigsource

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"go.opentelemetry.io/collector/component"
	"go.uber.org/zap"

	"github.com/signalfx/splunk-otel-collector/internal/configsource"
)

const (
	// The "type" of CyberArk config sources in configuration.
	typeStr = "cyberark"

	defaultPollInterval = time.Minute
	defaultBinaryPath   = "CLIPasswordSDK"
	defaultTimeout      = 35 * time.Second

	retrievalModeCP  = "cp"
	retrievalModeCCP = "ccp"
)

// Private error types to help with testability.
type (
	errMissingAppID            struct{ error }
	errMissingSafe             struct{ error }
	errMissingObject           struct{ error }
	errNonPositivePollInterval struct{ error }
	errUnsupportedMode         struct{ error }
)

type cyberarkFactory struct{}

func (c *cyberarkFactory) Type() component.Type {
	return component.MustNewType(typeStr)
}

func (c *cyberarkFactory) CreateDefaultConfig() configsource.Settings {
	return &Config{
		SourceSettings: configsource.NewSourceSettings(component.MustNewID(typeStr)),
		RetrievalMode:  retrievalModeCP,
		PollInterval:   defaultPollInterval,
		Timeout:        defaultTimeout,
	}
}

func (c *cyberarkFactory) CreateConfigSource(ctx context.Context, settings configsource.Settings, logger *zap.Logger) (configsource.ConfigSource, error) {
	cfg := *settings.(*Config)
	switch cfg.RetrievalMode {
	case "", retrievalModeCP:
		cfg.RetrievalMode = retrievalModeCP
		if cfg.CCP != nil {
			return nil, errors.New("ccp settings require retrieval_mode: ccp")
		}
	case retrievalModeCCP:
		if cfg.BinaryPath != "" {
			return nil, errors.New("binary_path is only supported in cp mode")
		}
		if cfg.CCP == nil {
			return nil, errors.New("ccp.endpoint is required in ccp mode")
		}
	default:
		return nil, &errUnsupportedMode{errors.New("retrieval_mode must be cp or ccp")}
	}

	if strings.TrimSpace(cfg.AppID) == "" {
		return nil, &errMissingAppID{errors.New("app_id cannot be empty")}
	}
	if err := cfg.validateLookup(); err != nil {
		return nil, err
	}
	if cfg.AutoRefresh && cfg.PollInterval <= 0 {
		return nil, &errNonPositivePollInterval{errors.New("poll_interval must be positive when auto_refresh is enabled")}
	}
	if cfg.Timeout <= 0 {
		return nil, errors.New("timeout must be positive")
	}
	return newConfigSource(ctx, &cfg, logger)
}

func (c *Config) validateLookup() error {
	if c.Query != "" {
		if c.Safe != "" || c.Folder != "" || c.Object != "" {
			return errors.New("query cannot be combined with safe, folder, or object")
		}
		return validateQuery(c.Query)
	}
	if strings.TrimSpace(c.Safe) == "" {
		return &errMissingSafe{errors.New("safe cannot be empty")}
	}
	if strings.TrimSpace(c.Object) == "" {
		return &errMissingObject{errors.New("object cannot be empty")}
	}
	for _, item := range []struct{ name, value string }{
		{"safe", c.Safe}, {"object", c.Object}, {"folder", c.Folder},
	} {
		// CP joins fixed lookup fields into a semicolon-delimited query.
		if strings.ContainsRune(item.value, ';') {
			return fmt.Errorf("%s cannot contain the query delimiter ';'", item.name)
		}
		if strings.ContainsFunc(item.value, unicode.IsControl) {
			return fmt.Errorf("%s cannot contain control characters", item.name)
		}
	}
	return nil
}

func validateQuery(query string) error {
	fields := map[string]string{}
	for field := range strings.SplitSeq(strings.TrimSuffix(query, ";"), ";") {
		key, value, ok := strings.Cut(field, "=")
		if strings.ContainsFunc(key, unicode.IsControl) {
			return errors.New("query property names cannot contain control characters")
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if !ok || key == "" {
			return errors.New("query must contain semicolon-separated property=value terms")
		}
		if strings.ContainsFunc(key, unicode.IsSpace) {
			return errors.New("query property names cannot contain whitespace")
		}
		if strings.ContainsFunc(value, unicode.IsControl) {
			return fmt.Errorf("query property %q cannot contain control characters", key)
		}
		if _, exists := fields[key]; exists {
			return fmt.Errorf("query contains duplicate property %q", key)
		}
		fields[key] = strings.TrimSpace(value)
	}
	if fields["safe"] == "" || (fields["object"] == "" && fields["username"] == "" && fields["virtualusername"] == "") {
		return errors.New("query requires Safe and one of Object, UserName, or VirtualUsername")
	}
	return nil
}

// NewFactory creates a factory for CyberArk ConfigSource objects.
func NewFactory() configsource.Factory {
	return &cyberarkFactory{}
}
