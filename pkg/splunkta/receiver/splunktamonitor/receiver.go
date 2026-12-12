// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

// Package splunktamonitor is a UF-native monitor receiver wrapper. Its confmap
// config carries the fields of a resolved [monitor://...] stanza
// (include/exclude/truncate/event_breaker plus the resource attrs) and
// rebuilds the underlying monitorreceiver.
//
// The type is registered so a .conf config source can emit it. It is
// undocumented and not intended to be written by hand in YAML.
package splunktamonitor

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/monitorreceiver"
)

// TypeStr is the UF-native monitor receiver type.
const TypeStr = "splunk_ta_monitor"

// Config is the UF-native, confmap-serializable monitor config. Stanza params
// with no modeled field land in Extra and are passed through to tabuilder, so an
// unmodeled UF setting is neither dropped nor rejected by strict unmarshal.
// Props and Transforms carry the resolved props/transforms set.
type Config struct {
	Extra          map[string]string `mapstructure:",remain"`
	Index          string            `mapstructure:"index,omitempty"`
	Source         string            `mapstructure:"source,omitempty"`
	Sourcetype     string            `mapstructure:"sourcetype,omitempty"`
	Host           string            `mapstructure:"host,omitempty"`
	EventBreaker   string            `mapstructure:"event_breaker,omitempty"`
	Path           string            `mapstructure:"path"`
	BlacklistPaths []string          `mapstructure:"blacklist_paths,omitempty"`
	Props          []conf.Prop       `mapstructure:"props,omitempty"`
	Transforms     []conf.Transform  `mapstructure:"transforms,omitempty"`
	Truncate       int               `mapstructure:"truncate,omitempty"`
}

// Validate rejects a config with no path. The path is the monitored target and
// there is no meaningful default, so without it the receiver would silently watch
// the wrong thing.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Path) == "" {
		return errors.New(TypeStr + ": path is required")
	}
	if c.Truncate < 0 {
		return fmt.Errorf(TypeStr+": truncate must not be negative, got %d", c.Truncate)
	}
	for _, path := range c.BlacklistPaths {
		if !filepath.IsAbs(path) {
			return errors.New(TypeStr + ": global blacklist path must be absolute")
		}
	}
	return nil
}

type splunkMonitor struct{}

func (splunkMonitor) CreateLogs(ctx context.Context, set receiver.Settings, cfg component.Config, nextConsumer consumer.Logs) (receiver.Logs, error) {
	c := cfg.(*Config)
	f := monitorreceiver.NewFactory()
	set.ID = component.NewIDWithName(f.Type(), c.Path)
	return f.CreateLogs(ctx, set, monitorreceiver.Config{
		Input:          c.input(),
		Props:          c.Props,
		Transforms:     c.Transforms,
		BlacklistPaths: c.BlacklistPaths,
	}, nextConsumer)
}

// input rebuilds the resolved stanza this config was emitted from, which is what
// tabuilder dispatches on.
func (c *Config) input() conf.Input {
	return conf.Input{
		Configuration: conf.Configuration{
			Stanza: conf.Stanza{
				Name:   "monitor://" + c.Path,
				Params: c.params(),
			},
		},
	}
}

func (c *Config) params() conf.Params {
	params := conf.InputParams(conf.ResourceAttrs{
		Index:      c.Index,
		Source:     c.Source,
		Sourcetype: c.Sourcetype,
		Host:       c.Host,
	}, c.Extra)

	if c.EventBreaker != "" {
		params = append(params, conf.Param{Name: "EVENT_BREAKER", Value: c.EventBreaker})
	}
	if c.Truncate > 0 {
		params = append(params, conf.Param{Name: "TRUNCATE", Value: strconv.Itoa(c.Truncate)})
	}
	return params
}

// NewFactory returns the UF-native monitor receiver factory.
// It maps its own [monitor://...] stanzas, so the .conf provider models no
// input kind itself.
func NewFactory() splunkconf.MappingReceiverFactory {
	return mappingFactory{Factory: receiver.NewFactory(
		component.MustNewType(TypeStr),
		func() component.Config { return &Config{} },
		receiver.WithLogs(splunkMonitor{}.CreateLogs, component.StabilityLevelAlpha),
	)}
}
