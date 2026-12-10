// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package tcpreceiver

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/client"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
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
