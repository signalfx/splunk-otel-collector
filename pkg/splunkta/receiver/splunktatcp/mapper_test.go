// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktatcp

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/stanza"
)

func TestMapRawTCPListener(t *testing.T) {
	tree := splunkconf.Conf{Inputs: []splunkconf.Input{
		tcpInput(t, "tcp://192.0.2.27:1514", "peer-source"),
		tcpInput(t, "tcp:1514", "fallback-source"),
		tcpInput(t, "splunktcp:9997", "cooked-source"),
	}}
	mapper := NewFactory().(splunkconf.InputMapperWithSettings)
	globalNames, serverNames, wantsBind := mapper.InputMapperSettings(tree)
	require.Equal(t, []string{"splunktcp"}, globalNames)
	require.Equal(t, []string{"general"}, serverNames)
	require.True(t, wantsBind)
	globals := map[string]conf.Params{
		"splunktcp": {{Name: "acceptFrom", Value: "!192.0.2.1, *"}},
	}
	configs, claims, err := mapper.MapInputsWithSettings(tree, "", globals, nil, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"tcp://192.0.2.27:1514": {"tcp://192.0.2.27:1514", "tcp:1514"}}, claims)
	cfg := configs["tcp://192.0.2.27:1514"].(*Config)
	require.Equal(t, 1514, cfg.Port)
	require.Equal(t, "127.0.0.1", cfg.ListenAddress)
	require.Equal(t, "192.0.2.27", cfg.Sender)
	require.Equal(t, "!192.0.2.1, *", cfg.AcceptFrom)
	require.Equal(t, "peer-source", cfg.Source)
	require.Len(t, cfg.AdditionalPeers, 1)
	require.Empty(t, cfg.AdditionalPeers[0].Sender)
	require.Equal(t, "fallback-source", cfg.AdditionalPeers[0].Source)
}

func TestMapRawTCPRejectsUnsupportedPolicy(t *testing.T) {
	in := tcpInput(t, "tcp://1514", "tcp:1514")
	for _, param := range []conf.Param{
		{Name: "acceptFrom", Value: "*.test.invalid"},
		{Name: "requireHeader", Value: "true"},
		{Name: "listenOnIPv6", Value: "only"},
		{Name: "persistentQueueSize", Value: "1GB"},
	} {
		t.Run(param.Name, func(t *testing.T) {
			in.Configuration.Stanza.Params = append(in.Configuration.Stanza.Params[:1], param)
			_, err := NewFactory().MapInputs(splunkconf.Conf{Inputs: []splunkconf.Input{in}})
			require.ErrorContains(t, err, param.Name)
		})
	}
}

func tcpInput(t *testing.T, name, source string) splunkconf.Input {
	t.Helper()
	parsed, err := stanza.ParseName(name)
	require.NoError(t, err)
	return splunkconf.Input{
		Name: parsed,
		Input: conf.Input{
			Configuration: conf.Configuration{
				Stanza: conf.Stanza{Name: name, Params: conf.Params{{Name: "source", Value: source}}},
			},
		},
	}
}
