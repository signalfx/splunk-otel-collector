// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package tcpreceiver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/collector/client"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"

	"go.opentelemetry.io/collector/config/configtls"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkta/receiver/netinput"
)

// PeerConfig describes one stanza's sender and parsing configuration.
type PeerConfig struct {
	Sender         string
	ConnectionHost string
	Attrs          conf.ResourceAttrs
	Props          []conf.Prop
	Transforms     []conf.Transform
}

type peerAuthenticator struct {
	component.StartFunc
	component.ShutdownFunc
	byIP         map[netip.Addr]int
	routes       []PeerConfig
	policy       netinput.PeerPolicy
	defaultRoute int
	ipv4Only     bool
}

type selectedPeerKey struct{}

type selectedPeer struct {
	host  func() string
	route int
}

var peerAuthenticatorID = component.MustNewID("splunk_ta_tcp_peer")

// CreateListener builds a TCP listener which runs the sender policy before
// decoding input and selects the stanza's metadata and parsing for each peer.
func CreateListener(ctx context.Context, set receiver.Settings, address, acceptFrom string, tls *configtls.ServerConfig, peers []PeerConfig, next consumer.Logs) (receiver.Logs, error) {
	if len(peers) == 0 {
		return nil, errors.New("TCP listener requires at least one sender route")
	}
	if acceptFrom == "" {
		acceptFrom = "*"
	}
	policy, err := netinput.ParsePeerPolicy(acceptFrom)
	if err != nil {
		return nil, err
	}

	local, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("invalid TCP listen address: %w", err)
	}
	localIP, _ := netip.ParseAddr(local)
	auth := &peerAuthenticator{
		defaultRoute: -1,
		byIP:         make(map[netip.Addr]int),
		policy:       policy,
		routes:       peers,
		ipv4Only:     localIP.Unmap().Is4(),
	}
	for i := range auth.routes {
		route := &auth.routes[i]
		cfg := &route.Attrs
		if cfg.Source == "" {
			cfg.Source = "tcp:" + port
		}
		if cfg.Sourcetype == "" {
			cfg.Sourcetype = "tcp-raw"
		}
		switch route.ConnectionHost {
		case "", "none", "dns", "ip":
		default:
			return nil, fmt.Errorf("unsupported connection_host setting %q", route.ConnectionHost)
		}

		if route.Sender == "" {
			if auth.defaultRoute == -1 {
				auth.defaultRoute = i
			}
			continue
		}

		addresses, lookupErr := netinput.ResolvePeer(ctx, route.Sender)
		if lookupErr != nil {
			return nil, fmt.Errorf("resolve TCP sender %q: %w", route.Sender, lookupErr)
		}
		for _, ip := range addresses {
			if _, found := auth.byIP[ip]; !found {
				auth.byIP[ip] = i
			}
		}
	}

	f := NewFactory()
	set.ID = component.NewIDWithName(f.Type(), set.ID.Name())
	r, err := f.CreateLogs(ctx, set, Config{listener: auth, address: address, tls: tls}, next)
	if err != nil {
		return nil, err
	}
	return &listener{Logs: r, auth: auth}, nil
}

func (a *peerAuthenticator) Authenticate(ctx context.Context, _ map[string][]string) (context.Context, error) {
	addr, ok := client.FromContext(ctx).Addr.(*net.TCPAddr)
	if !ok {
		return nil, errors.New("missing TCP sender address")
	}
	ip := addr.AddrPort().Addr().WithZone("").Unmap()
	// The stanza socket can be dual-stack when Go opens an IPv4 wildcard.
	// Preserve the UF listener's selected family at the connection boundary.
	if a.ipv4Only && !ip.Is4() {
		return nil, errors.New("IPv6 sender rejected by the IPv4 TCP input")
	}
	if !a.policy.Allows(ip) {
		return nil, errors.New("TCP sender rejected by acceptFrom")
	}

	index, found := a.byIP[ip]
	if !found {
		index = a.defaultRoute
	}
	if index < 0 {
		return nil, errors.New("TCP sender does not match an input stanza")
	}

	route := a.routes[index]
	host := func() string { return route.Attrs.Host }
	switch route.ConnectionHost {
	case "ip":
		host = ip.String
	case "", "dns":
		// Look up the hostname in the connection's message handler. Do not
		// delay accepting other connections while DNS is slow.
		host = sync.OnceValue(func() string {
			lookupCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			names, err := net.DefaultResolver.LookupAddr(lookupCtx, ip.String())
			if err != nil || len(names) == 0 {
				return ip.String()
			}
			return strings.TrimSuffix(names[0], ".")
		})
	}
	return context.WithValue(ctx, selectedPeerKey{}, selectedPeer{route: index, host: host}), nil
}

type listener struct {
	receiver.Logs
	auth *peerAuthenticator
}

func (l *listener) Start(ctx context.Context, host component.Host) error {
	// Only this receiver sees the authenticator. It is built from its own
	// input configuration and does not register a Collector extension.
	return l.Logs.Start(ctx, listenerHost{Host: host, auth: l.auth})
}

type listenerHost struct {
	component.Host
	auth *peerAuthenticator
}

func (h listenerHost) GetExtensions() map[component.ID]component.Component {
	extensions := map[component.ID]component.Component{}
	if h.Host != nil {
		maps.Copy(extensions, h.Host.GetExtensions())
	}
	extensions[peerAuthenticatorID] = h.auth
	return extensions
}
