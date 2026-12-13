// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cyberarkconfigsource

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCCPRetrievePOSTWithClientCertificate(t *testing.T) {
	certFile, keyFile, roots := mockClientCertificate(t)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, http.MethodPost, req.Method)
		assert.Equal(t, "/CustomCCP/api/Accounts", req.URL.Path)
		assert.Empty(t, req.URL.RawQuery)
		assert.Equal(t, "application/json", req.Header.Get("Content-Type"))
		assert.NotEmpty(t, req.TLS.VerifiedChains)
		var params map[string]any
		if assert.NoError(t, json.NewDecoder(req.Body).Decode(&params)) {
			assert.Equal(t, map[string]any{
				"AppID":                       "collector",
				"Query":                       "Safe=DB;VirtualUsername=monitor",
				"QueryFormat":                 "Exact",
				"Reason":                      "test collection",
				"FailRequestOnPasswordChange": true,
			}, params)
		}
		_, _ = w.Write([]byte(`{"Content":"mock-password","UserName":"active-db","Object":"account-b","Safe":"DB","Port":1433,"Database":null,"PasswordChangeInProcess":"False"}`))
	}))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: roots}
	server.StartTLS()
	t.Cleanup(server.Close)

	cfg := &Config{
		AppID: "collector", Query: "Safe=DB;VirtualUsername=monitor", Reason: "test collection",
		CCP: &CCPConfig{Endpoint: server.URL + "/CustomCCP/api/Accounts"},
	}
	cfg.CCP.TLS.CAFile = writeMockCA(t, server)
	cfg.CCP.TLS.CertFile, cfg.CCP.TLS.KeyFile = certFile, keyFile
	r, err := newCCPRetriever(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(r.closeIdleConnections)
	got, err := r.retrieve(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"Password": "mock-password", "UserName": "active-db", "Name": "account-b", "Safe": "DB", "Port": "1433",
	}, got)
}

func TestCCPRetrieveGETAndErrorCodes(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, http.MethodGet, req.Method)
		assert.Equal(t, "DB Team", req.URL.Query().Get("Safe"))
		assert.Equal(t, "SQL metrics", req.URL.Query().Get("Object"))
		assert.Empty(t, req.URL.Query().Get("Folder"))
		assert.Equal(t, "true", req.URL.Query().Get("FailRequestOnPasswordChange"))
		w.Header().Set("Retry-After", "2")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ErrorCode":"APPAP007E","ErrorMsg":"mock sensitive details"}`))
	}))
	t.Cleanup(server.Close)

	cfg := &Config{AppID: "collector", Safe: "DB Team", Object: "SQL metrics",
		CCP: &CCPConfig{Endpoint: server.URL + "/AIMWebService/api/Accounts", RequestMethod: "get"},
	}
	cfg.CCP.TLS.CAFile = writeMockCA(t, server)
	r, err := newCCPRetriever(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(r.closeIdleConnections)
	_, err = r.retrieve(t.Context())
	require.Error(t, err)
	assert.Equal(t, &retrievalError{
		kind: failureTransient, code: "APPAP007E", status: http.StatusBadRequest, retryAfter: 2 * time.Second,
	}, retrievalFailure(err))
	assert.NotContains(t, err.Error(), "mock sensitive details")
}

func TestCCPRejectsUntrustedPeerAndRedirect(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/second" {
			t.Error("must not follow a CCP redirect")
			return
		}
		http.Redirect(w, req, "/second", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(server.Close)
	cfg := &Config{AppID: "collector", Safe: "DB", Object: "db",
		CCP: &CCPConfig{Endpoint: server.URL + "/AIMWebService/api/Accounts"},
	}
	r, err := newCCPRetriever(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(r.closeIdleConnections)
	_, err = r.retrieve(t.Context())
	require.Error(t, err)
	assert.Equal(t, failureTLS, retrievalFailure(err).kind)

	cfg.CCP.TLS.CAFile = writeMockCA(t, server)
	r, err = newCCPRetriever(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(r.closeIdleConnections)
	_, err = r.retrieve(t.Context())
	require.Error(t, err)
	assert.Equal(t, http.StatusTemporaryRedirect, retrievalFailure(err).status)
}

func TestCCPRejectsInvalidResponses(t *testing.T) {
	for _, tt := range []struct {
		body string
		kind failureKind
	}{
		{`{"Content":"abc","content":"def"}`, failureResponse},
		{`{"Content":"abc"}{}`, failureResponse},
		{`[{"Content":"abc"}]`, failureResponse},
		{`{"Content":"abc","Name":"x","Object":"y"}`, failureResponse},
		{`{"Content":"abc","ErrorCode":"APPAP306E"}`, failureResponse},
		{`{"Content":"abc","PasswordChangeInProcess":true}`, failureRotation},
		{`{"Content":"abc","PasswordChangeInProcess":"ambiguous"}`, failureResponse},
	} {
		_, err := parseCCPOutput([]byte(tt.body))
		require.Error(t, err)
		assert.Equal(t, tt.kind, retrievalFailure(err).kind)
	}

	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", maxResponseBytes+1)))
	}))
	t.Cleanup(server.Close)
	cfg := &Config{CCP: &CCPConfig{Endpoint: server.URL + "/AIMWebService/api/Accounts"}}
	cfg.CCP.TLS.CAFile = writeMockCA(t, server)
	r, err := newCCPRetriever(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(r.closeIdleConnections)
	_, err = r.retrieve(t.Context())
	require.Error(t, err)
	assert.Equal(t, failureResponse, retrievalFailure(err).kind)
}

func mockClientCertificate(t *testing.T) (string, string, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	require.NoError(t, err)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(certPEM))
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "client.pem"), filepath.Join(dir, "client-key.pem")
	require.NoError(t, os.WriteFile(certFile, certPEM, 0o600))
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600))
	return certFile, keyFile, roots
}

func writeMockCA(t *testing.T, server *httptest.Server) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ccp-ca.pem")
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600))
	return path
}
