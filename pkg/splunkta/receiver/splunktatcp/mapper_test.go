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

func TestMapRawTCPSharedAcceptFrom(t *testing.T) {
	for _, tc := range []struct {
		specific *conf.Param
		fallback *conf.Param
		name     string
		want     string
		wantErr  string
		global   conf.Params
	}{
		{
			name:     "later implicit route does not widen explicit policy",
			specific: &conf.Param{Name: "acceptFrom", Value: "!127.0.0.1, *"},
			want:     "!127.0.0.1, *",
		},
		{
			name:     "later explicit route overrides initial default",
			fallback: &conf.Param{Name: "acceptFrom", Value: "10.0.0.0/8"},
			global:   conf.Params{{Name: "acceptFrom", Value: "*"}},
			want:     "10.0.0.0/8",
		},
		{
			name:     "explicit empty denies all",
			specific: &conf.Param{Name: "acceptFrom"},
			global:   conf.Params{{Name: "acceptFrom", Value: "*"}},
			want:     "!*",
		},
		{
			name:     "equivalent explicit rules",
			specific: &conf.Param{Name: "acceptFrom", Value: "!127.0.0.1, *"},
			fallback: &conf.Param{Name: "acceptFrom", Value: "!127.0.0.1/32 *"},
			want:     "!127.0.0.1, *",
		},
		{
			name:     "conflicting explicit rules",
			specific: &conf.Param{Name: "acceptFrom", Value: "!127.0.0.1, *"},
			fallback: &conf.Param{Name: "acceptFrom", Value: "*"},
			wantErr:  "conflicting acceptFrom with [tcp://127.0.0.1:1514] on port 1514",
		},
		{
			name:    "invalid inherited ACL",
			global:  conf.Params{{Name: "acceptFrom", Value: "sender.example.org"}},
			wantErr: "invalid [splunktcp] acceptFrom",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			specific := tcpInput(t, "tcp://127.0.0.1:1514", "specific")
			fallback := tcpInput(t, "tcp:1514", "fallback")
			if tc.specific != nil {
				specific.Configuration.Stanza.Params = append(specific.Configuration.Stanza.Params, *tc.specific)
			}
			if tc.fallback != nil {
				fallback.Configuration.Stanza.Params = append(fallback.Configuration.Stanza.Params, *tc.fallback)
			}
			tree := splunkconf.Conf{Inputs: []splunkconf.Input{fallback, specific}}
			mapper := NewFactory().(splunkconf.InputMapperWithSettings)
			cfgs, _, err := mapper.MapInputsWithSettings(tree, "", map[string]conf.Params{"splunktcp": tc.global}, nil, "")
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, cfgs["tcp://127.0.0.1:1514"].(*Config).AcceptFrom)
		})
	}
}

func TestMapRawTCPRejectsUnusableSender(t *testing.T) {
	for _, tc := range []struct {
		sender  string
		wantErr string
	}{
		{sender: "sender.example.org", wantErr: "must be an IP address"},
		{sender: "0.0.0.0", wantErr: "must be a specific IP address"},
		{sender: "[2001:db8::1]", wantErr: "must use the same address family"},
	} {
		t.Run(tc.sender, func(t *testing.T) {
			input := tcpInput(t, "tcp://"+tc.sender+":1514", "sender")
			_, err := NewFactory().MapInputs(splunkconf.Conf{Inputs: []splunkconf.Input{input}})
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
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
