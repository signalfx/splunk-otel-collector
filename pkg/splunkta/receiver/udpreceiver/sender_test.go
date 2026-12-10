// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package udpreceiver

import (
	"net/netip"
	"testing"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/entry"
	"github.com/stretchr/testify/require"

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
			require.True(t, filter.apply(allowed))
			require.Equal(t, map[string]any{"host": "192.0.2.1", "source": "test"}, allowed.Attributes)

			wrongSender := &entry.Entry{Attributes: map[string]any{key: "192.0.2.3", "host": "192.0.2.1"}}
			require.False(t, filter.apply(wrongSender))
			require.False(t, filter.apply(&entry.Entry{Attributes: map[string]any{"host": "192.0.2.1"}}))

			aclOnly := senderFilter{policy: policy}
			rejected := &entry.Entry{Attributes: map[string]any{key: "192.0.2.2"}}
			require.False(t, aclOnly.apply(rejected))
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
	require.False(t, filter.apply(peer("::1")))
	require.True(t, filter.apply(peer("::ffff:192.0.2.1")))
}
