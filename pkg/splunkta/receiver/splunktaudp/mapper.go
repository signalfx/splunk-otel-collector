// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktaudp

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/receiver"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/stanza"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/netinput"
)

const kind = "udp"

type mappingFactory struct {
	receiver.Factory
}

var _ splunkconf.InputMapperWithSettings = mappingFactory{}

func (f mappingFactory) MapInputs(c splunkconf.Conf) (map[string]component.Config, error) {
	configs, _, err := f.MapInputsWithSettings(c, "", nil, nil, "")
	return configs, err
}

func (mappingFactory) InputMapperSettings(c splunkconf.Conf) ([]string, []string, bool) {
	for _, input := range c.Inputs {
		if input.Name.Kind == kind {
			return nil, []string{"general"}, true
		}
	}
	return nil, nil, false
}

func (mappingFactory) MapInputsWithSettings(c splunkconf.Conf, _ string, _ map[string]conf.Params, server conf.Map, bindIP string) (map[string]component.Config, map[string][]string, error) {
	out := make(map[string]component.Config)
	claims := make(map[string][]string)
	ports := make(map[int]string)
	for _, in := range c.Inputs {
		if in.Name.Kind != kind {
			continue
		}
		cfg, err := mapInput(in, server["general"]["listenOnIPv6"], bindIP)
		if err != nil {
			return nil, nil, fmt.Errorf("[%s]: %w", in.Configuration.Stanza.Name, err)
		}
		name := in.Configuration.Stanza.Name
		if previous, exists := ports[cfg.Port]; exists {
			return nil, nil, fmt.Errorf("multiple UDP stanzas on port %d are unsupported: [%s] and [%s]", cfg.Port, previous, name)
		}
		ports[cfg.Port] = name
		out[name] = cfg
		claims[name] = []string{name}
	}
	return out, claims, nil
}

func mapInput(in splunkconf.Input, listenOnIPv6, bindIP string) (*Config, error) {
	sender, portText, err := net.SplitHostPort(stanza.ListenAddress(in.Name.Target))
	if err != nil {
		return nil, fmt.Errorf("invalid UDP target: %w", err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, fmt.Errorf("invalid UDP port %q", portText)
	}
	if sender != "" {
		addr, parseErr := netip.ParseAddr(sender)
		if parseErr != nil || addr.Zone() != "" {
			return nil, fmt.Errorf("UDP sender %q must be an IP address", sender)
		}
		sender = addr.Unmap().String()
	}

	st := in.Configuration.Stanza
	listenAddress, err := udpBindAddress(st.Params, listenOnIPv6, bindIP)
	if err != nil {
		return nil, err
	}
	attrs := splunkconf.StanzaAttrs(st, "acceptFrom", "connection_host", "listenOnIPv6")
	cfg := &Config{
		ListenAddress:  listenAddress,
		Port:           port,
		RemoteAddress:  sender,
		Index:          attrs.Index,
		Source:         attrs.Source,
		Sourcetype:     attrs.Sourcetype,
		Host:           attrs.Host,
		Extra:          attrs.Extra,
		Props:          in.Props,
		Transforms:     in.Transforms,
		ConnectionHost: "ip",
	}
	if p := st.Params.Get("connection_host"); p != nil {
		cfg.ConnectionHost = strings.ToLower(p.Value)
	}
	if p := st.Params.Get("acceptFrom"); p != nil {
		if _, err = netinput.ParsePeerPolicy(p.Value); err != nil {
			return nil, err
		}
		cfg.AcceptFrom = &p.Value
	}
	if cfg.Source == "" {
		cfg.Source = "udp:" + strconv.Itoa(port)
	}
	if cfg.Sourcetype == "" {
		cfg.Sourcetype = "udp:" + strconv.Itoa(port)
	}
	return cfg, cfg.Validate()
}

func udpBindAddress(params conf.Params, listenOnIPv6, bindIP string) (string, error) {
	if bindIP != "" {
		address, err := netip.ParseAddr(bindIP)
		if err != nil || address.Zone() != "" || (address.Is6() && address.IsUnspecified()) {
			return "", errors.New("SPLUNK_BINDIP must be an IPv4 address or a specific IPv6 address")
		}
		return address.Unmap().String(), nil
	}
	if p := params.Get("listenOnIPv6"); p != nil {
		listenOnIPv6 = p.Value
	}
	switch strings.ToLower(listenOnIPv6) {
	case "", "no", "false", "f", "0":
		return "0.0.0.0", nil
	default:
		return "", fmt.Errorf("UDP listenOnIPv6=%q requires an explicit SPLUNK_BINDIP", listenOnIPv6)
	}
}
