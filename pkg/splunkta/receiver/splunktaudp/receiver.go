// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

// Package splunktaudp is a UF-native UDP receiver wrapper. Its confmap config
// carries the fields of a resolved UDP stanza into the stanza UDP adapter.
//
// The type is registered so a .conf config source can emit it. It is
// undocumented and not intended to be written by hand in YAML.
package splunktaudp

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strconv"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/udpreceiver"
)

// TypeStr is the UF-native UDP receiver type.
const TypeStr = "splunk_ta_udp"

// Config is the UF-native, confmap-serializable UDP receiver config. Stanza
// params with no modeled field land in Extra. Props and Transforms carry the resolved props/transforms set.
type Config struct {
	AcceptFrom     *string           `mapstructure:"accept_from,omitempty"`
	RemoteAddress  string            `mapstructure:"remote_address,omitempty"`
	ConnectionHost string            `mapstructure:"connection_host,omitempty"`
	Extra          map[string]string `mapstructure:",remain"`
	ListenAddress  string            `mapstructure:"listen_address,omitempty"`
	Index          string            `mapstructure:"index,omitempty"`
	Source         string            `mapstructure:"source,omitempty"`
	Sourcetype     string            `mapstructure:"sourcetype,omitempty"`
	Host           string            `mapstructure:"host,omitempty"`
	Props          []conf.Prop       `mapstructure:"props,omitempty"`
	Transforms     []conf.Transform  `mapstructure:"transforms,omitempty"`
	Port           int               `mapstructure:"port,omitempty"`
}

// Validate requires a usable port. UF's port-only stanza form ([udp://5514])
// leaves the address empty, which means every interface, so an empty
// ListenAddress is valid; a zero port is not, since it would bind an arbitrary
// one.
func (c *Config) Validate() error {
	if c.Port <= 0 || c.Port > 65535 {
		return fmt.Errorf(TypeStr+": port must be between 1 and 65535, got %d", c.Port)
	}
	if c.RemoteAddress != "" {
		remote, err := netip.ParseAddr(c.RemoteAddress)
		if err != nil || remote.Zone() != "" {
			return fmt.Errorf("UDP sender %q must be an IP address", c.RemoteAddress)
		}
		remote = remote.Unmap()
		if remote.IsUnspecified() {
			return fmt.Errorf("UDP sender %q must be a specific IP address", c.RemoteAddress)
		}
		listenAddress := c.listenAddress()
		if bindIP, err := netip.ParseAddr(listenAddress); err == nil && remote.Is4() != bindIP.Unmap().Is4() {
			return fmt.Errorf("UDP sender %q and local bind %q must use the same address family", c.RemoteAddress, listenAddress)
		}
	}
	switch c.ConnectionHost {
	case "", "ip", "dns", "none":
		return nil
	default:
		return fmt.Errorf(TypeStr+": unsupported connection_host %q", c.ConnectionHost)
	}
}

type splunkUDP struct{}

func (splunkUDP) CreateLogs(ctx context.Context, set receiver.Settings, cfg component.Config, nextConsumer consumer.Logs) (receiver.Logs, error) {
	c := cfg.(*Config)
	if err := c.Validate(); err != nil {
		return nil, err
	}
	factory := udpreceiver.NewFactory()
	set.ID = component.NewIDWithName(factory.Type(), set.ID.Name())
	bindIP, _ := netip.ParseAddr(c.listenAddress())
	return factory.CreateLogs(ctx, set, udpreceiver.Config{
		Input:          c.input(),
		Props:          c.Props,
		Transforms:     c.Transforms,
		AcceptFrom:     c.AcceptFrom,
		RemoteAddress:  c.RemoteAddress,
		ConnectionHost: c.ConnectionHost,
		IPv4Only:       bindIP.Unmap().Is4(),
	}, nextConsumer)
}

func (c *Config) listenAddress() string {
	if c.ListenAddress == "" {
		return "0.0.0.0"
	}
	return c.ListenAddress
}

// input passes the local UDP endpoint and event metadata to the stanza adapter.
func (c *Config) input() conf.Input {
	return conf.Input{
		Configuration: conf.Configuration{
			Stanza: conf.Stanza{
				Name: "udp://" + net.JoinHostPort(c.listenAddress(), strconv.Itoa(c.Port)),
				Params: conf.InputParams(conf.ResourceAttrs{
					Index:      c.Index,
					Source:     c.Source,
					Sourcetype: c.Sourcetype,
					Host:       c.Host,
				}, c.Extra),
			},
		},
	}
}

// NewFactory returns the UF-native UDP receiver factory.
// It maps its own [udp://...] stanzas, so the .conf provider models no input
// kind itself.
func NewFactory() splunkconf.MappingReceiverFactory {
	return mappingFactory{Factory: receiver.NewFactory(
		component.MustNewType(TypeStr),
		func() component.Config { return &Config{} },
		receiver.WithLogs(splunkUDP{}.CreateLogs, component.StabilityLevelAlpha),
	)}
}
