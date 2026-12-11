# Collect logs on Linux

> **Scope:** This guide covers log collection via the [Linux installer script](linux-installer.md) only.

## Prerequisites

- A HEC token with write permissions to the target index. See <https://docs.splunk.com/Documentation/Splunk/latest/Data/UsetheHTTPEventCollector>.

## Install the Collector with log collection enabled

Pass your HEC token, endpoint URL, and target index to the installer. Log collection is enabled automatically when `--splunk-platform-url` is provided:

```sh
curl -sSL https://dl.observability.splunkcloud.com/splunk-otel-collector.sh > /tmp/splunk-otel-collector.sh;
sudo sh /tmp/splunk-otel-collector.sh --splunk-platform-token "<your-hec-token>" \
  --splunk-platform-url   "https://<your-splunk-host>:8088/services/collector" \
  --splunk-platform-logs-index "<your-index>"
```

For new Platform-only installs, manage the Collector with the OpAMP Supervisor by including `--with-supervisor` and the
bearer token used by Splunk Platform agent management. This token is separate from the HEC token. The installer stores
the token, and the launcher derives the OpAMP endpoint from the Platform URL using its scheme, the same host on port
`8089`, and the path `/services/tenant/agent-management/v2/opamp/otel`. HTTPS is recommended because the OpAMP bearer
token is sent with this connection:

```sh
sudo sh /tmp/splunk-otel-collector.sh --splunk-platform-token "<your-hec-token>" \
  --splunk-platform-url "https://<your-splunk-host>:8088/services/collector" \
  --splunk-platform-logs-index "<your-index>" \
  --with-supervisor \
  --splunk-platform-opamp-token "<your-opamp-bearer-token>"
```

TLS certificate verification is enabled by default. Prefer installing the certificate authority (CA) that issued the
OpAMP server certificate into the host's trusted CA store, and ensure the certificate is valid for the agent-management
hostname.

After upgrading an existing Platform-only installation to a Collector version that includes the OpAMP Supervisor,
enable it without reinstalling the Collector. Add these lines to `/etc/otel/collector/splunk-otel-collector.conf`,
using your agent-management bearer token:

```ini
SPLUNK_OPAMP_SUPERVISOR_ENABLED=true
SPLUNK_PLATFORM_OPAMP_TOKEN=<your-opamp-bearer-token>
```

The existing `SPLUNK_PLATFORM_URL` value supplies the scheme and host for the OpAMP endpoint. When using HTTPS, configure
the host to trust the issuing CA before enabling the Supervisor. Then restart the service:

```sh
sudo systemctl restart splunk-otel-collector
```

When Observability Cloud is also configured, Supervisor uses the Observability endpoint and access token by default;
pass `--splunk-platform-opamp-token` to select Platform agent management.

To also send metrics and traces to Splunk Observability Cloud at the same time, include your O11y access token and realm:

```sh
curl -sSL https://dl.observability.splunkcloud.com/splunk-otel-collector.sh > /tmp/splunk-otel-collector.sh;
sudo sh /tmp/splunk-otel-collector.sh --realm <realm> \
  --splunk-platform-token "<your-hec-token>" \
  --splunk-platform-url   "https://<your-splunk-host>:8088/services/collector" \
  --splunk-platform-logs-index "<your-index>" \
  -- YOUR_O11Y_ACCESS_TOKEN
```

## Installer options

| **Option**                             | **Description**                                                                                                                                                                                       |
|----------------------------------------|-------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| `--splunk-platform-token <token>`      | Required. HEC token for authenticating to the HEC endpoint.                                                                                                                                           |
| `--splunk-platform-url <url>`          | Required. HEC endpoint URL, e.g. `https://splunk.example.com:8088/services/collector`.                                                                                                                |
| `--splunk-platform-logs-index <index>` | Recommended. Index to send logs to. If omitted, logs are routed to the default index configured on the HEC token. If no default index is configured on the token, events are silently dropped.        |
| `--with-supervisor`                    | Manage the Collector with the OpAMP Supervisor. For Platform-only installs, use with `--splunk-platform-opamp-token`.                                                                                 |
| `--splunk-platform-opamp-token <token>` | Bearer token for Splunk Platform agent management. Separate from the HEC token; required with `--with-supervisor` for a new Platform-only setup. For existing installs, set `SPLUNK_PLATFORM_OPAMP_TOKEN` in the service environment. |

> **Note:** If you omit `--splunk-platform-logs-index`, the `SPLUNK_PLATFORM_LOGS_INDEX` environment variable is not set in the collector's env file. The collector then resolves the index to an empty string and omits it from the HEC payload, leaving Splunk to route events to the HEC token's default index. If the token has no default index configured, events are rejected silently with no error visible in the collector logs. To avoid data loss, always specify `--splunk-platform-logs-index` or ensure the HEC token has a default index set in Splunk.

## What gets collected

By default, the Collector tails files under `/var/log` matching common log patterns (`*.log`, `*log`, `*auth*`, `*secure*`, `*messages*`, and others). This mirrors the behavior of the Splunk Add-on for Unix and Linux.

The full configuration is installed at `/etc/otel/collector/splunk_logs_config_linux.yaml`. For the full list of included paths and all available receivers, see the [default configuration](https://github.com/signalfx/splunk-otel-collector/blob/main/pkg/otelcol/config/collector/splunk_logs_config_linux.yaml).

Additional receivers are defined in the config but disabled by default:

| **Receiver**                                                | **Description**                                                      |
|-------------------------------------------------------------|----------------------------------------------------------------------|
| `file_log/etc`                                              | Config files under `/etc` — one-time read on each collector start    |
| `file_log/bash_history`                                     | Bash history files                                                   |
| `journald`                                                  | Systemd journal — requires group membership (see below)              |
| `file_log/nginx-access`, `file_log/mysql-error`, and others | Application-specific log files — **experimental**, subject to change |

## Enable or disable receivers

Edit `/etc/otel/collector/splunk_logs_config_linux.yaml` and uncomment receivers in the `service.pipelines.logs/hec.receivers` section:

```yaml
service:
  pipelines:
    logs/hec:
      receivers:
        - file_log/varlog       # enabled by default
        #- file_log/etc         # uncomment to enable
        #- file_log/bash_history # uncomment to enable
        #- journald             # uncomment to enable
        #- file_log/nginx-access
        #- file_log/mysql-error
        # ... (see full list in the config file)
```

After editing, restart the service:

```sh
sudo systemctl restart splunk-otel-collector
```

### Enable journald

The `journald` receiver requires the `splunk-otel-collector` user to be in the `systemd-journal` group. Without this, the receiver starts without error but produces no data:

```sh
sudo usermod -aG systemd-journal splunk-otel-collector
sudo systemctl restart splunk-otel-collector
```

## Add additional log files

Every `file_log` receiver has an `include` list of glob patterns. To collect logs from a custom application, add its path to the `file_log/varlog` receiver:

```yaml
file_log/varlog:
  include:
    - /var/log/*.log
    - /var/log/*log
    # ... existing patterns ...
    - /opt/myapp/logs/*.log   # add your path here
```

To exclude specific files within a matched pattern:

```yaml
file_log/varlog:
  include:
    - /var/log/*.log
  exclude:
    - /var/log/noisy-app.log
```

See the [filelog receiver documentation](https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/receiver/filelogreceiver) for the full glob syntax and all available options.

## Sourcetype assignment

The collector assigns sourcetypes to log events in two stages:

**1. Filename-based default (filelog receiver operators)**

Each log line is tagged with a sourcetype derived from the filename stem which is Splunk's default behavior when ingesting data in a traditional way. For example, `/var/log/example.log` gets sourcetype `example`, `/var/log/syslog` gets `syslog`.

**2. Path-based overrides (`transform/nix_sourcetype` processor)**

After the filename fallback, the `transform/nix_sourcetype` processor overrides the sourcetype for well-known paths to match the sourcetypes used by the [Splunk Add-on for Unix and Linux](https://splunkbase.splunk.com/app/833) and Splunk's default `props.conf` FILE MATCH CONDITIONS. Examples:

| Source path                      | Sourcetype      |
|----------------------------------|-----------------|
| `.../var/log/secure`             | `linux_secure`  |
| `.../var/log/auth.log`           | `syslog`        |
| `.../var/log/audit/audit.log`    | `linux_audit`   |
| `.../var/log/boot.log`           | `linux_bootlog` |
| `.../var/log/dmesg`              | `dmesg`         |
| `.../var/log/messages`           | `syslog`        |
| `.../var/log/syslog`             | `syslog`        |
| `.../var/log/cups/access_log`    | `cups_access`   |
| `.../var/log/cups/error_log`     | `cups_error`    |
| `.../var/log/sa/sar*`            | `sar`           |
| `.../var/log/rpmpkgs`            | `rpmpkgs`       |
| `*.conf`, `*.cfg`, `*.ini`, etc. | `config_file`   |
| `/etc/passwd*`, `/etc/shadow*`   | `ignored_type`  |

Path patterns support log-rotation suffixes (e.g. `secure.1`, `secure.2`). For the full list of mappings, see the `transform/nix_sourcetype` processor in the [default configuration](https://github.com/signalfx/splunk-otel-collector/blob/main/pkg/otelcol/config/collector/splunk_logs_config_linux.yaml).

> **Note:** The sourcetype mappings mirror the full scope of Splunk's `props.conf` FILE MATCH CONDITIONS from the Splunk Add-on for Unix and Linux — which is broader than what the TA monitors by default. Paths like `/var/log/audit/audit.log` or `/var/log/cups/access_log` are not collected by default but will be assigned the correct sourcetype automatically if you add them to the `file_log/varlog` include list.

> **Note:** This is not a direct replacement for the Splunk Add-on for Unix and Linux. Path-based sourcetype mappings cover the most common cases, but content-based detection, scripted inputs, and additional field extractions from the TA are not implemented. Validate sourcetype assignments if migrating from the TA.

## Verify log ingestion

To see all sourcetypes currently being ingested:

```
index="<your-index>" | stats count by sourcetype
```

To search for a specific well-known sourcetype:

```
index="<your-index>" sourcetype=linux_secure
```

To view the Collector's own logs:

```sh
sudo journalctl -u splunk-otel-collector -f
```

## Troubleshooting

For help diagnosing common log collection issues, see the [Troubleshoot log collection](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/troubleshooting/troubleshoot-log-collection) guide.
