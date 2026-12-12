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
			return []string{"splunktcp", "SSL"}, []string{"general", "sslConfig", "tls1.3"}, true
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
	bind, bindErr := localBindAddress(bindIP)
	if bindErr != nil {
		return nil, nil, bindErr
	}

	// UF visits raw TCP stanzas in name order. The first matching sender
	// supplies metadata. An explicit ACL applies to the entire listener.
	keys := make(map[int]string)
	aclStanzas := make(map[int]string)
	for _, name := range slices.Sorted(maps.Keys(inputByName)) {
		input := inputByName[name]
		cfg, err := mapRawInput(input, server["general"]["listenOnIPv6"], bindIP, bind)
		if err != nil {
			return nil, nil, fmt.Errorf("[%s]: %w", name, err)
		}
		if input.Name.Kind == tlsKind {
			local, global := input.Configuration.Stanza.Params, globals["SSL"]
			cfg.TLS, err = mapTLS(root, local, global, server)
			if err != nil {
				return nil, nil, fmt.Errorf("[%s]: %w", name, err)
			}
			for _, key := range tlsSettings {
				delete(cfg.Extra, key)
			}
			if timeout := tlsParam(local, global, handshakeTimeoutKey); timeout != nil {
				cfg.rememberHandshakeTimeout(timeout.Value)
			}
		}
		if key, exists := keys[cfg.Port]; exists {
			primary := out[key].(*Config)
			if !reflect.DeepEqual(primary.TLS, cfg.TLS) {
				return nil, nil, fmt.Errorf("[%s]: conflicting TLS configuration with [%s] on port %d", name, key, cfg.Port)
			}
			if timeout, present := cfg.Extra[handshakeTimeoutKey]; cfg.TLS != nil && present {
				primary.rememberHandshakeTimeout(timeout)
			}
			if cfg.AcceptFrom != "" {
				if explicit, exists := aclStanzas[cfg.Port]; exists {
					// Each explicit value was validated during mapping.
					current, _ := netinput.ParsePeerPolicy(primary.AcceptFrom)
					incoming, _ := netinput.ParsePeerPolicy(cfg.AcceptFrom)
					if !current.Equal(incoming) {
						return nil, nil, fmt.Errorf("[%s]: conflicting acceptFrom with [%s] on port %d", name, explicit, cfg.Port)
					}
				} else {
					primary.AcceptFrom = cfg.AcceptFrom
					aclStanzas[cfg.Port] = name
				}
			}
			primary.AdditionalPeers = append(primary.AdditionalPeers, PeerConfig{
				Sender: cfg.Sender, ConnectionHost: cfg.ConnectionHost, Index: cfg.Index,
				Source: cfg.Source, Sourcetype: cfg.Sourcetype, Host: cfg.Host,
				Props: cfg.Props, Transforms: cfg.Transforms,
			})
			claims[key] = append(claims[key], name)
			continue
		}
		keys[cfg.Port] = name
		if cfg.AcceptFrom != "" {
			aclStanzas[cfg.Port] = name
		}
		claims[name] = []string{name}
		out[name] = cfg
	}
	for _, name := range slices.Sorted(maps.Keys(out)) {
		cfg := out[name].(*Config)
		if cfg.AcceptFrom != "" {
			continue
		}
		if global := globals["splunktcp"].Get("acceptFrom"); global != nil {
			acl, err := explicitACL(global.Value)
			if err != nil {
				return nil, nil, fmt.Errorf("[%s]: invalid [splunktcp] acceptFrom: %w", name, err)
			}
			cfg.AcceptFrom = acl
		} else {
			cfg.AcceptFrom = "*"
		}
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
	addr = addr.Unmap()
	if addr.Is6() && addr.WithZone("").IsUnspecified() {
		return "", errors.New("raw TCP needs a specific IPv6 address in SPLUNK_BINDIP")
	}
	return addr.String(), nil
}

func mapRawInput(in splunkconf.Input, ipv6, bindIP, bind string) (*Config, error) {
	sender, targetPort, targetErr := net.SplitHostPort(stanza.ListenAddress(in.Name.Target))
	if targetErr != nil {
		return nil, fmt.Errorf("invalid TCP target: %w", targetErr)
	}
	port, portErr := strconv.ParseUint(strings.TrimSpace(targetPort), 10, 16)
	if portErr != nil || port == 0 {
		return nil, errors.New("invalid TCP port")
	}
	if sender != "" {
		peer, err := netinput.ParseSenderIP(sender)
		if err != nil {
			return nil, err
		}
		local, _ := netip.ParseAddr(bind)
		if local.Is4() != peer.Is4() {
			return nil, fmt.Errorf("sender %q and local bind %q must use the same address family", sender, bind)
		}
		sender = peer.String()
	}
	params := in.Configuration.Stanza.Params
	if bindIP == "" && netinput.ListenOnIPv6Enabled(params, ipv6) {
		return nil, errors.New("listenOnIPv6 needs an explicit SPLUNK_BINDIP for raw TCP")
	}
	if err := validateInputOptions(params); err != nil {
		return nil, err
	}

	var acl string
	if p := params.Get("acceptFrom"); p != nil {
		value, err := explicitACL(p.Value)
		if err != nil {
			return nil, err
		}
		acl = value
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

func explicitACL(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		value = "!*"
	}
	if _, err := netinput.ParsePeerPolicy(value); err != nil {
		return "", err
	}
	return value, nil
}

func validateInputOptions(params conf.Params) error {
	if params.Bool("requireHeader", false) {
		return errors.New("requireHeader is unsupported for raw TCP")
	}
	if p := params.Get("persistentQueueSize"); p != nil && p.Value != "" && p.Value != "0" {
		return errors.New("persistentQueueSize is unsupported for raw TCP")
	}
	return nil
}
