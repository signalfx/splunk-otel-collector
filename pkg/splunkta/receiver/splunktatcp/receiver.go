// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

// Package splunktatcp is a UF-native TCP receiver wrapper. Its confmap config
// carries the fields of resolved TCP stanzas and builds a receiver for each
// TCP port.
//
// The type is registered so a .conf config source can emit it. It is
// undocumented and not intended to be written by hand in YAML.
package splunktatcp

import (
	"context"
	"fmt"
	"net"
	"strconv"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/config/configtls"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/tcpreceiver"
)

// TypeStr is the UF-native TCP receiver type.
const TypeStr = "splunk_ta_tcp"

// Config is the UF-native, confmap-serializable TCP receiver config. Stanza
// params with no modeled field land in Extra. Props and Transforms carry the
// resolved props/transforms set for the first stanza on the listener.
type Config struct {
	TLS             *configtls.ServerConfig `mapstructure:"tls,omitempty"`
	Extra           map[string]string       `mapstructure:",remain"`
	ListenAddress   string                  `mapstructure:"listen_address,omitempty"`
	Index           string                  `mapstructure:"index,omitempty"`
	Source          string                  `mapstructure:"source,omitempty"`
	Sourcetype      string                  `mapstructure:"sourcetype,omitempty"`
	Host            string                  `mapstructure:"host,omitempty"`
	Sender          string                  `mapstructure:"sender,omitempty"`
	AcceptFrom      string                  `mapstructure:"accept_from,omitempty"`
	ConnectionHost  string                  `mapstructure:"connection_host,omitempty"`
	Props           []conf.Prop             `mapstructure:"props,omitempty"`
	Transforms      []conf.Transform        `mapstructure:"transforms,omitempty"`
	AdditionalPeers []PeerConfig            `mapstructure:"additional_peers,omitempty"`
	Port            int                     `mapstructure:"port,omitempty"`
}

// PeerConfig holds the metadata preferences for another stanza on the same TCP port.
type PeerConfig struct {
	Sender         string           `mapstructure:"sender,omitempty"`
	ConnectionHost string           `mapstructure:"connection_host,omitempty"`
	Index          string           `mapstructure:"index,omitempty"`
	Source         string           `mapstructure:"source,omitempty"`
	Sourcetype     string           `mapstructure:"sourcetype,omitempty"`
	Host           string           `mapstructure:"host,omitempty"`
	Props          []conf.Prop      `mapstructure:"props,omitempty"`
	Transforms     []conf.Transform `mapstructure:"transforms,omitempty"`
}

// Validate requires a usable port. UF's port-only stanza form ([tcp://5514])
// leaves the address empty, which means every interface, so an empty
// ListenAddress is valid; a zero port is not, since it would bind an arbitrary
// one.
func (c *Config) Validate() error {
	if c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf(TypeStr+": port must be between 1 and 65535, got %d", c.Port)
	}
	if c.TLS != nil {
		if err := c.TLS.Validate(); err != nil {
			return fmt.Errorf("%s: %w", TypeStr, err)
		}
	}
	return nil
}

type splunkTCP struct{}

func (splunkTCP) CreateLogs(ctx context.Context, set receiver.Settings, cfg component.Config, nextConsumer consumer.Logs) (receiver.Logs, error) {
	c := cfg.(*Config)
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if _, present := c.Extra[handshakeTimeoutKey]; c.TLS != nil && present {
		set.Logger.Warn("sslServerHandshakeTimeout is unsupported for raw TCP TLS")
	}
	peers := make([]tcpreceiver.PeerConfig, 0, len(c.AdditionalPeers)+1)
	peers = append(peers, tcpreceiver.PeerConfig{
		Sender:         c.Sender,
		ConnectionHost: c.ConnectionHost,
		Attrs: conf.ResourceAttrs{
			Index:      c.Index,
			Source:     c.Source,
			Sourcetype: c.Sourcetype,
			Host:       c.Host,
		},
		Props:      c.Props,
		Transforms: c.Transforms,
	})
	for _, peer := range c.AdditionalPeers {
		peers = append(peers, tcpreceiver.PeerConfig{
			Sender:         peer.Sender,
			ConnectionHost: peer.ConnectionHost,
			Attrs: conf.ResourceAttrs{
				Index:      peer.Index,
				Source:     peer.Source,
				Sourcetype: peer.Sourcetype,
				Host:       peer.Host,
			},
			Props:      peer.Props,
			Transforms: peer.Transforms,
		})
	}
	return tcpreceiver.CreateListener(ctx, set, c.listenAddress(), c.AcceptFrom, c.TLS, peers, nextConsumer)
}

// Keep the unsupported setting through confmap so the listener can report it.
func (c *Config) rememberHandshakeTimeout(value string) {
	if c.Extra == nil {
		c.Extra = make(map[string]string)
	}
	c.Extra[handshakeTimeoutKey] = value
}

func (c *Config) listenAddress() string {
	address := c.ListenAddress
	if address == "" {
		address = "0.0.0.0"
	}
	return net.JoinHostPort(address, strconv.Itoa(c.Port))
}

// NewFactory returns the UF-native TCP receiver factory.
// It maps its own [tcp://...] stanzas, so the .conf provider models no input
// kind itself.
func NewFactory() splunkconf.MappingReceiverFactory {
	return mappingFactory{Factory: receiver.NewFactory(
		component.MustNewType(TypeStr),
		func() component.Config { return &Config{} },
		receiver.WithLogs(splunkTCP{}.CreateLogs, component.StabilityLevelAlpha),
	)}
}
