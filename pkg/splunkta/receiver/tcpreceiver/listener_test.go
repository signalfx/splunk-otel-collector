// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package tcpreceiver

import (
	"context"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/client"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/netinput"
)

func TestListenerSelectsSenderStanza(t *testing.T) {
	sink := new(consumertest.LogsSink)
	address := startListener(t, "*", []PeerConfig{
		{Sender: "192.0.2.1", ConnectionHost: "none", Attrs: conf.ResourceAttrs{Source: "unused"}},
		{ConnectionHost: "none", Attrs: conf.ResourceAttrs{Source: "fallback"}},
		{Sender: "127.0.0.1", ConnectionHost: "ip", Attrs: conf.ResourceAttrs{Source: "specific", Host: "override"}},
	}, sink)

	conn := dialTCP(t, address)
	_, err := conn.Write([]byte("sentinel\n"))
	require.NoError(t, err)
	require.NoError(t, conn.Close())

	require.Eventually(t, func() bool {
		return len(sink.AllLogs()) > 0
	}, 5*time.Second, 20*time.Millisecond)
	logs := sink.AllLogs()[0].ResourceLogs().At(0).ScopeLogs().At(0).LogRecords()
	require.Equal(t, 1, logs.Len())
	record := logs.At(0)
	require.Equal(t, "sentinel", record.Body().Str())
	source, ok := record.Attributes().Get("com.splunk.source")
	require.True(t, ok)
	require.Equal(t, "specific", source.Str())
	host, ok := record.Attributes().Get("host.name")
	require.True(t, ok)
	require.Equal(t, "127.0.0.1", host.Str())
}

func TestListenerRejectsBeforeReading(t *testing.T) {
	for _, test := range []struct {
		name   string
		policy string
		peer   string
	}{
		{name: "legacy sender selector", policy: "*", peer: "192.0.2.1"},
		{name: "ACL deny wins over matching selector", policy: "!127.0.0.1, *", peer: "127.0.0.1"},
		{name: "empty ACL denies all", peer: "127.0.0.1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			sink := new(consumertest.LogsSink)
			address := startListener(t, test.policy, []PeerConfig{{Sender: test.peer, ConnectionHost: "none"}}, sink)
			conn := dialTCP(t, address)
			t.Cleanup(func() { require.NoError(t, conn.Close()) })
			require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
			// Send no data. Closing immediately proves the socket was rejected
			// before the TCP operator needed to read or assemble a record.
			_, err := conn.Read(make([]byte, 1))
			require.Error(t, err)
			if netErr, ok := err.(net.Error); ok {
				require.False(t, netErr.Timeout(), "connection was left open")
			}
			require.Empty(t, sink.AllLogs())
		})
	}
}

func TestListenerKeepsSenderPropsSeparate(t *testing.T) {
	for _, tc := range []struct {
		name         string
		specificIP   string
		alias        string
		excluded     string
		reverseOrder bool
	}{
		{name: "specific route", specificIP: "127.0.0.1", alias: "specific_source", excluded: "fallback_source"},
		{name: "fall back with sender route last", specificIP: "192.0.2.1", alias: "fallback_source", excluded: "specific_source", reverseOrder: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peers := []PeerConfig{
				{
					Sender: tc.specificIP, ConnectionHost: "none", Attrs: conf.ResourceAttrs{Source: "specific"},
					Props: []conf.Prop{{Name: "default", FieldAliases: []conf.FieldAlias{{Name: "route", From: "source", To: "specific_source"}}}},
				},
				{
					ConnectionHost: "none", Attrs: conf.ResourceAttrs{Source: "fallback"},
					Props: []conf.Prop{{Name: "default", FieldAliases: []conf.FieldAlias{{Name: "route", From: "source", To: "fallback_source"}}}},
				},
			}
			if tc.reverseOrder {
				slices.Reverse(peers)
			}
			sink := new(consumertest.LogsSink)
			address := startListener(t, "*", peers, sink)
			conn := dialTCP(t, address)
			_, err := conn.Write([]byte("sentinel\n"))
			require.NoError(t, err)
			require.NoError(t, conn.Close())
			require.Eventually(t, func() bool {
				return len(sink.AllLogs()) > 0
			}, 5*time.Second, 20*time.Millisecond)
			attrs := sink.AllLogs()[0].ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0).Attributes()
			alias, ok := attrs.Get(tc.alias)
			require.True(t, ok)
			source, ok := attrs.Get("com.splunk.source")
			require.True(t, ok)
			require.Equal(t, source.Str(), alias.Str())
			_, ok = attrs.Get(tc.excluded)
			require.False(t, ok)
		})
	}
}

func TestAuthenticateResolvesDNSOnlyAfterAccepting(t *testing.T) {
	calls := 0
	lookup := func(_ context.Context, address string) ([]string, error) {
		calls++
		require.Equal(t, "127.0.0.1", address)
		return []string{"sender.example.org."}, nil
	}
	policy, err := netinput.ParsePeerPolicy("127.0.0.1")
	require.NoError(t, err)
	auth := &peerAuthenticator{
		defaultRoute: 0,
		policy:       policy,
		routes:       []PeerConfig{{ConnectionHost: "dns"}},
		reverseDNS:   netinput.NewReverseDNS(lookup),
	}
	rejected := client.NewContext(t.Context(), client.Info{
		Addr: &net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 1234},
	})
	_, err = auth.Authenticate(rejected, nil)
	require.ErrorContains(t, err, "acceptFrom")
	accepted := client.NewContext(t.Context(), client.Info{
		Addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 1234},
	})
	routeCtx, err := auth.Authenticate(accepted, nil)
	require.NoError(t, err)
	require.Zero(t, calls, "DNS must not run on the accept loop")
	require.Equal(t, "sender.example.org", routeCtx.Value(selectedPeerKey{}).(selectedPeer).host())
	require.Equal(t, 1, calls)
	routeCtx, err = auth.Authenticate(accepted, nil)
	require.NoError(t, err)
	require.Equal(t, "sender.example.org", routeCtx.Value(selectedPeerKey{}).(selectedPeer).host())
	require.Equal(t, 1, calls, "reconnecting peers should reuse the lookup")
}

func TestIPv4ListenerRejectsIPv6Peer(t *testing.T) {
	ctx := client.NewContext(t.Context(), client.Info{
		Addr: &net.TCPAddr{IP: net.IPv6loopback, Port: 1234},
	})
	auth := &peerAuthenticator{ipv4Only: true}
	_, err := auth.Authenticate(ctx, nil)
	require.ErrorContains(t, err, "IPv6 sender rejected")
}

func startListener(t *testing.T, policy string, peers []PeerConfig, sink *consumertest.LogsSink) string {
	t.Helper()
	var listen net.ListenConfig
	reserved, err := listen.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := reserved.Addr().String()
	require.NoError(t, reserved.Close())

	settings := receivertest.NewNopSettings(NewFactory().Type())
	rcvr, err := CreateListener(t.Context(), settings, address, policy, nil, peers, sink)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, rcvr.Shutdown(context.Background()))
	})
	require.NoError(t, rcvr.Start(t.Context(), componenttest.NewNopHost()))
	return address
}

func dialTCP(t *testing.T, address string) net.Conn {
	t.Helper()
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(t.Context(), "tcp", address)
	require.NoError(t, err)
	return conn
}
