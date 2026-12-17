// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package netinput

import (
	"context"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	dnsLookupTimeout = 500 * time.Millisecond
	dnsCacheTTL      = 5 * time.Minute
	dnsCacheSize     = 1024
)

// ReverseDNS resolves permitted socket peers with a bounded lookup and cache.
type ReverseDNS struct {
	lookupAddr func(context.Context, string) ([]string, error)
	cache      map[netip.Addr]dnsCacheEntry
	mu         sync.Mutex
}

type dnsCacheEntry struct {
	expiresAt time.Time
	host      string
}

// NewReverseDNS creates a cache using the given reverse lookup function.
func NewReverseDNS(lookupAddr func(context.Context, string) ([]string, error)) *ReverseDNS {
	return &ReverseDNS{lookupAddr: lookupAddr, cache: make(map[netip.Addr]dnsCacheEntry)}
}

// Lookup returns the first hostname for addr, falling back to the IP address.
func (d *ReverseDNS) Lookup(ctx context.Context, addr netip.Addr) string {
	d.mu.Lock()
	cached := d.cache[addr]
	d.mu.Unlock()
	if time.Now().Before(cached.expiresAt) {
		return cached.host
	}

	ip := addr.String()
	lookupCtx, cancel := context.WithTimeout(ctx, dnsLookupTimeout)
	defer cancel()
	host := ip
	if names, err := d.lookupAddr(lookupCtx, ip); err == nil && len(names) != 0 {
		if name := strings.TrimSuffix(names[0], "."); name != "" {
			host = name
		}
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	if _, exists := d.cache[addr]; !exists && len(d.cache) >= dnsCacheSize {
		for key := range d.cache {
			delete(d.cache, key)
			break
		}
	}
	// Cache the IP fallback too, so unresolved senders don't trigger a lookup
	// for every record.
	d.cache[addr] = dnsCacheEntry{host: host, expiresAt: time.Now().Add(dnsCacheTTL)}
	return host
}
