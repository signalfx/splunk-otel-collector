// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktaudp

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/stanza"
)

func TestUDPMapsBindIPSeparatelyFromSender(t *testing.T) {
	tree := udpInputs(t, "[udp://127.0.0.2:1514]\nacceptFrom=!192.0.2/24,*\nconnection_host=none")
	factory := NewFactory().(mappingFactory)
	_, serverStanzas, bind := factory.InputMapperSettings(tree)
	require.Equal(t, []string{"general"}, serverStanzas)
	require.True(t, bind)

	configs, claims, err := factory.MapInputsWithSettings(tree, "", nil, conf.Map{
		"general": {"listenOnIPv6": "only"},
	}, "127.0.0.1")
	require.NoError(t, err)
	const rawName = "udp://127.0.0.2:1514"
	require.Equal(t, map[string][]string{rawName: {rawName}}, claims)
	cfg := configs[rawName].(*Config)
	require.Equal(t, "127.0.0.1", cfg.ListenAddress)
	require.Equal(t, "127.0.0.2", cfg.RemoteAddress)
	require.Equal(t, "none", cfg.ConnectionHost)
	require.Equal(t, "udp:1514", cfg.Source)
	require.Equal(t, "udp:1514", cfg.Sourcetype)
	require.Equal(t, "!192.0.2/24,*", *cfg.AcceptFrom)
}

func TestUDPAcceptFromPreservesExplicitEmpty(t *testing.T) {
	tree := udpInputs(t, "[udp:1514]\nacceptFrom=")
	configs, err := NewFactory().MapInputs(tree)
	require.NoError(t, err)
	cfg := configs["udp:1514"].(*Config)
	require.NotNil(t, cfg.AcceptFrom)
	require.Empty(t, *cfg.AcceptFrom)
	require.Equal(t, "ip", cfg.ConnectionHost)
	require.Empty(t, cfg.RemoteAddress)
}

func TestUDPMapsIPv6SenderWithIPv6Bind(t *testing.T) {
	const name = "udp://[2001:db8::2]:1514"
	factory := NewFactory().(mappingFactory)
	configs, _, err := factory.MapInputsWithSettings(udpInputs(t, "["+name+"]"), "", nil, nil, "2001:db8::1")
	require.NoError(t, err)
	cfg := configs[name].(*Config)
	require.Equal(t, "2001:db8::1", cfg.ListenAddress)
	require.Equal(t, "2001:db8::2", cfg.RemoteAddress)
}

func TestUDPRejectsUnsupportedSenderPolicy(t *testing.T) {
	for _, test := range []struct{ name, input, bindIP, message string }{
		{"hostname", "[udp://host.example:1514]", "", "must be an IP address"},
		{"host in ACL", "[udp:1514]\nacceptFrom=*, !host.example", "", "acceptFrom rule"},
		{"IPv6 mode without bind", "[udp:1514]\nlistenOnIPv6=only", "", "requires an explicit SPLUNK_BINDIP"},
		{"duplicate port", "[udp:1514]\n[udp://192.0.2.1:1514]", "", "multiple UDP stanzas on port"},
		{"IPv6 sender with default bind", "[udp://[::1]:1514]", "", "must use the same address family"},
		{"IPv4 sender with IPv6 bind", "[udp://127.0.0.1:1514]", "::1", "must use the same address family"},
		{"unspecified IPv4 sender", "[udp://0.0.0.0:1514]", "", "must be a specific IP address"},
		{"unspecified IPv6 sender", "[udp://[::]:1514]", "::1", "must be a specific IP address"},
	} {
		t.Run(test.name, func(t *testing.T) {
			factory := NewFactory().(mappingFactory)
			_, _, err := factory.MapInputsWithSettings(udpInputs(t, test.input), "", nil, nil, test.bindIP)
			require.ErrorContains(t, err, test.message)
		})
	}
}

func udpInputs(t *testing.T, payload string) splunkconf.Conf {
	t.Helper()
	inputs, err := conf.ReadInput([]byte(payload), "")
	require.NoError(t, err)
	tree := splunkconf.Conf{}
	for _, input := range inputs {
		name, err := stanza.ParseName(input.Configuration.Stanza.Name)
		require.NoError(t, err)
		tree.Inputs = append(tree.Inputs, splunkconf.Input{Input: input, Name: name})
	}
	return tree
}
