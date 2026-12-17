// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package netinput

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestReverseDNSLookupUsesDeadlineAndCache(t *testing.T) {
	addr := netip.MustParseAddr("192.0.2.1")
	calls := 0
	names := []string{"sender.example."}
	resolver := NewReverseDNS(func(ctx context.Context, ip string) ([]string, error) {
		calls++
		require.Equal(t, addr.String(), ip)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), dnsLookupTimeout)
		return names, nil
	})
	require.Equal(t, "sender.example", resolver.Lookup(t.Context(), addr))
	require.Equal(t, "sender.example", resolver.Lookup(t.Context(), addr))
	require.Equal(t, 1, calls)

	resolver.cache[addr] = dnsCacheEntry{host: "sender.example", expiresAt: time.Now().Add(-time.Minute)}
	names = nil
	require.Equal(t, addr.String(), resolver.Lookup(t.Context(), addr))
	require.Equal(t, addr.String(), resolver.Lookup(t.Context(), addr))
	require.Equal(t, 2, calls)
}

func TestReverseDNSCacheCapacity(t *testing.T) {
	resolver := NewReverseDNS(func(context.Context, string) ([]string, error) {
		return nil, nil
	})
	addr := netip.MustParseAddr("2001:db8::1")
	for range dnsCacheSize + 1 {
		require.Equal(t, addr.String(), resolver.Lookup(t.Context(), addr))
		addr = addr.Next()
	}
	require.Len(t, resolver.cache, dnsCacheSize)
}
