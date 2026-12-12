// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package udpreceiver

import (
	"context"
	"fmt"
	"net"
	"net/netip"

	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/entry"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator"
	"github.com/open-telemetry/opentelemetry-collector-contrib/pkg/stanza/operator/helper"
	"go.opentelemetry.io/collector/component"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/netinput"
)

type senderConfig struct {
	helper.TransformerConfig
	acceptFrom     *string
	remoteAddress  string
	connectionHost string
	ipv4Only       bool
}

func (c senderConfig) Build(set component.TelemetrySettings) (operator.Operator, error) {
	policyValue := "*"
	if c.acceptFrom != nil {
		policyValue = *c.acceptFrom
	}
	policy, err := netinput.ParsePeerPolicy(policyValue)
	if err != nil {
		return nil, err
	}

	var remote netip.Addr
	if c.remoteAddress != "" {
		remote, err = netip.ParseAddr(c.remoteAddress)
		if err != nil || remote.Zone() != "" {
			return nil, fmt.Errorf("invalid UDP sender address %q", c.remoteAddress)
		}
		remote = remote.Unmap()
	}
	transformer, err := c.TransformerConfig.Build(set)
	if err != nil {
		return nil, err
	}
	filter := &senderFilter{
		TransformerOperator: transformer,
		policy:              policy,
		remote:              remote,
		connectionHost:      c.connectionHost,
		ipv4Only:            c.ipv4Only,
	}
	if c.connectionHost == "dns" {
		filter.dns = netinput.NewReverseDNS(net.DefaultResolver.LookupAddr)
	}
	return filter, nil
}

type senderFilter struct {
	helper.TransformerOperator
	remote         netip.Addr
	dns            *netinput.ReverseDNS
	connectionHost string
	policy         netinput.PeerPolicy
	ipv4Only       bool
}

func (f *senderFilter) Process(ctx context.Context, ent *entry.Entry) error {
	if !f.apply(ctx, ent) {
		return nil
	}
	return f.Write(ctx, ent)
}

func (f *senderFilter) ProcessBatch(ctx context.Context, entries []*entry.Entry) error {
	selected := make([]*entry.Entry, 0, len(entries))
	for _, ent := range entries {
		if f.apply(ctx, ent) {
			selected = append(selected, ent)
		}
	}
	if len(selected) == 0 {
		return nil
	}
	return f.WriteBatch(ctx, selected)
}

func (f *senderFilter) apply(ctx context.Context, ent *entry.Entry) bool {
	// Stanza sets these from the socket before parsing the body. Accept both
	// spellings so the upstream semantic convention gate can't disable filtering.
	ip, ok := ent.Attributes["network.peer.address"].(string)
	if !ok {
		ip, _ = ent.Attributes["net.peer.ip"].(string)
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.WithZone("").Unmap()
	if (f.ipv4Only && !addr.Is4()) || (f.remote.IsValid() && f.remote != addr) || !f.policy.Allows(addr) {
		return false
	}

	switch f.connectionHost {
	case "ip":
		ent.AddAttribute("host", addr.String())
	case "dns":
		ent.AddAttribute("host", f.dns.Lookup(ctx, addr))
	}
	// Network fields are internal to the sender policy; keep exported metadata
	// compatible with the existing UDP receiver output.
	for _, key := range []string{
		"network.transport", "network.peer.address", "network.local.address",
		"client.address", "client.port", "server.address", "server.port",
		"net.transport", "net.peer.ip", "net.peer.name", "net.peer.port",
		"net.host.ip", "net.host.name", "net.host.port",
	} {
		delete(ent.Attributes, key)
	}
	return true
}
