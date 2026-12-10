// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktatcp

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/receiver"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/stanza"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/netinput"
)

const (
	kind    = "tcp"
	tlsKind = "tcp-ssl"
)

type mappingFactory struct {
	receiver.Factory
}

var _ splunkconf.InputMapperWithSettings = mappingFactory{}

func (mappingFactory) InputMapperSettings(c splunkconf.Conf) ([]string, []string, bool) {
	var raw bool
	for _, input := range c.Inputs {
		switch input.Name.Kind {
		case tlsKind:
			return []string{"splunktcp", "SSL"}, []string{"general", "sslConfig"}, true
		case kind:
			raw = true
		}
	}
	if raw {
		return []string{"splunktcp"}, []string{"general"}, true
	}
	return nil, nil, false
}

func (m mappingFactory) MapInputs(c splunkconf.Conf) (map[string]component.Config, error) {
	configs, _, err := m.MapInputsWithSettings(c, "", nil, nil, "")
	return configs, err
}

func (mappingFactory) MapInputsWithSettings(c splunkconf.Conf, root string, globals map[string]conf.Params, server conf.Map, bindIP string) (map[string]component.Config, map[string][]string, error) {
	inputByName := make(map[string]splunkconf.Input)
	for _, input := range c.Inputs {
		if input.Name.Kind == kind || input.Name.Kind == tlsKind {
			inputByName[input.Configuration.Stanza.Name] = input
		}
	}

	out := make(map[string]component.Config)
	claims := make(map[string][]string)
	if len(inputByName) == 0 {
		return out, claims, nil
	}
	bind, err := localBindAddress(bindIP)
	if err != nil {
		return nil, nil, err
	}

	// UF visits raw TCP stanzas in name order. The first matching sender
	// supplies metadata and the last stanza on a port sets its shared ACL.
	keys := make(map[int]string)
	for _, name := range slices.Sorted(maps.Keys(inputByName)) {
		input := inputByName[name]
		cfg, err := mapRawInput(input, globals["splunktcp"], server["general"]["listenOnIPv6"], bindIP, bind)
		if err != nil {
			return nil, nil, fmt.Errorf("[%s]: %w", name, err)
		}
		if input.Name.Kind == tlsKind {
			cfg.TLS, err = mapTLS(root, input.Configuration.Stanza.Params, globals["SSL"], server["sslConfig"])
			if err != nil {
				return nil, nil, fmt.Errorf("[%s]: %w", name, err)
			}
			for _, key := range tlsSettings {
				delete(cfg.Extra, key)
			}
		}
		if key, exists := keys[cfg.Port]; exists {
			primary := out[key].(*Config)
			if !reflect.DeepEqual(primary.TLS, cfg.TLS) {
				return nil, nil, fmt.Errorf("[%s]: conflicting TLS configuration with [%s] on port %d", name, key, cfg.Port)
			}
			primary.AcceptFrom = cfg.AcceptFrom
			primary.AdditionalPeers = append(primary.AdditionalPeers, PeerConfig{
				Sender: cfg.Sender, ConnectionHost: cfg.ConnectionHost, Index: cfg.Index,
				Source: cfg.Source, Sourcetype: cfg.Sourcetype, Host: cfg.Host,
				Props: cfg.Props, Transforms: cfg.Transforms,
			})
			claims[key] = append(claims[key], name)
			continue
		}
		keys[cfg.Port] = name
		claims[name] = []string{name}
		out[name] = cfg
	}
	return out, claims, nil
}

func localBindAddress(bindIP string) (string, error) {
	if bindIP == "" {
		return "0.0.0.0", nil
	}
	addr, err := netip.ParseAddr(bindIP)
	if err != nil {
		return "", fmt.Errorf("invalid SPLUNK_BINDIP: %w", err)
	}
	if addr.Is6() && addr.WithZone("").IsUnspecified() {
		return "", errors.New("raw TCP needs a specific IPv6 address in SPLUNK_BINDIP")
	}
	return addr.String(), nil
}

func mapRawInput(in splunkconf.Input, global conf.Params, ipv6, bindIP, bind string) (*Config, error) {
	sender, targetPort, err := net.SplitHostPort(stanza.ListenAddress(in.Name.Target))
	if err != nil {
		return nil, fmt.Errorf("invalid TCP target: %w", err)
	}
	port, err := strconv.ParseUint(strings.TrimSpace(targetPort), 10, 16)
	if err != nil || port == 0 {
		return nil, errors.New("invalid TCP port")
	}
	params := in.Configuration.Stanza.Params
	if err := validateInputOptions(params, ipv6, bindIP); err != nil {
		return nil, err
	}

	acl := "*"
	if p := global.Get("acceptFrom"); p != nil {
		acl = p.Value
	}
	if p := params.Get("acceptFrom"); p != nil {
		acl = p.Value
	}
	if acl == "" {
		acl = "!*"
	}
	if _, err := netinput.ParsePeerPolicy(acl); err != nil {
		return nil, err
	}

	mode := "dns"
	if p := params.Get("connection_host"); p != nil {
		mode = strings.ToLower(p.Value)
	}
	switch mode {
	case "dns", "ip", "none":
	default:
		return nil, fmt.Errorf("unsupported connection_host setting %q", mode)
	}
	attrs := splunkconf.StanzaAttrs(in.Configuration.Stanza, "acceptFrom", "connection_host", "listenOnIPv6", "requireHeader", "persistentQueueSize")
	return &Config{
		ListenAddress: bind, Port: int(port), Sender: sender, AcceptFrom: acl,
		ConnectionHost: mode, Index: attrs.Index, Source: attrs.Source,
		Sourcetype: attrs.Sourcetype, Host: attrs.Host, Extra: attrs.Extra,
		Props: in.Props, Transforms: in.Transforms,
	}, nil
}

func validateInputOptions(params conf.Params, ipv6, bindIP string) error {
	if bindIP == "" {
		if p := params.Get("listenOnIPv6"); p != nil {
			ipv6 = p.Value
		}
		switch strings.ToLower(ipv6) {
		case "", "no", "false", "0", "off":
		default:
			return errors.New("listenOnIPv6 needs an explicit SPLUNK_BINDIP for raw TCP")
		}
	}
	if p := params.Get("requireHeader"); p != nil {
		switch strings.ToLower(p.Value) {
		case "0", "no", "false", "off":
		default:
			return errors.New("requireHeader is unsupported for raw TCP")
		}
	}
	if p := params.Get("persistentQueueSize"); p != nil && p.Value != "" && p.Value != "0" {
		return errors.New("persistentQueueSize is unsupported for raw TCP")
	}
	return nil
}
