// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktatcp

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"
)

func TestConfigListenAddress(t *testing.T) {
	for _, tt := range []struct {
		name    string
		yaml    map[string]any
		extra   map[string]string
		address string
	}{
		{
			name: "explicit listener differs from sender",
			yaml: map[string]any{
				"listen_address": "10.0.0.5",
				"sender":         "192.0.2.1",
				"port":           45514,
				"queueSize":      "500KB",
			},
			extra:   map[string]string{"queueSize": "500KB"},
			address: "10.0.0.5:45514",
		},
		{
			name:    "unspecified listen address defaults to all IPv4 interfaces",
			yaml:    map[string]any{"port": 45514},
			address: "0.0.0.0:45514",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := NewFactory().CreateDefaultConfig().(*Config)
			require.NoError(t, confmap.NewFromStringMap(tt.yaml).Unmarshal(cfg))
			require.Equal(t, tt.extra, cfg.Extra)
			require.Equal(t, tt.address, cfg.listenAddress())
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
			cfg:  Config{Port: 45514},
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
	cfg := &Config{Port: 45514, Index: "net"}
	r, err := f.CreateLogs(context.Background(), receivertest.NewNopSettings(f.Type()), cfg, consumertest.NewNop())
	require.NoError(t, err)
	require.NotNil(t, r)
}

func TestFactoryBuildsAdditionalPeersFromConfmap(t *testing.T) {
	var listen net.ListenConfig
	reserved, err := listen.Listen(t.Context(), "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	endpoint := reserved.Addr().String()
	_, port, err := net.SplitHostPort(endpoint)
	require.NoError(t, err)
	require.NoError(t, reserved.Close())
	portNumber, err := strconv.Atoi(port)
	require.NoError(t, err)

	fragment := confmap.NewFromStringMap(map[string]any{
		"listen_address":  "127.0.0.1",
		"port":            portNumber,
		"sender":          "192.0.2.1",
		"source":          "primary",
		"accept_from":     "127.0.0.1",
		"connection_host": "none",
		"additional_peers": []any{map[string]any{
			"sender":          "127.0.0.1",
			"source":          "additional",
			"connection_host": "ip",
		}},
	})
	factory := NewFactory()
	cfg := factory.CreateDefaultConfig().(*Config)
	require.NoError(t, fragment.Unmarshal(cfg))
	require.Equal(t, "192.0.2.1", cfg.Sender)
	require.Equal(t, "127.0.0.1", cfg.AcceptFrom)
	require.Equal(t, "none", cfg.ConnectionHost)
	require.Equal(t, []PeerConfig{{Sender: "127.0.0.1", Source: "additional", ConnectionHost: "ip"}}, cfg.AdditionalPeers)

	sink := new(consumertest.LogsSink)
	rcvr, err := factory.CreateLogs(t.Context(), receivertest.NewNopSettings(factory.Type()), cfg, sink)
	require.NoError(t, err)
	require.NoError(t, rcvr.Start(t.Context(), componenttest.NewNopHost()))
	t.Cleanup(func() { require.NoError(t, rcvr.Shutdown(context.Background())) })
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(t.Context(), "tcp", endpoint)
	require.NoError(t, err)
	_, err = conn.Write([]byte("sentinel\n"))
	require.NoError(t, err)
	require.NoError(t, conn.Close())
	require.Eventually(t, func() bool {
		return len(sink.AllLogs()) > 0
	}, 5*time.Second, 20*time.Millisecond)

	record := sink.AllLogs()[0].ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0)
	require.Equal(t, "sentinel", record.Body().Str())
	source, ok := record.Attributes().Get("com.splunk.source")
	require.True(t, ok)
	require.Equal(t, "additional", source.Str())
	host, ok := record.Attributes().Get("host.name")
	require.True(t, ok)
	require.Equal(t, "127.0.0.1", host.Str())
}
