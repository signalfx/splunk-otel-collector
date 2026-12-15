# CyberArk Config Source

| Status | |
| --- | --- |
| Stability | Alpha |
| Distributions | [Splunk OpenTelemetry Collector](https://github.com/signalfx/splunk-otel-collector) |

Use the `cyberark` config source to resolve CyberArk account properties when the
Collector loads its configuration. One retrieval supplies all references to the
same named source, so the username and password come from the same account
even when CyberArk switches an active dual account.

## Configuration

Use `retrieval_mode: cp` (the default) with a local CyberArk Credential Provider
and its `CLIPasswordSDK` executable. Use `retrieval_mode: ccp` to connect to an
HTTPS Central Credential Provider Accounts endpoint. A single Collector
configuration can use both modes.

```yaml
config_sources:
  cyberark/local:
    app_id: collector-app
    safe: CollectorDev
    object: local-sql-monitor
    binary_path: /opt/CARKaim/sdk/CLIPasswordSDK

  cyberark/central:
    retrieval_mode: ccp
    app_id: collector-app
    query: Safe=CollectorDev;Address=sql-dev.example.com;VirtualUsername=otel-monitoring
    reason: Collect SQL Server metrics
    auto_refresh: true
    poll_interval: 1m
    timeout: 35s
    ccp:
      endpoint: https://ccp.example.com/AIMWebService/api/Accounts
      tls:
        ca_file: /etc/otel/ccp/ca.pem
        cert_file: /etc/otel/ccp/client.pem
        key_file: /etc/otel/ccp/client-key.pem
```

Use a fixed lookup with `safe` and `object`, or set `query`. Both require an
authorized `app_id`. A query needs a `Safe` and an account identifier such as
`Object`, `UserName`, or `VirtualUsername`. Keep the fixed lookup fields out of
a query-based instance. Set `folder` for a fixed lookup on PAM Self-Hosted only
when the account is stored in a specific folder. An optional `reason` is sent
for CyberArk auditing. `timeout` limits each invocation or HTTP attempt.

The Collector checks the syntax it uses to build requests. In a fixed lookup,
a semicolon would split a CP query into separate terms. Fixed fields and query
values reject control characters. CyberArk validates the account property names
and values for the target deployment.

Verify exact query matching and account uniqueness on the CyberArk versions
you run, especially for queries without `Object`. A warm CP cache and CCP can
handle an ambiguous query differently. [CP query rules](https://raw.githubusercontent.com/cyberark/Idira-Partner-Integration-Docs/main/docs/secrets-management/credential-provider/development-guide.md)

For CCP, the default `ccp.request_method` is `post`. Set it to `get` if the server
supports only GET. GET includes account identifiers and audit reason in the URL,
so prefer POST on deployments that support it. CCP verifies the server
certificate against the system roots or the configured CA. Supply a client
certificate and key if the CCP application requires them. If using
`ccp.tls.reload_interval` with certificate and key files, each request starts
a new TLS handshake so the client can pick up the new certificate. Reload the
Collector when changing its configuration or CA trust. [CCP development guide](https://raw.githubusercontent.com/cyberark/Idira-Partner-Integration-Docs/main/docs/secrets-management/central-credential-provider/development-guide.md)

## Using the config source

Available selectors are `Password`, `UserName`, `Address`, `Database`, `Port`,
`Name`, `Safe`, and `Folder`. The empty selector is an alias for `Password`.
Properties other than the password depend on what CyberArk returns for the
account. Config resolution fails if it references a property that is absent.

For a receiver that accepts a username and password, set the corresponding
fields to `${cyberark/central:UserName}` and `${cyberark/central:Password}`.
Use an account provisioned for that receiver and transport.

## Credential refresh

CyberArk changes the password according to its policy or by an authorized
operator's request. The Collector retrieves credentials. With `auto_refresh`
off, the default, a new config load or process restart fetches the current
credential.

With `auto_refresh: true`, both modes poll at `poll_interval`, which defaults to
one minute. A valid response triggers a reload only if a referenced value
changed and all referenced properties are available. During rotation or a
retrieval failure, the Collector keeps the running config, writes an error log
with the retry delay, and tries again. It sends no watch event for that failure.
The Collector writes these messages to its configured service logger. Messages
include the retry category and may include a recognized vendor error code or
HTTP status. Credential fields and raw provider responses are omitted.

A reload resolves config sources again. If a fresh retrieval fails during the
reload, a full Collector reload can still fail after the old service stops.
A revoked password can also disrupt new receiver connections while waiting
for a valid response. Factor CyberArk cache convergence and reload time into
dual-account rollover windows.

The CP CLI uses delimited output. A value containing its `@#@` separator can
be unrepresentable, in which case the adapter rejects an invalid field count.

## Run without CyberArk

Run these commands from the repository root.

```sh
GOTOOLCHAIN=go1.26.12 go test ./internal/confmapprovider/configsource \
  -run '^TestCyberArkMockRotationAndRecovery$' -count=1 -v
GOTOOLCHAIN=go1.26.12 go test ./internal/configsource/cyberarkconfigsource \
  -run '^TestCCPRetrievePOSTWithClientCertificate$' -count=1 -v
```

The first test runs the real Collector config resolver against a temporary CP
SDK script on Unix and a loopback HTTPS CCP server. Each mock starts with a
valid credential, then simulates a provider outage, a password change in
progress, and a response missing the referenced username. Each failure logs
and retries. Only the final valid response triggers a reload. The test also
checks that a password containing a provider reference is kept verbatim.
The second test verifies the CCP request with mutual TLS.
