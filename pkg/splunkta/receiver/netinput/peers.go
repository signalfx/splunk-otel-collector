// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

// Package netinput provides shared sender selection for Splunk network inputs.
package netinput

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
	"unicode"
)

// PeerPolicy applies acceptFrom rules in order. An unmatched peer is denied.
type PeerPolicy struct {
	rules []peerRule
}

type peerRule struct {
	prefix netip.Prefix
	any    bool
	deny   bool
}

// ParsePeerPolicy parses an explicit acceptFrom value. The supported rules are
// IP addresses, CIDR prefixes, and "*" with an optional "!" deny prefix.
func ParsePeerPolicy(value string) (PeerPolicy, error) {
	var policy PeerPolicy
	for _, field := range strings.FieldsFunc(value, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r)
	}) {
		target, deny := strings.CutPrefix(field, "!")
		rule := peerRule{any: target == "*", deny: deny}
		if !rule.any {
			var err error
			rule.prefix, err = peerPrefix(target)
			if err != nil {
				return PeerPolicy{}, fmt.Errorf("acceptFrom rule %q must be an IP address, CIDR prefix, or *", field)
			}
		}
		policy.rules = append(policy.rules, rule)
	}
	return policy, nil
}

func peerPrefix(target string) (netip.Prefix, error) {
	if addr, err := netip.ParseAddr(target); err == nil && addr.Zone() == "" {
		addr = addr.Unmap()
		return netip.PrefixFrom(addr, addr.BitLen()), nil
	}

	// UF also accepts abbreviated IPv4 CIDR notation, such as 192.0.2/24.
	address, bits, hasBits := strings.Cut(target, "/")
	if hasBits && strings.Contains(address, ".") && !strings.Contains(address, ":") {
		for dots := strings.Count(address, "."); dots < 3; dots++ {
			address += ".0"
		}
		target = address + "/" + bits
	}
	prefix, err := netip.ParsePrefix(target)
	if err != nil {
		return netip.Prefix{}, err
	}
	if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
		return netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96).Masked(), nil
	}
	return prefix.Masked(), nil
}

// Allows reports whether the first matching rule allows a socket peer.
func (p PeerPolicy) Allows(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.WithZone("").Unmap()
	for _, rule := range p.rules {
		if rule.any || rule.prefix.Contains(addr) {
			return !rule.deny
		}
	}
	return false
}

// ResolvePeer resolves a legacy host selector for inputs that use forward DNS.
func ResolvePeer(ctx context.Context, host string) ([]netip.Addr, error) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{addr.WithZone("").Unmap()}, nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupNetIP(lookupCtx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("no addresses found for sender %q", host)
	}
	for i := range addrs {
		addrs[i] = addrs[i].Unmap()
	}
	return addrs, nil
}
