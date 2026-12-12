// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package udpreceiver

import (
	"context"
	"net/netip"
	"testing"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/entry"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/helper"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/input/udp"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/testutil"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/netinput"
)

func TestUDPSenderUsesSocketAddress(t *testing.T) {
	policy, err := netinput.ParsePeerPolicy("!192.0.2.2,*")
	require.NoError(t, err)
	filter := senderFilter{
		policy: policy, remote: netip.MustParseAddr("192.0.2.1"), connectionHost: "ip",
	}
	for _, key := range []string{"net.peer.ip", "network.peer.address"} {
		t.Run(key, func(t *testing.T) {
			allowed := &entry.Entry{Attributes: map[string]any{key: "::ffff:192.0.2.1", "source": "test"}}
			require.True(t, filter.apply(t.Context(), allowed))
			require.Equal(t, map[string]any{"host": "192.0.2.1", "source": "test"}, allowed.Attributes)

			wrongSender := &entry.Entry{Attributes: map[string]any{key: "192.0.2.3", "host": "192.0.2.1"}}
			require.False(t, filter.apply(t.Context(), wrongSender))
			require.False(t, filter.apply(t.Context(), &entry.Entry{Attributes: map[string]any{"host": "192.0.2.1"}}))

			aclOnly := senderFilter{policy: policy}
			rejected := &entry.Entry{Attributes: map[string]any{key: "192.0.2.2"}}
			require.False(t, aclOnly.apply(t.Context(), rejected))
		})
	}
}

func TestUDPIPv4BindDropsIPv6Peers(t *testing.T) {
	policy, err := netinput.ParsePeerPolicy("*")
	require.NoError(t, err)
	filter := senderFilter{policy: policy, ipv4Only: true}
	peer := func(ip string) *entry.Entry {
		return &entry.Entry{Attributes: map[string]any{"network.peer.address": ip}}
	}
	require.False(t, filter.apply(t.Context(), peer("::1")))
	require.True(t, filter.apply(t.Context(), peer("::ffff:192.0.2.1")))
}

func TestUDPDisablesStanzaNameResolution(t *testing.T) {
	cfg := Config{
		ConnectionHost: "dns",
		Input:          conf.Input{Configuration: conf.Configuration{Stanza: conf.Stanza{Name: "udp://1514"}}},
	}
	input := (monitor{}).InputConfig(cfg).Builder.(*udp.Config)
	require.True(t, input.AddAttributes)
	require.NotNil(t, input.ResolveNames.Get())
	require.False(t, *input.ResolveNames.Get())
}

func TestUDPResolvesOnlyAllowedSenders(t *testing.T) {
	for _, tc := range []struct {
		err      error
		name     string
		wantHost string
		names    []string
	}{
		{name: "resolved", wantHost: "sender.example", names: []string{"sender.example."}},
		{name: "timeout", wantHost: "192.0.2.1", err: context.DeadlineExceeded},
		{name: "no name", wantHost: "192.0.2.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acceptFrom := "!192.0.2.2,*"
			cfg := senderConfig{
				TransformerConfig: helper.NewTransformerConfig("udp-sender", "udp-sender"),
				acceptFrom:        &acceptFrom,
				connectionHost:    "dns",
			}
			op, err := cfg.Build(componenttest.NewNopTelemetrySettings())
			require.NoError(t, err)
			filter := op.(*senderFilter)
			calls := 0
			filter.dns = netinput.NewReverseDNS(func(_ context.Context, ip string) ([]string, error) {
				calls++
				require.Equal(t, "192.0.2.1", ip)
				return tc.names, tc.err
			})

			require.False(t, filter.apply(t.Context(), &entry.Entry{Attributes: map[string]any{"net.peer.ip": "192.0.2.2"}}))
			filter.remote = netip.MustParseAddr("192.0.2.1")
			require.False(t, filter.apply(t.Context(), &entry.Entry{Attributes: map[string]any{"network.peer.address": "192.0.2.3"}}))
			require.Zero(t, calls)

			allowed := &entry.Entry{Attributes: map[string]any{
				"net.peer.ip": "192.0.2.1", "network.peer.address": "::ffff:192.0.2.1",
				"net.peer.name": "unused.example", "client.address": "unused.example",
				"net.host.ip": "192.0.2.10", "network.local.address": "192.0.2.10",
				"net.peer.port": "12345", "client.port": "12345",
				"net.host.port": "1514", "server.port": "1514",
				"net.host.name": "collector.example", "server.address": "collector.example",
				"net.transport": "UDP", "network.transport": "udp", "source": "test",
			}}
			again := allowed.Copy()
			want := map[string]any{"host": tc.wantHost, "source": "test"}
			require.True(t, filter.apply(t.Context(), allowed))
			require.Equal(t, want, allowed.Attributes)
			require.True(t, filter.apply(t.Context(), again))
			require.Equal(t, want, again.Attributes)
			require.Equal(t, 1, calls)
		})
	}
}

func TestUDPSenderBatch(t *testing.T) {
	acceptFrom := "192.0.2.1"
	cfg := senderConfig{
		TransformerConfig: helper.NewTransformerConfig("udp-sender", "udp-sender"),
		acceptFrom:        &acceptFrom,
		connectionHost:    "ip",
	}
	output := &testutil.Operator{}
	output.On("ID").Return("output")
	output.On("CanProcess").Return(true)
	cfg.OutputIDs = []string{"output"}
	op, err := cfg.Build(componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	require.NoError(t, op.SetOutputs([]operator.Operator{output}))
	allowed := &entry.Entry{Attributes: map[string]any{"network.peer.address": "192.0.2.1"}, Body: "allowed"}
	denied := &entry.Entry{Attributes: map[string]any{"net.peer.ip": "192.0.2.2"}, Body: "denied"}
	output.On("ProcessBatch", t.Context(), []*entry.Entry{allowed}).Return(nil).Once()
	output.On("Process", t.Context(), allowed).Return(nil).Once()
	require.NoError(t, op.ProcessBatch(t.Context(), []*entry.Entry{denied, allowed}))
	require.Equal(t, map[string]any{"host": "192.0.2.1"}, allowed.Attributes)
	require.NoError(t, op.ProcessBatch(t.Context(), []*entry.Entry{denied}))
	require.NoError(t, op.Process(t.Context(), denied))
	allowed.AddAttribute("net.peer.ip", "192.0.2.1")
	require.NoError(t, op.Process(t.Context(), allowed))
	output.AssertExpectations(t)
}
