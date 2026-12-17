// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

// Package udpreceiver implements the UDP receiver.
package udpreceiver

import (
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/stanza"
)

// Config holds the configuration for the UDP receiver.
type Config struct {
	AcceptFrom     *string          `mapstructure:"-"`
	RemoteAddress  string           `mapstructure:"-"`
	ConnectionHost string           `mapstructure:"-"`
	Input          conf.Input       `mapstructure:"-"`
	BaseDir        string           `mapstructure:"-"`
	Transforms     []conf.Transform `mapstructure:"-"`
	Props          []conf.Prop      `mapstructure:"-"`
	IPv4Only       bool             `mapstructure:"-"`
}

// Validate validates the Config.
func (cfg *Config) Validate() error {
	_, err := stanza.ParseName(cfg.Input.Configuration.Stanza.Name)
	return err
}

func (cfg Config) needsSender() bool {
	return cfg.IPv4Only || cfg.AcceptFrom != nil || cfg.RemoteAddress != "" || cfg.ConnectionHost == "ip" || cfg.ConnectionHost == "dns"
}
