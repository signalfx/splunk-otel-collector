// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktaudp

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

// Unmarshalling a provider-shaped fragment into the factory's default config and
// translating it back to a stanza is one chain, and the one the collector drives:
// the mapstructure keys are the contract with the .conf config source, and the
// stanza passes the listen endpoint to the receiver adapter.
func TestConfigToStanza(t *testing.T) {
	for _, tt := range []struct {
		name   string
		yaml   map[string]any
		extra  map[string]string
		stanza string
		params conf.Params
	}{
		{
			name: "every modeled field plus an unmodeled one",
			yaml: map[string]any{
				"listen_address": "10.0.0.5",
				"port":           45515,
				"index":          "net",
				"source":         "udp:45515",
				"sourcetype":     "syslog",
				"host":           "h1",
				"queueSize":      "500KB",
			},
			extra:  map[string]string{"queueSize": "500KB"},
			stanza: "udp://10.0.0.5:45515",
			params: conf.Params{
				{Name: "index", Value: "net"},
				{Name: "source", Value: "udp:45515"},
				{Name: "sourcetype", Value: "syslog"},
				{Name: "host", Value: "h1"},
				{Name: "queueSize", Value: "500KB"},
			},
		},
		{
			name:   "port-only form, so every interface and nothing overrides a props.conf default",
			yaml:   map[string]any{"port": 45515},
			stanza: "udp://0.0.0.0:45515",
			params: conf.Params{},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := NewFactory().CreateDefaultConfig().(*Config)
			require.NoError(t, confmap.NewFromStringMap(tt.yaml).Unmarshal(cfg))
			require.Equal(t, tt.extra, cfg.Extra)

			in := cfg.input()
			require.Equal(t, tt.stanza, in.Configuration.Stanza.Name)
			require.Equal(t, tt.params, in.Configuration.Stanza.Params)
		})
	}
}

func TestValidate(t *testing.T) {
	for _, tt := range []struct {
		name   string
		errMsg string
		cfg    Config
	}{
		{
			name: "valid",
			cfg:  Config{Port: 45515},
		},
		{
			name:   "zero port",
			cfg:    Config{},
			errMsg: "port must be between 1 and 65535, got 0",
		},
		{
			name:   "negative port",
			cfg:    Config{Port: -1},
			errMsg: "port must be between 1 and 65535, got -1",
		},
		{
			name:   "port above range",
			cfg:    Config{Port: 65536},
			errMsg: "port must be between 1 and 65535, got 65536",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if tt.errMsg == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.errMsg)
		})
	}
}

func TestFactory(t *testing.T) {
	f := NewFactory()
	cfg := &Config{Port: 45515, Index: "net"}
	r, err := f.CreateLogs(context.Background(), receivertest.NewNopSettings(f.Type()), cfg, consumertest.NewNop())
	require.NoError(t, err)
	require.NotNil(t, r)
}

func TestFactoryFiltersUDPPeers(t *testing.T) {
	probe, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	endpoint := probe.LocalAddr().(*net.UDPAddr)
	require.NoError(t, probe.Close())

	denied := secondUDPSender(t, endpoint)
	allowed, err := net.DialUDP("udp4", &net.UDPAddr{IP: endpoint.IP}, endpoint)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, allowed.Close()) })

	acceptFrom := "!" + denied.LocalAddr().(*net.UDPAddr).IP.String() + ",*"
	cfg := &Config{
		AcceptFrom:     &acceptFrom,
		ConnectionHost: "ip",
		ListenAddress:  endpoint.IP.String(),
		Port:           endpoint.Port,
	}
	f := NewFactory()
	sink := &consumertest.LogsSink{}
	r, err := f.CreateLogs(t.Context(), receivertest.NewNopSettings(f.Type()), cfg, sink)
	require.NoError(t, err)
	require.NoError(t, r.Start(t.Context(), componenttest.NewNopHost()))
	t.Cleanup(func() { assert.NoError(t, r.Shutdown(context.Background())) })

	// Both datagrams reach the same socket. Send the denied peer's datagram
	// first so processing the permitted record also exercises the ACL.
	_, err = denied.Write([]byte("denied\n"))
	require.NoError(t, err)
	_, err = allowed.Write([]byte("allowed\n"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return sink.LogRecordCount() > 0 }, 5*time.Second, 10*time.Millisecond)
	require.Equal(t, 1, sink.LogRecordCount())
	record := sink.AllLogs()[0].ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0)
	require.Equal(t, "allowed", record.Body().AsString())
	require.Equal(t, map[string]any{"host.name": endpoint.IP.String()}, record.Attributes().AsRaw())
}

func secondUDPSender(t *testing.T, endpoint *net.UDPAddr) *net.UDPConn {
	t.Helper()
	conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 2)}, endpoint)
	if err == nil {
		t.Cleanup(func() { assert.NoError(t, conn.Close()) })
		return conn
	}
	// macOS normally assigns only 127.0.0.1. Use another local IPv4 address
	// when an alias is unavailable and still send only to loopback.
	addrs, err := net.InterfaceAddrs()
	require.NoError(t, err)
	for _, addr := range addrs {
		ip, _, err := net.ParseCIDR(addr.String())
		if err != nil || ip.To4() == nil || ip.Equal(endpoint.IP) {
			continue
		}
		conn, err := net.DialUDP("udp4", &net.UDPAddr{IP: ip}, endpoint)
		if err == nil {
			t.Cleanup(func() { assert.NoError(t, conn.Close()) })
			return conn
		}
	}
	t.Skip("a second local IPv4 source address is unavailable")
	return nil
}
