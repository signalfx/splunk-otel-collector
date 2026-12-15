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
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/ec2rolecreds"
	"github.com/aws/aws-sdk-go-v2/credentials/endpointcreds"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/feature/ec2/imds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	smithyendpoints "github.com/aws/smithy-go/endpoints"
	"github.com/hashicorp/vault/api"
	"go.uber.org/zap"
	"gopkg.in/ini.v1"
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

	accessKeyID := aws.ToString(iam.AWSAccessKeyID)
	secretAccessKey := aws.ToString(iam.AWSSecretAccessKey)
	if (accessKeyID == "") != (secretAccessKey == "") {
		return "", errors.New("both AWS access key ID and secret access key are required for static credentials")
	}
	creds := aws.Credentials{
		AccessKeyID:     accessKeyID,
		SecretAccessKey: secretAccessKey,
		SessionToken:    aws.ToString(iam.AWSSecurityToken),
	}
	if accessKeyID == "" {
		var err error
		creds, err = retrieveIAMCredentials(ctx)
		if err != nil {
			return "", err
		}
	}

	loginData, err := signedIAMLoginData(ctx, creds, aws.ToString(iam.HeaderValue), aws.ToString(iam.Role))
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

// retrieveIAMCredentials preserves the legacy credential order. AWS_SDK_LOAD_CONFIG
// opts in to the AWS config file independently of the shared credentials file.
// The legacy credentials file profile comes from AWS_PROFILE or defaults to "default".
// Static keys from the credentials file take precedence over an environment web identity token.
func retrieveIAMCredentials(ctx context.Context) (aws.Credentials, error) {
	settings, err := loadVaultIAMSTSSharedSettings()
	if err != nil {
		return aws.Credentials{}, err
	}
	legacy, err := vaultIAMLegacySTS(settings.mode)
	if err != nil {
		return aws.Credentials{}, err
	}
	resolver := vaultIAMSTSResolver{legacy: legacy}
	env, err := config.NewEnvConfig()
	if err != nil {
		return aws.Credentials{}, errLoadAWSConfig
	}

	loadOptions := []func(*config.LoadOptions) error{
		config.WithDefaultRegion(vaultIAMSigningRegion),
		config.WithAssumeRoleCredentialOptions(func(opts *stscreds.AssumeRoleOptions) {
			if client, ok := opts.Client.(*sts.Client); ok {
				opts.Client = sts.New(client.Options(), resolver.configure)
			}
		}),
		config.WithWebIdentityRoleCredentialOptions(func(opts *stscreds.WebIdentityRoleOptions) {
			if client, ok := opts.Client.(*sts.Client); ok {
				opts.Client = sts.New(client.Options(), resolver.configure)
			}
		}),
	}
	loadSharedConfig := vaultIAMUsesSharedConfig()
	legacyProfile := cmp.Or(os.Getenv("AWS_PROFILE"), config.DefaultSharedConfigProfile)
	profile := env.SharedConfigProfile
	if !loadSharedConfig {
		loadOptions = append(loadOptions, config.WithSharedConfigFiles([]string{}))
		if profile != "" && profile != legacyProfile && !env.Credentials.HasKeys() {
			profile = legacyProfile
			loadOptions = append(loadOptions, config.WithSharedConfigProfile(profile))
		}
	}
	useEnvWebIdentity := !env.Credentials.HasKeys() && env.WebIdentityTokenFilePath != ""
	if useEnvWebIdentity {
		shared, sharedErr := config.LoadSharedConfigProfile(ctx, legacyProfile, func(opts *config.LoadSharedConfigOptions) {
			opts.ConfigFiles = []string{}
			opts.CredentialsFiles = []string{cmp.Or(env.SharedCredentialsFile, config.DefaultSharedCredentialsFilename())}
		})
		if sharedErr == nil && shared.Credentials.HasKeys() {
			return shared.Credentials, nil
		}
		// Load transport and region settings, then run the web identity and
		// metadata providers in order. The default chain stops at web identity.
		loadOptions = append(loadOptions, config.WithCredentialsProvider(aws.AnonymousCredentials{}))
	}

	cfg, err := config.LoadDefaultConfig(ctx, loadOptions...)
	if err != nil {
		var missingProfile config.SharedConfigProfileNotExistError
		if loadSharedConfig || !errors.As(err, &missingProfile) || missingProfile.Profile != profile {
			return aws.Credentials{}, errLoadAWSConfig
		}
		// The SDK can also report a missing profile for an invalid INI section.
		credentialsPath := cmp.Or(env.SharedCredentialsFile, config.DefaultSharedCredentialsFilename())
		if _, profileErr := readVaultIAMSTSSharedSettings(credentialsPath); profileErr != nil {
			return aws.Credentials{}, errLoadAWSConfig
		}
		if env.Credentials.HasKeys() {
			return env.Credentials, nil
		}

		cfg, err = vaultIAMConfigWithoutProfile(env)
		if err != nil {
			return aws.Credentials{}, err
		}
		if !useEnvWebIdentity {
			metadataConfig := cfg
			cfg.Credentials = aws.NewCredentialsCache(aws.CredentialsProviderFunc(func(ctx context.Context) (aws.Credentials, error) {
				return retrieveVaultIAMMetadata(ctx, metadataConfig, env)
			}))
		}
	}
	if useEnvWebIdentity {
		return retrieveVaultIAMWebIdentity(ctx, cfg, env, resolver)
	}
	creds, err := cfg.Credentials.Retrieve(ctx)
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("retrieve AWS credentials: %w", err)
	}

	// Keep support for AWS_ROLE_ARN with instance or container credentials.
	// The SDK already handles role profiles and web identity in its default chain.
	roleARN := env.RoleARN
	if roleARN == "" || (creds.Source != ec2rolecreds.ProviderName && creds.Source != endpointcreds.ProviderName) {
		return creds, nil
	}
	provider := stscreds.NewAssumeRoleProvider(sts.NewFromConfig(cfg, resolver.configure), roleARN, func(opts *stscreds.AssumeRoleOptions) {
		opts.RoleSessionName = env.RoleSessionName
	})
	assumed, err := provider.Retrieve(ctx)
	if err != nil {
		zap.L().Warn("Could not assume AWS role for Vault login", zap.Error(err))
		return creds, nil
	}
	return assumed, nil
}

// The SDK can include raw shared configuration values in load errors.
var errLoadAWSConfig = errors.New("load AWS configuration: check AWS environment variables and shared profile settings")

// An absent optional profile should leave the SDK clients with their environment settings.
func vaultIAMConfigWithoutProfile(env config.EnvConfig) (aws.Config, error) {
	cfg := aws.Config{
		Region:                     cmp.Or(env.Region, vaultIAMSigningRegion),
		ConfigSources:              []any{env},
		DefaultsMode:               env.DefaultsMode,
		RetryMaxAttempts:           env.RetryMaxAttempts,
		RetryMode:                  env.RetryMode,
		AppID:                      env.AppID,
		DisableClockSkewCorrection: aws.ToBool(env.DisableClockSkewCorrection),
		AuthSchemePreference:       env.AuthSchemePreference,
	}
	if env.BaseEndpoint != "" && !aws.ToBool(env.IgnoreConfiguredEndpoints) {
		cfg.BaseEndpoint = aws.String(env.BaseEndpoint)
	}
	if env.CustomCABundle != "" {
		bundle, err := os.ReadFile(env.CustomCABundle)
		if err != nil {
			return aws.Config{}, errors.New("load AWS custom CA bundle: check AWS_CA_BUNDLE file readability")
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(bundle) {
			return aws.Config{}, errors.New("load AWS custom CA bundle: expected PEM certificates in AWS_CA_BUNDLE")
		}
		cfg.HTTPClient = awshttp.NewBuildableClient().WithTransportOptions(func(transport *http.Transport) {
			transport.TLSClientConfig = cmp.Or(transport.TLSClientConfig, &tls.Config{MinVersion: tls.VersionTLS12})
			transport.TLSClientConfig.RootCAs = roots
		})
	}
	return cfg, nil
}

func retrieveVaultIAMWebIdentity(ctx context.Context, cfg aws.Config, env config.EnvConfig, resolver vaultIAMSTSResolver) (aws.Credentials, error) {
	if env.RoleARN != "" {
		provider := stscreds.NewWebIdentityRoleProvider(sts.NewFromConfig(cfg, resolver.configure), env.RoleARN,
			stscreds.IdentityTokenFile(env.WebIdentityTokenFilePath), func(opts *stscreds.WebIdentityRoleOptions) {
				opts.RoleSessionName = env.RoleSessionName
			})
		creds, err := provider.Retrieve(ctx)
		if err == nil {
			return creds, nil
		}
		if ctx.Err() != nil {
			return aws.Credentials{}, ctx.Err()
		}
		zap.L().Warn("Could not assume AWS role with web identity for Vault login, trying AWS metadata credentials")
	}
	// The environment role was for web identity only. Fall back directly to
	// metadata credentials without attempting a second, ordinary AssumeRole.
	creds, err := retrieveVaultIAMMetadata(ctx, cfg, env)
	if err != nil {
		return aws.Credentials{}, fmt.Errorf("retrieve AWS metadata credentials: %w", err)
	}
	return creds, nil
}

func retrieveVaultIAMMetadata(ctx context.Context, cfg aws.Config, env config.EnvConfig) (aws.Credentials, error) {
	endpoint := env.ContainerCredentialsEndpoint
	if path := env.ContainerCredentialsRelativePath; path != "" {
		if !strings.HasPrefix(path, "/") {
			return aws.Credentials{}, errors.New("invalid AWS container credentials relative URI: expected a leading slash")
		}
		endpoint = "http://169.254.170.2" + path
	}
	if endpoint == "" {
		return ec2rolecreds.New(func(opts *ec2rolecreds.Options) {
			opts.Client = imds.NewFromConfig(cfg)
		}).Retrieve(ctx)
	}
	if err := validateVaultIAMContainerEndpoint(ctx, endpoint); err != nil {
		return aws.Credentials{}, err
	}
	return endpointcreds.New(endpoint, func(opts *endpointcreds.Options) {
		opts.HTTPClient = cfg.HTTPClient
		opts.AuthorizationToken = env.ContainerAuthorizationToken
		if path := os.Getenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE"); path != "" {
			opts.AuthorizationTokenProvider = endpointcreds.TokenProviderFunc(func() (string, error) {
				token, err := os.ReadFile(path)
				return string(token), err
			})
		}
		if cfg.Retryer != nil {
			opts.Retryer = cfg.Retryer()
		}
	}).Retrieve(ctx)
}

func validateVaultIAMContainerEndpoint(ctx context.Context, endpoint string) error {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("invalid AWS container credentials endpoint")
	}
	if u.Scheme == "https" {
		return nil
	}
	// Match the SDK's plaintext endpoint restrictions for ECS and EKS.
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil {
		return fmt.Errorf("resolve AWS container credentials host: %w", err)
	}
	for _, ip := range ips {
		ip = ip.Unmap()
		if !ip.IsLoopback() && ip.String() != "169.254.170.2" && ip.String() != "169.254.170.23" && ip.String() != "fd00:ec2::23" {
			return errors.New("plaintext AWS container credentials endpoints must use a loopback or ECS/EKS host")
		}
	}
	return nil
}

func signedIAMLoginData(ctx context.Context, creds aws.Credentials, headerValue, role string) (map[string]any, error) {
	const body = "Action=GetCallerIdentity&Version=2011-06-15"
	host, err := vaultIAMSTSHost(ctx)
	if err != nil {
		return nil, err
	}
	req := &http.Request{
		Method:        http.MethodPost,
		URL:           &url.URL{Scheme: "https", Host: host, Path: "/"},
		Header:        make(http.Header),
		ContentLength: int64(len(body)),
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
	return map[string]any{
		"role":                    role,
		"iam_http_request_method": req.Method,
		"iam_request_url":         base64.StdEncoding.EncodeToString([]byte(req.URL.String())),
		"iam_request_headers":     base64.StdEncoding.EncodeToString(headers),
		"iam_request_body":        base64.StdEncoding.EncodeToString([]byte(body)),
	}, err
}

func vaultIAMSTSHost(ctx context.Context) (string, error) {
	settings, err := loadVaultIAMSTSSharedSettings()
	if err != nil {
		return "", err
	}
	legacy, err := vaultIAMLegacySTS(settings.mode)
	if err != nil {
		return "", err
	}

	fips, err := vaultIAMSTSEndpointFlag("AWS_USE_FIPS_ENDPOINT", settings.fips)
	if err != nil {
		return "", err
	}
	dualStack, err := vaultIAMSTSEndpointFlag("AWS_USE_DUALSTACK_ENDPOINT", settings.dualStack)
	if err != nil {
		return "", err
	}

	endpoint, err := (vaultIAMSTSResolver{legacy: legacy}).ResolveEndpoint(ctx, sts.EndpointParameters{
		Region:       aws.String(vaultIAMSigningRegion),
		UseFIPS:      aws.Bool(fips),
		UseDualStack: aws.Bool(dualStack),
	})
	return endpoint.URI.Host, err
}

func vaultIAMLegacySTS(profileMode string) (bool, error) {
	switch strings.ToLower(cmp.Or(os.Getenv("AWS_STS_REGIONAL_ENDPOINTS"), profileMode)) {
	case "", "legacy":
		return true, nil
	case "regional":
		return false, nil
	default:
		return false, errors.New("invalid AWS STS endpoint mode: expected legacy or regional")
	}
}

type vaultIAMSTSResolver struct{ legacy bool }

func (r vaultIAMSTSResolver) configure(opts *sts.Options) {
	opts.EndpointResolverV2 = r
}

func (r vaultIAMSTSResolver) ResolveEndpoint(ctx context.Context, params sts.EndpointParameters) (smithyendpoints.Endpoint, error) {
	params.UseGlobalEndpoint = aws.Bool(r.legacy && params.Endpoint == nil && !aws.ToBool(params.UseFIPS) && !aws.ToBool(params.UseDualStack))
	return sts.NewDefaultEndpointResolverV2().ResolveEndpoint(ctx, params)
}

func vaultIAMSTSEndpointFlag(envKey, profileValue string) (bool, error) {
	value := strings.ToLower(cmp.Or(os.Getenv(envKey), profileValue, "false"))
	switch value {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("invalid %s setting: expected true or false", envKey)
	}
}

type vaultIAMSTSSharedSettings struct {
	mode      string
	fips      string
	dualStack string
}

// The AWS SDK v2 no longer reads sts_regional_endpoints. Read the endpoint
// settings together so they all use the same profile and file precedence.
func loadVaultIAMSTSSharedSettings() (vaultIAMSTSSharedSettings, error) {
	if !vaultIAMUsesSharedConfig() {
		return vaultIAMSTSSharedSettings{}, nil
	}
	return readVaultIAMSTSSharedSettings(
		cmp.Or(os.Getenv("AWS_CONFIG_FILE"), config.DefaultSharedConfigFilename()),
		cmp.Or(os.Getenv("AWS_SHARED_CREDENTIALS_FILE"), config.DefaultSharedCredentialsFilename()),
	)
}

func readVaultIAMSTSSharedSettings(paths ...string) (vaultIAMSTSSharedSettings, error) {
	var settings vaultIAMSTSSharedSettings
	profile := cmp.Or(os.Getenv("AWS_PROFILE"), os.Getenv("AWS_DEFAULT_PROFILE"), config.DefaultSharedConfigProfile)
	for _, path := range paths {
		file, err := ini.LoadSources(ini.LoadOptions{Loose: true, AllowNestedValues: true}, path)
		if err != nil {
			// INI parse errors can include lines containing keys or tokens.
			return vaultIAMSTSSharedSettings{}, fmt.Errorf("load AWS shared profile %q from %s: check file readability and INI syntax", profile, path)
		}
		section, err := file.GetSection(profile)
		if err != nil {
			section = file.Section("profile " + profile)
		}
		values := section.KeysHash()
		settings.mode = cmp.Or(values["sts_regional_endpoints"], settings.mode)
		settings.fips = cmp.Or(values["use_fips_endpoint"], settings.fips)
		settings.dualStack = cmp.Or(values["use_dualstack_endpoint"], settings.dualStack)
	}
	return settings, nil
}

func vaultIAMUsesSharedConfig() bool {
	loadSharedConfig, _ := strconv.ParseBool(os.Getenv("AWS_SDK_LOAD_CONFIG"))
	return loadSharedConfig
}
