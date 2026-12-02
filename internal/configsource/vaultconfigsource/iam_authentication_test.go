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

package vaultconfigsource

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/hashicorp/vault/api"
	"github.com/stretchr/testify/require"
)

type capturedIAMLogin struct {
	decodeErr   error
	loginData   map[string]any
	requestPath string
}

func TestIAMAuthenticationToken(t *testing.T) {
	accessKeyID := "AKIDEXAMPLE"
	secretAccessKey := "fake-secret-access-key" // #nosec G101 -- deliberately fake credential for request-signing test
	securityToken := "fake-security-token"
	headerValue := "vault.example.com"
	mount := "custom-aws"
	role := "test-role"

	client, captured := newTestVaultClient(t)

	authentication := IAMAuthentication{
		AWSAccessKeyID:     &accessKeyID,
		AWSSecretAccessKey: &secretAccessKey,
		AWSSecurityToken:   &securityToken,
		HeaderValue:        &headerValue,
		Mount:              &mount,
		Role:               &role,
	}
	token, err := getClientToken(t.Context(), client, Authentication{IAMAuthentication: &authentication})
	require.NoError(t, err)
	require.Equal(t, "test-vault-token", token)
	require.NoError(t, captured.decodeErr)
	require.Equal(t, "/v1/auth/custom-aws/login", captured.requestPath)
	require.Equal(t, role, captured.loginData["role"])
	require.Equal(t, http.MethodPost, captured.loginData["iam_http_request_method"])

	headers := decodeIAMRequestHeaders(t, captured.loginData)
	require.Equal(t, headerValue, headers.Get("X-Vault-AWS-IAM-Server-ID"))
	require.Equal(t, securityToken, headers.Get("X-Amz-Security-Token"))
	require.Contains(t, headers.Get("Authorization"), "Credential="+accessKeyID+"/")
	require.Contains(t, headers.Get("Authorization"), "/us-east-1/sts/aws4_request")

	encodedBody, ok := captured.loginData["iam_request_body"].(string)
	require.True(t, ok)
	requestBody, err := base64.StdEncoding.DecodeString(encodedBody)
	require.NoError(t, err)
	require.Contains(t, string(requestBody), "Action=GetCallerIdentity")
}

func TestIAMAuthenticationTokenEnvironmentCredentials(t *testing.T) {
	accessKeyID := "ENVAKIDEXAMPLE"
	secretAccessKey := "fake-environment-secret-access-key" // #nosec G101 -- deliberately fake credential for request-signing test
	securityToken := "fake-environment-security-token"
	t.Setenv("AWS_ACCESS_KEY_ID", accessKeyID)
	t.Setenv("AWS_SECRET_ACCESS_KEY", secretAccessKey)
	t.Setenv("AWS_SESSION_TOKEN", securityToken)
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	client, captured := newTestVaultClient(t)
	token, err := (&IAMAuthentication{}).Token(t.Context(), client)
	require.NoError(t, err)
	require.Equal(t, "test-vault-token", token)
	require.NoError(t, captured.decodeErr)
	require.Equal(t, "/v1/auth/aws/login", captured.requestPath)
	require.Empty(t, captured.loginData["role"])

	headers := decodeIAMRequestHeaders(t, captured.loginData)
	require.Equal(t, securityToken, headers.Get("X-Amz-Security-Token"))
	require.Contains(t, headers.Get("Authorization"), "Credential="+accessKeyID+"/")
	require.Contains(t, headers.Get("Authorization"), "/us-east-1/sts/aws4_request")
}

func TestIAMAuthenticationTokenErrors(t *testing.T) {
	accessKey := "AKIDEXAMPLE"
	secretKey := "fake-secret-access-key" // #nosec G101 -- deliberately fake signing credential
	authentication := IAMAuthentication{
		AWSAccessKeyID:     &accessKey,
		AWSSecretAccessKey: &secretKey,
	}

	t.Run("incomplete static credentials", func(t *testing.T) {
		_, err := (&IAMAuthentication{AWSAccessKeyID: &accessKey}).Token(t.Context(), nil)
		require.ErrorContains(t, err, "both AWS access key ID and secret access key are required")
	})

	for _, tc := range []struct {
		name   string
		body   string
		err    string
		status int
	}{
		{"Vault rejects login", `{"errors":["login rejected"]}`, "login rejected", http.StatusForbidden},
		{"Vault omits auth", `{"data":{"key":"value"}}`, "empty response from credential provider", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := testVaultClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			_, err := authentication.Token(t.Context(), client)
			require.ErrorContains(t, err, tc.err)
		})
	}
}

func TestRetrieveIAMCredentialsFromContainer(t *testing.T) {
	for _, name := range []string{
		"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY",
		"AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_WEB_IDENTITY_TOKEN_FILE",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
	} {
		t.Setenv(name, "")
	}
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", dir+"/config")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", dir+"/credentials")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ROLE_ARN", "arn:aws:iam::123456789012:role/vault")
	t.Setenv("AWS_ROLE_SESSION_NAME", "vault-test")

	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"AccessKeyId":"BASEKEY","SecretAccessKey":"fake-base-key","Token":"base-token","Expiration":"2099-01-01T00:00:00Z"}`))
	}))
	t.Cleanup(metadata.Close)
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", metadata.URL)

	t.Run("assume role", func(t *testing.T) {
		signed := make(chan string, 1)
		stsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			signed <- r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(`<AssumeRoleResponse><AssumeRoleResult><Credentials><AccessKeyId>ROLEKEY</AccessKeyId><SecretAccessKey>fake-role-key</SecretAccessKey><SessionToken>role-token</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials></AssumeRoleResult></AssumeRoleResponse>`))
		}))
		t.Cleanup(stsServer.Close)
		t.Setenv("AWS_ENDPOINT_URL_STS", stsServer.URL)

		creds, err := retrieveIAMCredentials(t.Context())
		require.NoError(t, err)
		require.Equal(t, "ROLEKEY", creds.AccessKeyID)
		require.Equal(t, "role-token", creds.SessionToken)
		require.Contains(t, <-signed, "Credential=BASEKEY/")
	})

	t.Run("fall back to container credentials if role is rejected", func(t *testing.T) {
		stsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "role rejected", http.StatusForbidden)
		}))
		t.Cleanup(stsServer.Close)
		t.Setenv("AWS_ENDPOINT_URL_STS", stsServer.URL)

		creds, err := retrieveIAMCredentials(t.Context())
		require.NoError(t, err)
		require.Equal(t, "BASEKEY", creds.AccessKeyID)
	})

	t.Run("invalid AWS config", func(t *testing.T) {
		t.Setenv("AWS_MAX_ATTEMPTS", "invalid")

		_, err := (&IAMAuthentication{}).Token(t.Context(), nil)
		require.ErrorContains(t, err, "load AWS configuration")
	})

	t.Run("container credentials unavailable", func(t *testing.T) {
		unavailable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "credentials unavailable", http.StatusForbidden)
		}))
		t.Cleanup(unavailable.Close)
		t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", unavailable.URL)

		_, err := (&IAMAuthentication{}).Token(t.Context(), nil)
		require.ErrorContains(t, err, "retrieve AWS credentials")
	})
}

func TestSignedIAMLoginDataRegionalEndpoint(t *testing.T) {
	t.Setenv("AWS_STS_REGIONAL_ENDPOINTS", "regional")
	t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
	t.Setenv("AWS_USE_FIPS_ENDPOINT", "false")
	t.Setenv("AWS_USE_DUALSTACK_ENDPOINT", "false")
	creds := aws.Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "fake-secret-key"} // #nosec G101 -- deliberately fake signing credential
	loginData, err := signedIAMLoginData(t.Context(), creds, "vault.example.com", "test-role")
	require.NoError(t, err)
	require.Equal(t, base64.StdEncoding.EncodeToString([]byte("https://sts.us-east-1.amazonaws.com/")), loginData["iam_request_url"])
	require.Contains(t, decodeIAMRequestHeaders(t, loginData).Get("Authorization"), "x-vault-aws-iam-server-id")
}

func TestSignedIAMLoginDataSharedSTSEndpoint(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(configPath, []byte(`
[default]
sts_regional_endpoints = regional
[profile vault]
sts_regional_endpoints = Regional
[profile global]
sts_regional_endpoints = legacy
[profile override]
sts_regional_endpoints = legacy
[profile fips]
use_fips_endpoint = true
[profile dualstack]
use_dualstack_endpoint = true
[profile both]
use_fips_endpoint = true
use_dualstack_endpoint = true
`), 0o600))
	credentialsPath := filepath.Join(dir, "credentials")
	require.NoError(t, os.WriteFile(credentialsPath, []byte(`
[override]
sts_regional_endpoints = regional
`), 0o600))
	t.Setenv("AWS_CONFIG_FILE", configPath)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsPath)

	const (
		globalURL    = "https://sts.amazonaws.com/"
		regionalURL  = "https://sts.us-east-1.amazonaws.com/"
		fipsURL      = "https://sts-fips.us-east-1.amazonaws.com/"
		dualStackURL = "https://sts.us-east-1.api.aws/"
		fipsDualURL  = "https://sts-fips.us-east-1.api.aws/"
	)
	for _, tc := range []struct {
		name           string
		profile        string
		defaultProfile string
		loadConfig     string
		envMode        string
		envFIPS        string
		envDualStack   string
		wantURL        string
	}{
		{name: "default profile", loadConfig: "1", wantURL: regionalURL},
		{name: "named profile", profile: "vault", defaultProfile: "global", loadConfig: "true", wantURL: regionalURL},
		{name: "default profile environment fallback", defaultProfile: "global", loadConfig: "true", wantURL: globalURL},
		{name: "credentials file overrides config", profile: "override", loadConfig: "true", wantURL: regionalURL},
		{name: "environment overrides profile", profile: "vault", loadConfig: "true", envMode: "Legacy", wantURL: globalURL},
		{name: "shared config disabled", profile: "vault", loadConfig: "false", wantURL: globalURL},
		{name: "missing profile", profile: "missing", loadConfig: "true", wantURL: globalURL},
		{name: "FIPS environment setting takes precedence over legacy mode", envMode: "legacy", envFIPS: "TRUE", wantURL: fipsURL},
		{name: "FIPS shared profile", profile: "fips", loadConfig: "true", wantURL: fipsURL},
		{name: "regional mode still honors profile FIPS", profile: "fips", loadConfig: "true", envMode: "regional", wantURL: fipsURL},
		{name: "environment disables profile FIPS", profile: "fips", loadConfig: "true", envFIPS: "false", wantURL: globalURL},
		{name: "FIPS profile ignored when shared config is disabled", profile: "fips", loadConfig: "false", wantURL: globalURL},
		{name: "dual-stack environment setting", envDualStack: "true", wantURL: dualStackURL},
		{name: "dual-stack shared profile", profile: "dualstack", loadConfig: "true", wantURL: dualStackURL},
		{name: "FIPS dual-stack shared profile", profile: "both", loadConfig: "true", wantURL: fipsDualURL},
		{name: "environment disables profile dual-stack", profile: "both", loadConfig: "true", envDualStack: "false", wantURL: fipsURL},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("AWS_PROFILE", tc.profile)
			t.Setenv("AWS_DEFAULT_PROFILE", tc.defaultProfile)
			t.Setenv("AWS_SDK_LOAD_CONFIG", tc.loadConfig)
			t.Setenv("AWS_STS_REGIONAL_ENDPOINTS", tc.envMode)
			t.Setenv("AWS_USE_FIPS_ENDPOINT", tc.envFIPS)
			t.Setenv("AWS_USE_DUALSTACK_ENDPOINT", tc.envDualStack)

			creds := aws.Credentials{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "fake-secret-key"} // #nosec G101 -- deliberately fake signing credential
			loginData, err := signedIAMLoginData(t.Context(), creds, "", "")
			require.NoError(t, err)
			require.Equal(t, base64.StdEncoding.EncodeToString([]byte(tc.wantURL)), loginData["iam_request_url"])
			require.Contains(t, decodeIAMRequestHeaders(t, loginData).Get("Authorization"), "/us-east-1/sts/aws4_request")
		})
	}
}

func TestVaultIAMSTSHostInvalidConfiguration(t *testing.T) {
	t.Run("invalid mode", func(t *testing.T) {
		t.Setenv("AWS_STS_REGIONAL_ENDPOINTS", "invalid")
		t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
		_, err := vaultIAMSTSHost(t.Context())
		require.ErrorContains(t, err, "invalid AWS STS endpoint mode")
	})

	for _, envKey := range []string{"AWS_USE_FIPS_ENDPOINT", "AWS_USE_DUALSTACK_ENDPOINT"} {
		t.Run(envKey, func(t *testing.T) {
			t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
			t.Setenv("AWS_STS_REGIONAL_ENDPOINTS", "legacy")
			t.Setenv("AWS_USE_FIPS_ENDPOINT", "")
			t.Setenv("AWS_USE_DUALSTACK_ENDPOINT", "")
			t.Setenv(envKey, "invalid")
			_, err := vaultIAMSTSHost(t.Context())
			require.ErrorContains(t, err, "invalid "+envKey+" setting")
		})
	}

	t.Run("invalid shared configuration", func(t *testing.T) {
		configPath := filepath.Join(t.TempDir(), "config")
		require.NoError(t, os.WriteFile(configPath, []byte("[broken\n"), 0o600))
		t.Setenv("AWS_CONFIG_FILE", configPath)
		t.Setenv("AWS_STS_REGIONAL_ENDPOINTS", "")
		t.Setenv("AWS_SDK_LOAD_CONFIG", "true")
		_, err := signedIAMLoginData(t.Context(), aws.Credentials{}, "", "")
		require.ErrorContains(t, err, "load AWS shared profile")
	})
}

func newTestVaultClient(t *testing.T) (*api.Client, *capturedIAMLogin) {
	t.Helper()
	captured := &capturedIAMLogin{}
	client := testVaultClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.requestPath = r.URL.Path
		captured.decodeErr = json.NewDecoder(r.Body).Decode(&captured.loginData)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"auth":{"client_token":"test-vault-token"}}`))
	}))
	return client, captured
}

func testVaultClient(t *testing.T, handler http.Handler) *api.Client {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	config := api.DefaultConfig()
	config.Address = server.URL
	client, err := api.NewClient(config)
	require.NoError(t, err)
	return client
}

func decodeIAMRequestHeaders(t *testing.T, loginData map[string]any) http.Header {
	t.Helper()
	encodedHeaders, ok := loginData["iam_request_headers"].(string)
	require.True(t, ok)
	headerJSON, err := base64.StdEncoding.DecodeString(encodedHeaders)
	require.NoError(t, err)
	var headers http.Header
	require.NoError(t, json.Unmarshal(headerJSON, &headers))
	return headers
}
