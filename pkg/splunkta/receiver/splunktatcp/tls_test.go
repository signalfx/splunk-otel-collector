// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktatcp

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf"
	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

func TestMapTCPSSLStanza(t *testing.T) {
	in := tcpInput(t, "tcp-ssl:1515", "tls-source")
	in.Configuration.Stanza.Params = append(in.Configuration.Stanza.Params,
		conf.Param{Name: "serverCert", Value: "$SPLUNK_ETC/auth/listener.pem"},
		conf.Param{Name: "sslVersions", Value: "tls,-tls1.3"},
	)
	root := filepath.Join(t.TempDir(), "etc")
	ca := filepath.Join(root, "auth", "ca.pem")
	globals := map[string]conf.Params{
		"SSL": {
			{Name: "serverCert", Value: "$SPLUNK_HOME/etc/auth/global.pem"},
			{Name: "requireClientCert", Value: "yes"},
			{Name: "ecdhCurves", Value: "prime256v1, secp384r1"},
			{Name: "cipherSuite", Value: "ECDHE-ECDSA-AES128-GCM-SHA256:ECDHE-ECDSA-AES128-SHA256"},
		},
	}
	server := conf.Map{"sslConfig": {"sslRootCAPath": ca}}
	tree := splunkconf.Conf{Inputs: []splunkconf.Input{in}}
	mapper := NewFactory().(splunkconf.InputMapperWithSettings)
	globalNames, serverNames, wantsBind := mapper.InputMapperSettings(tree)
	require.Equal(t, []string{"splunktcp", "SSL"}, globalNames)
	require.Equal(t, []string{"general", "sslConfig", "tls1.3"}, serverNames)
	require.True(t, wantsBind)
	mapped, claims, err := mapper.MapInputsWithSettings(tree, root, globals, server, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"tcp-ssl:1515": {"tcp-ssl:1515"}}, claims)
	cfg := mapped["tcp-ssl:1515"].(*Config)
	require.Empty(t, cfg.Extra)
	require.Equal(t, "tls-source", cfg.Source)
	require.Equal(t, "127.0.0.1:1515", cfg.listenAddress())
	require.NotNil(t, cfg.TLS)
	require.Equal(t, filepath.Join(root, "auth", "listener.pem"), cfg.TLS.CertFile)
	require.Equal(t, cfg.TLS.CertFile, cfg.TLS.KeyFile)
	require.Equal(t, ca, cfg.TLS.ClientCAFile)
	require.Equal(t, "1.2", cfg.TLS.MinVersion)
	require.Equal(t, "1.2", cfg.TLS.MaxVersion)
	require.Equal(t, []string{"P256", "P384"}, cfg.TLS.CurvePreferences)
	require.Equal(t, []string{"TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256"}, cfg.TLS.CipherSuites)
}

func TestMapTCPSSLRejectsUnrepresentablePolicy(t *testing.T) {
	root := filepath.Join(t.TempDir(), "etc")
	cert := conf.Param{Name: "serverCert", Value: filepath.Join(root, "auth", "listener.pem")}
	for _, test := range []struct {
		explicit conf.Param
		fails    string
	}{
		{explicit: conf.Param{Name: "requireClientCert", Value: "true"}, fails: "sslRootCAPath"},
		{explicit: conf.Param{Name: "sslCommonNameToCheck", Value: "example"}, fails: "sslCommonNameToCheck"},
		{explicit: conf.Param{Name: "sslVersions", Value: "tls1.0"}, fails: "sslVersions"},
		{explicit: conf.Param{Name: "sslPassword", Value: "fixture-value"}, fails: "sslPassword"},
		{explicit: conf.Param{Name: "cipherSuite", Value: "ECDHE-ECDSA-AES128-SHA256"}, fails: "cipherSuite"},
	} {
		t.Run(test.explicit.Name, func(t *testing.T) {
			_, err := mapTLS(root, conf.Params{cert, test.explicit}, nil, nil)
			require.ErrorContains(t, err, test.fails)
			require.NotContains(t, err.Error(), "fixture-value")
		})
	}
}

func TestMapRejectsPlainAndTLSSamePort(t *testing.T) {
	root := filepath.Join(t.TempDir(), "etc")
	tree := splunkconf.Conf{Inputs: []splunkconf.Input{
		tcpInput(t, "tcp:1515", "plaintext"),
		tcpInput(t, "tcp-ssl:1515", "tls"),
	}}
	mapper := NewFactory().(splunkconf.InputMapperWithSettings)
	globals := map[string]conf.Params{
		"SSL": {{Name: "serverCert", Value: "$SPLUNK_HOME/etc/auth/listener.pem"}},
	}
	_, _, err := mapper.MapInputsWithSettings(tree, root, globals, nil, "")
	require.ErrorContains(t, err, "conflicting TLS configuration")
}

func TestMapServerTLS13Policy(t *testing.T) {
	root := filepath.Join(t.TempDir(), "etc")
	params := conf.Params{
		{Name: "serverCert", Value: filepath.Join(root, "auth", "listener.pem")},
		{Name: "ecdhCurves", Value: "prime256v1, secp384r1"},
	}
	server := conf.Map{
		"tls1.3": {
			"groups":      "secp384r1, secp521r1",
			"cipherSuite": "TLS_AES_256_GCM_SHA384:TLS_CHACHA20_POLY1305_SHA256:TLS_AES_128_GCM_SHA256",
		},
	}
	c, err := mapTLS(root, params, nil, server)
	require.NoError(t, err)
	require.Equal(t, []string{"P384"}, c.CurvePreferences)
	server["tls1.3"]["cipherSuite"] = "TLS_AES_256_GCM_SHA384"
	_, err = mapTLS(root, params, nil, server)
	require.ErrorContains(t, err, "[tls1.3]/cipherSuite")
}

func TestMapTLSBooleanAndAliases(t *testing.T) {
	root := filepath.Join(t.TempDir(), "etc")
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{value: "t", want: true},
		{value: "YES", want: true},
		{value: "1", want: true},
		{value: "f"},
		{value: "off"},
		{value: "on"},
		{value: "unknown"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			global := conf.Params{
				{Name: "serverCert", Value: "${SPLUNK_HOME}/etc/auth/listener.pem"},
				{Name: "privKeyPath", Value: "$SPLUNK_ETC/auth/key.pem"},
				{Name: "rootCA", Value: "$SPLUNK_ETC/auth/ca.pem"},
				{Name: "ecdhCurveName", Value: "secp384r1"},
				{Name: "requireClientCert", Value: "t"},
				{Name: "useSSLCompression", Value: "t"},
			}
			local := conf.Params{
				{Name: "requireClientCert", Value: tc.value},
				{Name: "useSSLCompression", Value: "f"},
			}
			cfg, err := mapTLS(root, local, global, nil)
			require.NoError(t, err)
			require.Equal(t, filepath.Join(root, "auth", "key.pem"), cfg.KeyFile)
			require.Equal(t, []string{"P384"}, cfg.CurvePreferences)
			if tc.want {
				require.Equal(t, filepath.Join(root, "auth", "ca.pem"), cfg.ClientCAFile)
			} else {
				require.Empty(t, cfg.ClientCAFile)
			}
		})
	}
}

func TestMapTLSStockCertificateRequiresClientAuth(t *testing.T) {
	root := filepath.Join(t.TempDir(), "etc")
	for _, value := range []string{"", "f", "on"} {
		params := conf.Params{
			{Name: "serverCert", Value: "$SPLUNK_HOME/etc/auth/server.pem"},
			{Name: "requireClientCert", Value: value},
		}
		_, err := mapTLS(root, params, nil, nil)
		require.ErrorContains(t, err, "requires requireClientCert = true")
	}
	cfg, err := mapTLS(root, conf.Params{
		{Name: "serverCert", Value: "$SPLUNK_HOME/etc/auth/server.pem"},
		{Name: "requireClientCert", Value: "t"},
		{Name: "sslRootCAPath", Value: "$SPLUNK_ETC/auth/client-ca.pem"},
	}, nil, nil)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "auth", "client-ca.pem"), cfg.ClientCAFile)
}

func TestTLSPath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "etc")
	want := filepath.Join(root, "auth", "ca.pem")
	for _, tc := range []struct {
		name string
		root string
		path string
		err  string
	}{
		{name: "absolute", path: want},
		{name: "home token", root: root, path: "${SPLUNK_HOME}/etc/auth/ca.pem"},
		{name: "configuration token", root: root, path: "$SPLUNK_ETC/auth/ca.pem"},
		{name: "relative", root: root, path: "auth/ca.pem", err: "absolute path"},
		{name: "missing root", path: "$SPLUNK_ETC/auth/ca.pem", err: "absolute path"},
		{name: "required", root: root, err: "is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tlsPath(tc.root, "test path", tc.path)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}

func TestTLSVersions(t *testing.T) {
	for _, tc := range []struct {
		input string
		min   string
		max   string
		err   string
	}{
		{min: "1.2", max: "1.3"},
		{input: "TLS1.2", min: "1.2", max: "1.2"},
		{input: "tls1.3", min: "1.3", max: "1.3"},
		{input: "*,-ssl2,-tls1.0,-tls1.3", min: "1.2", max: "1.2"},
		{input: "tls,-tls1.2", min: "1.3", max: "1.3"},
		{input: "tls,-tls1.2,-tls1.3", err: "disables all supported"},
		{input: "tls1.1", err: "must select TLS 1.2 or TLS 1.3"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			minVersion, maxVersion, err := tlsVersions(tc.input)
			if tc.err != "" {
				require.ErrorContains(t, err, tc.err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.min, minVersion)
			require.Equal(t, tc.max, maxVersion)
		})
	}
}
