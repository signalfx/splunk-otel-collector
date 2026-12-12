// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktatcp

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

func TestTLSListener(t *testing.T) {
	serverPEM, caPEM, pool, clientCert := makeTLSCertificates(t)
	for _, tc := range []struct {
		name         string
		acl          string
		clientCert   bool
		clientMinTLS uint16
		allow        bool
	}{
		{name: "trusted client", acl: "*", clientCert: true, clientMinTLS: tls.VersionTLS12, allow: true},
		{name: "missing client certificate", acl: "*", clientMinTLS: tls.VersionTLS12},
		{name: "TLS 1.3 only", acl: "*", clientCert: true, clientMinTLS: tls.VersionTLS13},
		{name: "ACL rejects before ClientHello", acl: "!*", clientMinTLS: tls.VersionTLS12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var listener net.ListenConfig
			reserved, err := listener.Listen(t.Context(), "tcp", "127.0.0.1:0")
			require.NoError(t, err)
			endpoint := reserved.Addr().String()
			_, port, err := net.SplitHostPort(endpoint)
			require.NoError(t, err)
			portNumber, err := strconv.Atoi(port)
			require.NoError(t, err)
			require.NoError(t, reserved.Close())

			name := "tcp-ssl:" + strconv.Itoa(portNumber)
			in := tcpInput(t, name, "tls-source")
			in.Configuration.Stanza.Params = append(in.Configuration.Stanza.Params,
				conf.Param{Name: "acceptFrom", Value: tc.acl},
			)
			globals := map[string]conf.Params{
				"SSL": {
					{Name: "serverCert", Value: serverPEM},
					{Name: "requireClientCert", Value: "t"},
					{Name: "sslRootCAPath", Value: caPEM},
					{Name: "sslVersions", Value: "tls1.2"},
					{Name: handshakeTimeoutKey, Value: "15"},
				},
			}
			factory := NewFactory()
			mapper := factory.(splunkconf.InputMapperWithSettings)
			tree := splunkconf.Conf{Inputs: []splunkconf.Input{in}}
			mapped, _, err := mapper.MapInputsWithSettings(tree, "", globals, nil, "127.0.0.1")
			require.NoError(t, err)
			cfg := mapped[name].(*Config)
			require.Equal(t, "15", cfg.Extra[handshakeTimeoutKey])

			sink := new(consumertest.LogsSink)
			settings := receivertest.NewNopSettings(factory.Type())
			core, warnings := observer.New(zap.WarnLevel)
			settings.Logger = zap.New(core)
			rcvr, err := factory.CreateLogs(t.Context(), settings, cfg, sink)
			require.NoError(t, err)
			require.Len(t, warnings.FilterMessageSnippet(handshakeTimeoutKey).All(), 1)
			t.Cleanup(func() { require.NoError(t, rcvr.Shutdown(context.Background())) })
			require.NoError(t, rcvr.Start(t.Context(), componenttest.NewNopHost()))

			dialer := net.Dialer{Timeout: 2 * time.Second}
			if tc.acl == "!*" {
				conn, dialErr := dialer.DialContext(t.Context(), "tcp", endpoint)
				require.NoError(t, dialErr)
				defer func() { _ = conn.Close() }()
				require.NoError(t, conn.SetReadDeadline(time.Now().Add(2*time.Second)))
				// A rejected peer is disconnected even if it sends no ClientHello.
				_, readErr := conn.Read(make([]byte, 1))
				require.Error(t, readErr)
				require.NotErrorIs(t, readErr, os.ErrDeadlineExceeded)
				require.Empty(t, sink.AllLogs())
				return
			}

			client := &tls.Config{RootCAs: pool, MinVersion: tc.clientMinTLS}
			if tc.clientCert {
				client.Certificates = []tls.Certificate{clientCert}
			}
			tlsDialer := tls.Dialer{NetDialer: &dialer, Config: client}
			conn, err := tlsDialer.DialContext(t.Context(), "tcp", endpoint)
			if !tc.allow {
				require.Error(t, err)
				require.Empty(t, sink.AllLogs())
				return
			}
			require.NoError(t, err)
			require.Equal(t, uint16(tls.VersionTLS12), conn.(*tls.Conn).ConnectionState().Version)
			_, err = conn.Write([]byte("tls sentinel\n"))
			require.NoError(t, err)
			require.NoError(t, conn.Close())
			require.Eventually(t, func() bool { return len(sink.AllLogs()) > 0 }, 5*time.Second, 20*time.Millisecond)
			record := sink.AllLogs()[0].ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0)
			require.Equal(t, "tls sentinel", record.Body().Str())
			source, ok := record.Attributes().Get("com.splunk.source")
			require.True(t, ok)
			require.Equal(t, "tls-source", source.Str())
		})
	}
}

func makeTLSCertificates(t *testing.T) (string, string, *x509.CertPool, tls.Certificate) {
	t.Helper()
	now := time.Now()
	ca := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	root, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(root)

	sign := func(serial int64, usage x509.ExtKeyUsage, ip net.IP) ([]byte, *ecdsa.PrivateKey) {
		t.Helper()
		key, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, keyErr)
		cert := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			NotBefore:    ca.NotBefore,
			NotAfter:     ca.NotAfter,
			KeyUsage:     x509.KeyUsageDigitalSignature,
			ExtKeyUsage:  []x509.ExtKeyUsage{usage},
		}
		if ip != nil {
			cert.IPAddresses = []net.IP{ip}
		}
		certDER, certErr := x509.CreateCertificate(rand.Reader, cert, root, &key.PublicKey, caKey)
		require.NoError(t, certErr)
		return certDER, key
	}

	dir := t.TempDir()
	serverDER, serverKey := sign(2, x509.ExtKeyUsageServerAuth, net.IPv4(127, 0, 0, 1))
	keyDER, err := x509.MarshalECPrivateKey(serverKey)
	require.NoError(t, err)
	serverPEM := filepath.Join(dir, "listener.pem")
	require.NoError(t, os.WriteFile(serverPEM, append(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: serverDER}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})...,
	), 0o600))
	caPEM := filepath.Join(dir, "ca.pem")
	require.NoError(t, os.WriteFile(caPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600))

	clientDER, clientKey := sign(3, x509.ExtKeyUsageClientAuth, nil)
	return serverPEM, caPEM, pool, tls.Certificate{Certificate: [][]byte{clientDER}, PrivateKey: clientKey}
}
