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
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/hashicorp/vault/api"
	"github.com/stretchr/testify/require"
)

const assumeRoleResponse = `<AssumeRoleResponse><AssumeRoleResult><Credentials><AccessKeyId>ROLEKEY</AccessKeyId><SecretAccessKey>fake-role-key</SecretAccessKey><SessionToken>role-token</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials></AssumeRoleResult></AssumeRoleResponse>`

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
	t.Setenv("AWS_SDK_LOAD_CONFIG", "")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_ROLE_ARN", "arn:aws:iam::123456789012:role/vault")
	t.Setenv("AWS_ROLE_SESSION_NAME", "vault-test")

	metadata := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"AccessKeyId":"BASEKEY","SecretAccessKey":"fake-base-key","Token":"base-token","Expiration":"2099-01-01T00:00:00Z"}`))
	}))
	t.Cleanup(metadata.Close)
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", metadata.URL)

	t.Run("shared config credential precedence", func(t *testing.T) {
		t.Setenv("AWS_ROLE_ARN", "")
		configPath := filepath.Join(t.TempDir(), "config")
		t.Setenv("AWS_CONFIG_FILE", configPath)
		require.NoError(t, os.WriteFile(configPath, []byte("[default]\naws_access_key_id = CONFIGKEY\naws_secret_access_key = fake-config-key\n"), 0o600))

		for _, tt := range []struct {
			name        string
			loadConfig  string
			accessKeyID string
		}{
			{"unset", "", "BASEKEY"},
			{"disabled", "false", "BASEKEY"},
			{"enabled", "true", "CONFIGKEY"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Setenv("AWS_SDK_LOAD_CONFIG", tt.loadConfig)
				creds, err := retrieveIAMCredentials(t.Context())
				require.NoError(t, err)
				require.Equal(t, tt.accessKeyID, creds.AccessKeyID)
			})
		}

		t.Run("disabled still reads the shared credentials file", func(t *testing.T) {
			t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
			credentialsPath := filepath.Join(t.TempDir(), "credentials")
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credentialsPath)
			require.NoError(t, os.WriteFile(credentialsPath, []byte("[default]\naws_access_key_id = SHAREDKEY\naws_secret_access_key = fake-shared-key\n"), 0o600))
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "SHAREDKEY", creds.AccessKeyID)
		})
	})

	t.Run("legacy profile selection", func(t *testing.T) {
		t.Setenv("AWS_ROLE_ARN", "")
		t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
		t.Setenv("AWS_DEFAULT_PROFILE", "alternate")
		path := filepath.Join(t.TempDir(), "credentials")
		t.Setenv("AWS_SHARED_CREDENTIALS_FILE", path)
		const defaultProfile = "[default]\naws_access_key_id = DEFAULTKEY\naws_secret_access_key = fake-default-key\n"
		const alternateProfile = "[alternate]\naws_access_key_id = ALTKEY\naws_secret_access_key = fake-alternate-key\n"
		require.NoError(t, os.WriteFile(path, []byte(defaultProfile+alternateProfile), 0o600))

		for _, tt := range []struct {
			name        string
			loadConfig  string
			profile     string
			envKey      string
			accessKeyID string
		}{
			{name: "shared config unset", accessKeyID: "DEFAULTKEY"},
			{name: "shared config disabled", loadConfig: "false", accessKeyID: "DEFAULTKEY"},
			{name: "explicit profile", loadConfig: "false", profile: "alternate", accessKeyID: "ALTKEY"},
			{name: "environment credentials", loadConfig: "false", envKey: "ENVKEY", accessKeyID: "ENVKEY"},
			{name: "shared config enabled", loadConfig: "true", accessKeyID: "ALTKEY"},
		} {
			t.Run(tt.name, func(t *testing.T) {
				t.Setenv("AWS_SDK_LOAD_CONFIG", tt.loadConfig)
				t.Setenv("AWS_PROFILE", tt.profile)
				t.Setenv("AWS_ACCESS_KEY_ID", tt.envKey)
				t.Setenv("AWS_SECRET_ACCESS_KEY", "fake-environment-key")
				creds, err := retrieveIAMCredentials(t.Context())
				require.NoError(t, err)
				require.Equal(t, tt.accessKeyID, creds.AccessKeyID)
			})
		}

		t.Run("missing default profile falls back to metadata", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "credentials")
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", path)
			require.NoError(t, os.WriteFile(path, []byte(alternateProfile), 0o600))
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "BASEKEY", creds.AccessKeyID)
		})
	})

	t.Run("missing optional profile", func(t *testing.T) {
		t.Setenv("AWS_PROFILE", "missing")
		t.Setenv("AWS_SDK_LOAD_CONFIG", "")
		// An explicitly named profile must never fall through to the default profile's keys.
		path := filepath.Join(t.TempDir(), "credentials")
		require.NoError(t, os.WriteFile(path, []byte("[default]\naws_access_key_id=DEFAULTKEY\naws_secret_access_key=fake-default-key\n"), 0o600))
		t.Setenv("AWS_SHARED_CREDENTIALS_FILE", path)

		t.Run("environment credentials", func(t *testing.T) {
			t.Setenv("AWS_ACCESS_KEY_ID", "ENVKEY")
			t.Setenv("AWS_SECRET_ACCESS_KEY", "fake-env-key")
			t.Setenv("AWS_SESSION_TOKEN", "fake-env-token")
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "ENVKEY", creds.AccessKeyID)
			require.Equal(t, "fake-env-token", creds.SessionToken)
		})

		t.Run("container credentials", func(t *testing.T) {
			t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
			t.Setenv("AWS_ROLE_ARN", "")
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "BASEKEY", creds.AccessKeyID)
		})

		t.Run("disabled config file is ignored during fallback", func(t *testing.T) {
			t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
			t.Setenv("AWS_ROLE_ARN", "")
			configPath := filepath.Join(t.TempDir(), "config")
			t.Setenv("AWS_CONFIG_FILE", configPath)
			require.NoError(t, os.WriteFile(configPath, []byte("[malformed\n"), 0o600))
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "BASEKEY", creds.AccessKeyID)
		})

		t.Run("assume role with custom STS endpoint and CA bundle", func(t *testing.T) {
			signed := make(chan string, 1)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				signed <- r.Header.Get("Authorization")
				w.Header().Set("Content-Type", "text/xml")
				_, _ = w.Write([]byte(assumeRoleResponse))
			}))
			t.Cleanup(server.Close)
			bundlePath := filepath.Join(t.TempDir(), "ca.pem")
			bundle := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
			require.NoError(t, os.WriteFile(bundlePath, bundle, 0o600))
			t.Setenv("AWS_CA_BUNDLE", bundlePath)

			for _, endpointEnv := range []string{"AWS_ENDPOINT_URL_STS", "AWS_ENDPOINT_URL"} {
				t.Run(endpointEnv, func(t *testing.T) {
					t.Setenv("AWS_ENDPOINT_URL_STS", "")
					t.Setenv("AWS_ENDPOINT_URL", "")
					t.Setenv(endpointEnv, server.URL)

					creds, err := retrieveIAMCredentials(t.Context())
					require.NoError(t, err)
					require.Equal(t, "ROLEKEY", creds.AccessKeyID)
					require.Contains(t, <-signed, "Credential=BASEKEY/")
				})
			}
		})

		t.Run("invalid custom CA bundle", func(t *testing.T) {
			bundlePath := filepath.Join(t.TempDir(), "ca.pem")
			t.Setenv("AWS_CA_BUNDLE", bundlePath)
			_, err := retrieveIAMCredentials(t.Context())
			require.ErrorContains(t, err, "AWS_CA_BUNDLE file readability")

			require.NoError(t, os.WriteFile(bundlePath, []byte("not a certificate"), 0o600))
			_, err = retrieveIAMCredentials(t.Context())
			require.ErrorContains(t, err, "expected PEM certificates")
		})

		t.Run("shared config explicitly enabled", func(t *testing.T) {
			t.Setenv("AWS_SDK_LOAD_CONFIG", "true")
			_, err := retrieveIAMCredentials(t.Context())
			require.ErrorContains(t, err, "load AWS configuration")
		})
	})

	t.Run("assume role", func(t *testing.T) {
		signed := make(chan string, 1)
		stsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			signed <- r.Header.Get("Authorization")
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(assumeRoleResponse))
		}))
		t.Cleanup(stsServer.Close)
		t.Setenv("AWS_ENDPOINT_URL_STS", stsServer.URL)

		creds, err := retrieveIAMCredentials(t.Context())
		require.NoError(t, err)
		require.Equal(t, "ROLEKEY", creds.AccessKeyID)
		require.Equal(t, "role-token", creds.SessionToken)
		require.Contains(t, <-signed, "Credential=BASEKEY/")

		path := filepath.Join(t.TempDir(), "config")
		profile := "[profile vault]\nrole_arn = " + os.Getenv("AWS_ROLE_ARN") + "\ncredential_source = EcsContainer\n"
		require.NoError(t, os.WriteFile(path, []byte(profile), 0o600))
		t.Setenv("AWS_CONFIG_FILE", path)
		t.Setenv("AWS_PROFILE", "vault")
		t.Setenv("AWS_SDK_LOAD_CONFIG", "true")
		creds, err = retrieveIAMCredentials(t.Context())
		require.NoError(t, err)
		require.Equal(t, "ROLEKEY", creds.AccessKeyID)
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

	t.Run("environment web identity", func(t *testing.T) {
		tokenPath := filepath.Join(dir, "identity-token")
		require.NoError(t, os.WriteFile(tokenPath, []byte("fake-web-identity-token"), 0o600))
		t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", tokenPath)
		t.Setenv("AWS_STS_REGIONAL_ENDPOINTS", "legacy")
		actions := make(chan string, 4)
		stsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			action := r.FormValue("Action")
			actions <- action
			if action != "AssumeRoleWithWebIdentity" || r.FormValue("WebIdentityToken") != "fake-web-identity-token" {
				http.Error(w, "unexpected request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/xml")
			_, _ = w.Write([]byte(`<AssumeRoleWithWebIdentityResponse><AssumeRoleWithWebIdentityResult><Credentials><AccessKeyId>WEBKEY</AccessKeyId><SecretAccessKey>fake-web-key</SecretAccessKey><SessionToken>web-token</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials></AssumeRoleWithWebIdentityResult></AssumeRoleWithWebIdentityResponse>`))
		}))
		t.Cleanup(stsServer.Close)
		t.Setenv("AWS_ENDPOINT_URL_STS", stsServer.URL)

		t.Run("shared credentials take precedence", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "credentials")
			require.NoError(t, os.WriteFile(path, []byte("[selected]\naws_access_key_id = SHAREDKEY\naws_secret_access_key = fake-shared-key\n"), 0o600))
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", path)
			t.Setenv("AWS_PROFILE", "selected")
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "SHAREDKEY", creds.AccessKeyID)
			require.Empty(t, actions)

			t.Setenv("AWS_ACCESS_KEY_ID", "ENVKEY")
			t.Setenv("AWS_SECRET_ACCESS_KEY", "fake-env-key")
			creds, err = retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "ENVKEY", creds.AccessKeyID)
			require.Empty(t, actions)
		})

		t.Run("web identity succeeds", func(t *testing.T) {
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "WEBKEY", creds.AccessKeyID)
			require.Len(t, actions, 1)
			require.Equal(t, "AssumeRoleWithWebIdentity", <-actions)
		})

		t.Run("web identity with missing optional profile", func(t *testing.T) {
			t.Setenv("AWS_PROFILE", "missing")
			t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "WEBKEY", creds.AccessKeyID)
			require.Len(t, actions, 1)
			require.Equal(t, "AssumeRoleWithWebIdentity", <-actions)
		})

		t.Run("web identity from an AWS profile", func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config")
			profile := "[profile vault]\nrole_arn = " + os.Getenv("AWS_ROLE_ARN") + "\nweb_identity_token_file = " + tokenPath + "\n"
			require.NoError(t, os.WriteFile(path, []byte(profile), 0o600))
			t.Setenv("AWS_CONFIG_FILE", path)
			t.Setenv("AWS_PROFILE", "vault")
			t.Setenv("AWS_SDK_LOAD_CONFIG", "true")
			t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", "")
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "WEBKEY", creds.AccessKeyID)
			require.Len(t, actions, 1)
			require.Equal(t, "AssumeRoleWithWebIdentity", <-actions)
		})

		t.Run("failed web identity falls back to container credentials", func(t *testing.T) {
			rejectedActions := make(chan string, 4)
			rejected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				rejectedActions <- r.FormValue("Action")
				http.Error(w, "role rejected", http.StatusForbidden)
			}))
			t.Cleanup(rejected.Close)
			t.Setenv("AWS_ENDPOINT_URL_STS", rejected.URL)
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "BASEKEY", creds.AccessKeyID)
			require.Len(t, rejectedActions, 1)
			require.Equal(t, "AssumeRoleWithWebIdentity", <-rejectedActions)
		})

		t.Run("missing token and unavailable metadata", func(t *testing.T) {
			t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", filepath.Join(dir, "missing-token"))
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "http://192.0.2.1/credentials")
			_, err := retrieveIAMCredentials(t.Context())
			require.ErrorContains(t, err, "retrieve AWS metadata credentials")
			require.ErrorContains(t, err, "must use a loopback or ECS/EKS host")
			require.Empty(t, actions)
		})

		t.Run("missing role uses authenticated container metadata", func(t *testing.T) {
			authPath := filepath.Join(t.TempDir(), "container-auth")
			require.NoError(t, os.WriteFile(authPath, []byte("fake-container-token"), 0o600))
			t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", authPath)
			t.Setenv("AWS_ROLE_ARN", "")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "fake-container-token" {
					http.Error(w, "missing authorization", http.StatusUnauthorized)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"AccessKeyId":"CONTAINERKEY","SecretAccessKey":"fake-container-key"}`))
			}))
			t.Cleanup(server.Close)
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", server.URL)
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "CONTAINERKEY", creds.AccessKeyID)
			require.Empty(t, actions)
		})

		t.Run("missing token falls back to EC2 metadata", func(t *testing.T) {
			t.Setenv("AWS_WEB_IDENTITY_TOKEN_FILE", filepath.Join(dir, "missing-token"))
			t.Setenv("AWS_PROFILE", "missing")
			t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
			t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", "")
			t.Setenv("AWS_EC2_METADATA_DISABLED", "false")
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/latest/api/token":
					w.Header().Set("X-Aws-Ec2-Metadata-Token-Ttl-Seconds", "300")
					_, _ = w.Write([]byte("fake-imds-token"))
				case "/latest/meta-data/iam/security-credentials/":
					_, _ = w.Write([]byte("instance-role"))
				case "/latest/meta-data/iam/security-credentials/instance-role":
					_, _ = w.Write([]byte(`{"Code":"Success","AccessKeyId":"INSTANCEKEY","SecretAccessKey":"fake-instance-key","Token":"instance-token","Expiration":"2099-01-01T00:00:00Z"}`))
				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(server.Close)
			t.Setenv("AWS_EC2_METADATA_SERVICE_ENDPOINT", server.URL)
			creds, err := retrieveIAMCredentials(t.Context())
			require.NoError(t, err)
			require.Equal(t, "INSTANCEKEY", creds.AccessKeyID)
			require.Empty(t, actions)
		})
	})
}

type vaultIAMTestHTTPClient func(*http.Request) (*http.Response, error)

func (c vaultIAMTestHTTPClient) Do(req *http.Request) (*http.Response, error) { return c(req) }

func TestRetrieveVaultIAMContainerMetadata(t *testing.T) {
	t.Setenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE", "")
	for _, tt := range []struct {
		name, relativeURI, fullURI, wantURL, wantError string
	}{
		{name: "ECS relative URI takes precedence", relativeURI: "/v2/credentials/test", fullURI: "https://metadata.example.com", wantURL: "http://169.254.170.2/v2/credentials/test"},
		{name: "invalid relative URI", relativeURI: "v2/credentials/test", wantError: "expected a leading slash"},
		{name: "HTTPS endpoint", fullURI: "https://metadata.example.com/credentials", wantURL: "https://metadata.example.com/credentials"},
		{name: "unsupported scheme", fullURI: "file:///credentials", wantError: "invalid AWS container credentials endpoint"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := aws.Config{
				Retryer: func() aws.Retryer { return aws.NopRetryer{} },
				HTTPClient: vaultIAMTestHTTPClient(func(req *http.Request) (*http.Response, error) {
					require.NotEmpty(t, tt.wantURL, "unexpected metadata request")
					require.Equal(t, tt.wantURL, req.URL.String())
					require.Equal(t, "fake-container-token", req.Header.Get("Authorization"))
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"AccessKeyId":"CONTAINERKEY","SecretAccessKey":"fake-container-key"}`)),
					}, nil
				}),
			}
			creds, err := retrieveVaultIAMMetadata(t.Context(), cfg, config.EnvConfig{
				ContainerCredentialsEndpoint:     tt.fullURI,
				ContainerCredentialsRelativePath: tt.relativeURI,
				ContainerAuthorizationToken:      "fake-container-token",
			})
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "CONTAINERKEY", creds.AccessKeyID)
		})
	}
}

func TestVaultIAMContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	t.Run("web identity does not fall back", func(t *testing.T) {
		_, err := retrieveVaultIAMWebIdentity(ctx, aws.Config{}, config.EnvConfig{
			RoleARN:                  "arn:aws:iam::123456789012:role/vault",
			WebIdentityTokenFilePath: filepath.Join(t.TempDir(), "missing-token"),
		}, vaultIAMSTSResolver{})
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("container endpoint hostname lookup", func(t *testing.T) {
		// A canceled lookup must stop credential endpoint validation.
		err := validateVaultIAMContainerEndpoint(ctx, "http://metadata.invalid/credentials")
		require.ErrorContains(t, err, "resolve AWS container credentials host")
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestVaultIAMAssumeRoleEndpoint(t *testing.T) {
	for _, tt := range []struct {
		name, region, endpoint, host, signingRegion string
		legacy, fips, dualStack                     bool
	}{
		{name: "legacy", region: "us-west-2", host: "sts.amazonaws.com", signingRegion: "us-east-1", legacy: true},
		{name: "regional", region: "us-west-2", host: "sts.us-west-2.amazonaws.com", signingRegion: "us-west-2"},
		{name: "opt-in region", region: "af-south-1", host: "sts.af-south-1.amazonaws.com", signingRegion: "af-south-1", legacy: true},
		{name: "FIPS", region: "us-east-1", host: "sts-fips.us-east-1.amazonaws.com", signingRegion: "us-east-1", legacy: true, fips: true},
		{name: "dual-stack", region: "us-east-1", host: "sts.us-east-1.api.aws", signingRegion: "us-east-1", legacy: true, dualStack: true},
		{name: "custom", region: "us-west-2", endpoint: "https://sts.example.com", host: "sts.example.com", signingRegion: "us-west-2", legacy: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resolver := vaultIAMSTSResolver{legacy: tt.legacy}
			options := sts.Options{
				Region:      tt.region,
				Credentials: credentials.NewStaticCredentialsProvider("BASEKEY", "fake-base-key", ""),
				HTTPClient: vaultIAMTestHTTPClient(func(req *http.Request) (*http.Response, error) {
					require.Equal(t, tt.host, req.URL.Host)
					require.Contains(t, req.Header.Get("Authorization"), "/"+tt.signingRegion+"/sts/aws4_request")
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": {"text/xml"}},
						Body:       io.NopCloser(strings.NewReader(assumeRoleResponse)),
					}, nil
				}),
			}
			if tt.endpoint != "" {
				options.BaseEndpoint = aws.String(tt.endpoint)
			}
			if tt.fips {
				options.EndpointOptions.UseFIPSEndpoint = aws.FIPSEndpointStateEnabled
			}
			if tt.dualStack {
				options.EndpointOptions.UseDualStackEndpoint = aws.DualStackEndpointStateEnabled
			}
			client := sts.New(options, resolver.configure)
			_, err := client.AssumeRole(t.Context(), &sts.AssumeRoleInput{
				RoleArn:         aws.String("arn:aws:iam::123456789012:role/vault"),
				RoleSessionName: aws.String("vault-test"),
			})
			require.NoError(t, err)
		})
	}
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
		_, err = retrieveIAMCredentials(t.Context())
		require.ErrorContains(t, err, "invalid AWS STS endpoint mode")
		iam := IAMAuthentication{
			AWSAccessKeyID:     aws.String("FAKEKEY"),
			AWSSecretAccessKey: aws.String("fake-secret-key"),
		}
		_, err = iam.Token(t.Context(), nil)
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

	for _, envKey := range []string{"AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE"} {
		t.Run(envKey, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("AWS_CONFIG_FILE", filepath.Join(dir, "config"))
			t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
			t.Setenv("AWS_PROFILE", "redaction-test")
			t.Setenv("AWS_STS_REGIONAL_ENDPOINTS", "")
			t.Setenv("AWS_SDK_LOAD_CONFIG", "true")
			t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
			const secret = "fake-secret-that-must-not-appear"
			path := os.Getenv(envKey)
			require.NoError(t, os.WriteFile(path, []byte("[aws_session_token="+secret+"\n"), 0o600))

			_, err := signedIAMLoginData(t.Context(), aws.Credentials{}, "", "")
			require.ErrorContains(t, err, "load AWS shared profile")
			require.ErrorContains(t, err, "redaction-test")
			require.ErrorContains(t, err, path)
			require.NotContains(t, err.Error(), secret)
			_, err = retrieveIAMCredentials(t.Context())
			require.ErrorContains(t, err, "load AWS shared profile")
			require.NotContains(t, err.Error(), secret)

			if envKey == "AWS_SHARED_CREDENTIALS_FILE" {
				t.Setenv("AWS_SDK_LOAD_CONFIG", "false")
				_, err = retrieveIAMCredentials(t.Context())
				require.ErrorContains(t, err, "load AWS configuration")
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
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
