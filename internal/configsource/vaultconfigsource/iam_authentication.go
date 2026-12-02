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
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/ec2rolecreds"
	"github.com/aws/aws-sdk-go-v2/credentials/endpointcreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/hashicorp/vault/api"
	"go.uber.org/zap"
)

const vaultIAMSigningRegion = "us-east-1"

// IAMAuthentication holds the authentication options for AWS IAM. The options
// are the same as the vault CLI tool, see https://github.com/hashicorp/vault/blob/v1.1.0/builtin/credential/aws/cli.go#L148.
type IAMAuthentication struct {
	// AWSAccessKeyID is the AWS access key ID.
	AWSAccessKeyID *string `mapstructure:"aws_access_key_id"`
	// AWSSecretAccessKey is the AWS secret access key.
	AWSSecretAccessKey *string `mapstructure:"aws_secret_access_key"`
	// AWSSecurityToken is the AWS security token for temporary credentials.
	AWSSecurityToken *string `mapstructure:"aws_security_token"`
	// HeaderValue for the x-vault-aws-iam-server-id header in requests.
	HeaderValue *string `mapstructure:"header_value"`
	// Mount is the path where the AWS credential method is mounted. The default value is "aws".
	Mount *string `mapstructure:"mount"`
	// Role is the name of the Vault role to request a token against.
	Role *string `mapstructure:"role"`
}

// Token performs an AWS IAM login against the Vault server and returns the
// resulting client token.
func (iam *IAMAuthentication) Token(ctx context.Context, client *api.Client) (string, error) {
	mount := "aws"
	if iam.Mount != nil {
		mount = *iam.Mount
	}

	role := ""
	if iam.Role != nil {
		role = *iam.Role
	}

	headerValue := ""
	if iam.HeaderValue != nil {
		headerValue = *iam.HeaderValue
	}

	var accessKeyID, secretAccessKey, securityToken string
	if iam.AWSAccessKeyID != nil {
		accessKeyID = *iam.AWSAccessKeyID
	}
	if iam.AWSSecretAccessKey != nil {
		secretAccessKey = *iam.AWSSecretAccessKey
	}
	if iam.AWSSecurityToken != nil {
		securityToken = *iam.AWSSecurityToken
	}

	if (accessKeyID == "") != (secretAccessKey == "") {
		return "", errors.New("both AWS access key ID and secret access key are required for static credentials")
	}
	creds := aws.Credentials{
		AccessKeyID:     accessKeyID,
		SecretAccessKey: secretAccessKey,
		SessionToken:    securityToken,
	}
	if accessKeyID == "" {
		var err error
		creds, err = retrieveIAMCredentials(ctx)
		if err != nil {
			return "", err
		}
	}

	loginData, err := signedIAMLoginData(ctx, creds, headerValue, role)
	if err != nil {
		return "", err
	}
	secret, err := client.Logical().WriteWithContext(ctx, fmt.Sprintf("auth/%s/login", mount), loginData)
	if err != nil {
		return "", err
	}
	if secret == nil || secret.Auth == nil {
		return "", errors.New("empty response from credential provider")
	}

	return secret.Auth.ClientToken, nil
}

func retrieveIAMCredentials(ctx context.Context) (aws.Credentials, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithDefaultRegion(vaultIAMSigningRegion))
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("load AWS configuration: %w", err)
	}
	creds, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("retrieve AWS credentials: %w", err)
	}

	// Keep support for AWS_ROLE_ARN with instance or container credentials.
	// The SDK already handles role profiles and web identity in its default chain.
	roleARN := os.Getenv("AWS_ROLE_ARN")
	if roleARN == "" || (creds.Source != ec2rolecreds.ProviderName && creds.Source != endpointcreds.ProviderName) {
		return creds, nil
	}
	provider := stscreds.NewAssumeRoleProvider(sts.NewFromConfig(cfg), roleARN, func(opts *stscreds.AssumeRoleOptions) {
		opts.RoleSessionName = os.Getenv("AWS_ROLE_SESSION_NAME")
	})
	assumed, err := provider.Retrieve(ctx)
	if err != nil {
		zap.L().Warn("Could not assume AWS role for Vault login", zap.Error(err))
		return creds, nil
	}
	return assumed, nil
}

func signedIAMLoginData(ctx context.Context, creds aws.Credentials, headerValue, role string) (map[string]any, error) {
	const body = "Action=GetCallerIdentity&Version=2011-06-15"
	// Vault sends the signed request to STS. Prefer the historical global endpoint.
	endpoint := "https://sts.amazonaws.com/"
	if os.Getenv("AWS_STS_REGIONAL_ENDPOINTS") == "regional" {
		endpoint = "https://sts.us-east-1.amazonaws.com/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	if headerValue != "" {
		req.Header.Set("X-Vault-AWS-IAM-Server-ID", headerValue)
	}

	payloadHash := sha256.Sum256([]byte(body))
	if err = v4.NewSigner().SignHTTP(ctx, creds, req, hex.EncodeToString(payloadHash[:]), "sts", vaultIAMSigningRegion, time.Now()); err != nil {
		return nil, fmt.Errorf("sign STS request: %w", err)
	}
	headers, err := json.Marshal(req.Header)
	if err != nil {
		return nil, fmt.Errorf("encode signed STS request headers: %w", err)
	}
	return map[string]any{
		"role":                    role,
		"iam_http_request_method": req.Method,
		"iam_request_url":         base64.StdEncoding.EncodeToString([]byte(req.URL.String())),
		"iam_request_headers":     base64.StdEncoding.EncodeToString(headers),
		"iam_request_body":        base64.StdEncoding.EncodeToString([]byte(body)),
	}, nil
}
