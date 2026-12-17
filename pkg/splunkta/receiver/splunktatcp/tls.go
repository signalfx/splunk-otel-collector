// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

package splunktatcp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.opentelemetry.io/collector/config/configtls"

	"github.com/signalfx/splunk-otel-collector/pkg/splunkconf/conf"
)

const handshakeTimeoutKey = "sslServerHandshakeTimeout"

var tlsSettings = []string{
	"serverCert", "privKeyPath", "sslRootCAPath", "rootCA", "sslPassword", "password",
	"requireClientCert", "sslVersions", "cipherSuite", "ecdhCurves", "ecdhCurveName",
	"sslCommonNameToCheck", "sslAltNameToCheck", "dhFile", "dhfile", "supportSSLV3Only",
	"allowSslRenegotiation", "useSSLCompression", "sslQuietShutdown",
	handshakeTimeoutKey, "logCertificateData", "certLogMaxCacheEntries", "certLogRepeatFrequency",
}

func tlsParam(local, global conf.Params, key string) *conf.Param {
	if p := local.Get(key); p != nil {
		return p
	}
	return global.Get(key)
}

func mapTLS(root string, local, global conf.Params, server conf.Map) (*configtls.ServerConfig, error) {
	value := func(key string) string {
		if p := tlsParam(local, global, key); p != nil {
			return p.Value
		}
		return ""
	}
	enabled := func(key string) bool {
		params := conf.Params{{Name: key, Value: value(key)}}
		return params.Bool(key, false)
	}
	for _, key := range []string{"sslPassword", "password", "sslCommonNameToCheck", "sslAltNameToCheck", "dhFile", "dhfile"} {
		if value(key) != "" {
			// The setting may contain a password, so only report its name.
			return nil, fmt.Errorf("%s is unsupported for raw TCP TLS", key)
		}
	}
	for _, key := range []string{"supportSSLV3Only", "useSSLCompression"} {
		if enabled(key) {
			return nil, fmt.Errorf("%s is unsupported for raw TCP TLS", key)
		}
	}

	cfg := configtls.NewDefaultServerConfig()
	var err error
	cfg.CertFile, err = tlsPath(root, "serverCert", value("serverCert"))
	if err != nil {
		return nil, err
	}

	cfg.KeyFile = cfg.CertFile
	if key := value("privKeyPath"); key != "" {
		cfg.KeyFile, err = tlsPath(root, "privKeyPath", key)
		if err != nil {
			return nil, err
		}
	}

	requireClientCert := enabled("requireClientCert")
	// The UF spec documents that default certificates require client auth
	// even when the setting is false. Require an explicit opt-in on the
	// conventional stock path rather than silently opening it to clients.
	if !requireClientCert && isStockCertPath(root, cfg.CertFile) {
		return nil, errors.New("serverCert at the default Splunk path requires requireClientCert = true; use a different certificate path for server-only TLS")
	}
	if requireClientCert {
		ca := value("sslRootCAPath")
		if ca == "" {
			ca = value("rootCA")
		}
		if ca == "" {
			ca = server["sslConfig"]["sslRootCAPath"]
		}
		cfg.ClientCAFile, err = tlsPath(root, "sslRootCAPath for requireClientCert", ca)
		if err != nil {
			return nil, err
		}
	}

	cfg.MinVersion, cfg.MaxVersion, err = tlsVersions(value("sslVersions"))
	if err != nil {
		return nil, err
	}
	cfg.CipherSuites, err = tlsCipherSuites(value("cipherSuite"))
	if err != nil {
		return nil, err
	}
	curves := value("ecdhCurves")
	if curves == "" {
		curves = value("ecdhCurveName")
	}
	cfg.CurvePreferences, err = tlsCurves(curves)
	if err != nil {
		return nil, err
	}
	if cfg.MaxVersion == "1.3" {
		if err := applyTLS13Policy(&cfg, server["tls1.3"]); err != nil {
			return nil, err
		}
	}
	return &cfg, nil
}

func isStockCertPath(root, certFile string) bool {
	if root == "" {
		return false
	}
	stockPath := filepath.Join(root, "auth", "server.pem")
	if strings.EqualFold(stockPath, certFile) {
		return true
	}
	stock, err := os.Stat(stockPath)
	if err != nil {
		return false
	}
	cert, err := os.Stat(certFile)
	return err == nil && os.SameFile(stock, cert)
}

func tlsPath(root, setting, value string) (string, error) {
	if value == "" {
		return "", fmt.Errorf("%s is required for raw TCP TLS", setting)
	}
	tokens := []struct {
		name string
		path string
	}{
		{"${SPLUNK_HOME}", filepath.Dir(root)},
		{"$SPLUNK_HOME", filepath.Dir(root)},
		{"${SPLUNK_ETC}", root},
		{"$SPLUNK_ETC", root},
	}
	for _, token := range tokens {
		rest, matches := strings.CutPrefix(value, token.name)
		if matches && root != "" && len(rest) > 0 && os.IsPathSeparator(rest[0]) {
			value = filepath.Join(token.path, rest[1:])
			break
		}
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("%s must use an absolute path", setting)
	}
	return filepath.Clean(value), nil
}

func tlsVersions(raw string) (string, string, error) {
	if raw == "" {
		return "1.2", "1.3", nil
	}
	var tls12, tls13 bool
	for item := range strings.SplitSeq(strings.ToLower(raw), ",") {
		switch strings.TrimSpace(item) {
		case "*", "tls":
			tls12, tls13 = true, true
		case "tls1.2":
			tls12 = true
		case "tls1.3":
			tls13 = true
		case "-tls1.2":
			tls12 = false
		case "-tls1.3":
			tls13 = false
		case "-ssl2", "-ssl3", "-tls1.0", "-tls1.1":
			// These protocol versions cannot be enabled.
		default:
			return "", "", errors.New("sslVersions must select TLS 1.2 or TLS 1.3")
		}
	}
	switch {
	case tls12 && tls13:
		return "1.2", "1.3", nil
	case tls12:
		return "1.2", "1.2", nil
	case tls13:
		return "1.3", "1.3", nil
	default:
		return "", "", errors.New("sslVersions disables all supported TLS versions")
	}
}

func tlsCipherSuites(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var suites []string
	for item := range strings.SplitSeq(raw, ":") {
		switch strings.TrimSpace(item) {
		case "ECDHE-ECDSA-AES256-GCM-SHA384":
			suites = append(suites, "TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384")
		case "ECDHE-RSA-AES256-GCM-SHA384":
			suites = append(suites, "TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384")
		case "ECDHE-ECDSA-AES128-GCM-SHA256":
			suites = append(suites, "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256")
		case "ECDHE-RSA-AES128-GCM-SHA256":
			suites = append(suites, "TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256")
		case "ECDHE-ECDSA-AES256-SHA384", "ECDHE-RSA-AES256-SHA384", "ECDHE-ECDSA-AES128-SHA256", "ECDHE-RSA-AES128-SHA256":
			// These CBC suites are present in packaged UF defaults. Their
			// omission narrows the configured set.
		default:
			return nil, errors.New("cipherSuite contains an unsupported OpenSSL cipher or expression")
		}
	}
	if len(suites) == 0 {
		return nil, errors.New("cipherSuite requires at least one supported ECDHE AES-GCM cipher")
	}
	return suites, nil
}

func tlsCurves(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var curves []string
	for item := range strings.SplitSeq(strings.ToLower(raw), ",") {
		switch strings.TrimSpace(item) {
		case "prime256v1", "secp256r1":
			curves = append(curves, "P256")
		case "secp384r1":
			curves = append(curves, "P384")
		case "secp521r1":
			curves = append(curves, "P521")
		default:
			return nil, errors.New("ecdhCurves contains an unsupported curve")
		}
	}
	return curves, nil
}

func applyTLS13Policy(cfg *configtls.ServerConfig, settings map[string]string) error {
	if raw := settings["cipherSuite"]; raw != "" {
		// Go selects its TLS 1.3 ciphers. The packaged UF list names the
		// same ciphers, but a narrower configured list cannot be enforced.
		required := []string{"TLS_AES_128_GCM_SHA256", "TLS_AES_256_GCM_SHA384", "TLS_CHACHA20_POLY1305_SHA256"}
		configured := strings.Split(raw, ":")
		for i := range configured {
			configured[i] = strings.TrimSpace(configured[i])
		}
		slices.Sort(configured)
		if !slices.Equal(configured, required) {
			return errors.New("custom server.conf [tls1.3]/cipherSuite is unsupported for raw TCP TLS")
		}
	}
	if raw := settings["groups"]; raw != "" {
		curves, err := tlsCurves(raw)
		if err != nil {
			return fmt.Errorf("server.conf [tls1.3]/groups: %w", err)
		}
		if cfg.MinVersion == "1.2" && len(cfg.CurvePreferences) > 0 {
			// Go uses one group list for both versions. Restrict it to
			// groups allowed by both configured policies.
			curves = slices.DeleteFunc(curves, func(curve string) bool {
				return !slices.Contains(cfg.CurvePreferences, curve)
			})
			if len(curves) == 0 {
				return errors.New("configured TLS 1.2 and TLS 1.3 curves have no common supported group")
			}
		}
		cfg.CurvePreferences = curves
	}
	return nil
}
