# Changelog

## Unreleased

## ansible-v1.4.0

### 💡 Enhancements 💡

- Add host log collection to Splunk Platform with `splunk_platform_token`,
  `splunk_platform_url`, and optional `splunk_platform_logs_index` role variables.
  Support Platform-only installs and merge the agent config when an Observability
  access token is also supplied. Platform log collection requires Collector
  package version `v0.154.0` or later, which includes the Platform log config files.
  On Windows, the settings are applied by MSI during installation or upgrade;
  rerunning the role with the same version does not reconfigure an existing install.
  Upgrade `splunk_otel_collector_version`, or uninstall and reinstall the same
  version, to apply changed settings.

## ansible-v1.3.0

### 🛑 Breaking changes 🛑

- Linux auto-instrumentation now uses the official OpenTelemetry Injector for package versions newer than `0.159.0` (or `latest`). The role manages `/etc/opentelemetry/injector/` and `libotelinject.so`, removes the legacy `/etc/splunk/zeroconfig/` configuration during upgrades, and continues to support the legacy layout for package versions through `0.159.0`. .NET auto-instrumentation is also supported on arm64 for newer package versions.

  Existing values are not migrated automatically. Before upgrading, copy custom `OTEL_*` and `SPLUNK_*` values from `/etc/splunk/zeroconfig/{java,node,dotnet}.conf` to `/etc/opentelemetry/injector/default_env.conf`; variables with other prefixes, including `JAVA_TOOL_OPTIONS`, `NODE_OPTIONS`, `CORECLR_*`, and `DOTNET_*`, are ignored. The shared `default_env.conf` applies to all runtimes, while runtime- or service-specific values must be configured in the relevant application or service environment. When a variable is set in both places, the value from `default_env.conf` takes precedence, preserving the injector's behavior. The `/etc/ld.so.preload` entry changes from `/usr/lib/splunk-instrumentation/libsplunk.so` to `/usr/lib/splunk-instrumentation/libotelinject.so`, and legacy configuration files are removed during the upgrade. Restart instrumented applications or services, or reboot, after updating the preload entry or configuration.

## ansible-v1.2.0

### 💡 Enhancements 💡

- Recursively set the ownership of collector config (`/etc/otel/collector`) and state (`/var/lib/otelcol`) directories to the configured service user and group on Linux.

## ansible-v1.1.0

### 🛑 Breaking changes 🛑

- The default Windows MSI artifact download URL has been updated:
  - `https://dl.signalfx.com` → `https://dl.observability.splunkcloud.com`
  
  To keep using the legacy `dl.signalfx.com` download URL:
  
  Ansible:
  ```yaml
  win_base_url: "https://dl.signalfx.com"
  ```

- Default API and ingest endpoint URLs now use `*.observability.splunkcloud.com` instead of `*.signalfx.com`:
  - `splunk_api_url`: `https://api.<realm>.signalfx.com` → `https://api.<realm>.observability.splunkcloud.com`
  - `splunk_ingest_url`: `https://ingest.<realm>.signalfx.com` → `https://ingest.<realm>.observability.splunkcloud.com`
  - `splunk_hec_url`: `https://ingest.<realm>.signalfx.com/v1/log` → `https://ingest.<realm>.observability.splunkcloud.com/v1/log`

  Re-running the playbook for Ansible will apply the new defaults automatically. The legacy `*.signalfx.com` endpoints will continue to work, but adopting the new endpoints is recommended.
  
  If firewall or proxy allowlists are scoped to `*.signalfx.com`, update them
  to also allow `*.observability.splunkcloud.com` **before** re-converging.
  For more information, see the
  [Splunk Observability Cloud domain transition guide](https://help.splunk.com/en/splunk-observability-cloud/reference/splunk-observability-cloud-domain-transition-guide).

  To retain the legacy `*.signalfx.com` endpoints, set them explicitly in your playbook:
  ```yaml
  splunk_api_url: "https://api.<realm>.signalfx.com"
  splunk_ingest_url: "https://ingest.<realm>.signalfx.com"
  splunk_hec_url: "https://ingest.<realm>.signalfx.com/v1/log"
  ```

## ansible-v1.0.0

### 🛑 Breaking changes 🛑

- Removed support for the following Linux distros ([#7191](https://github.com/signalfx/splunk-otel-collector/pull/7191)):
  - Amazon Linux 2
  - CentOS / Red Hat 8
  - Oracle 8 and 9
  - Debian 9 and 10
  - SUSE 15
  - Ubuntu 16.04, 18.04, and 20.04

### 💡 Enhancements 💡

- Added support for the following Linux distros ([#7191](https://github.com/signalfx/splunk-otel-collector/pull/7191)):
  - Debian 12
  - Ubuntu 24.04

## ansible-v0.34.0

### 🚩 Deprecations 🚩

- Fluentd support has been removed.
  Please refer to [deprecation documentation](../../docs/deprecations/fluentd-support.md) for more information ([#6339](https://github.com/signalfx/splunk-otel-collector/pull/6339))

### 💡 Enhancements 💡

- Minimum supported Ansible version is now 2.15. ([#7118](https://github.com/signalfx/splunk-otel-collector/pull/7118))
- Set explicit mode for all files and directories created by role. By default, all files are given `644` and
  directories are set to `0755`. ([#7118](https://github.com/signalfx/splunk-otel-collector/pull/7118))

## ansible-v0.33.0

### 💡 Enhancements 💡

- Added support for Ansible v12 ([#6828](https://github.com/signalfx/splunk-otel-collector/pull/6828))

### 🚩 Deprecations 🚩

- Fluentd support has been deprecated and will be removed in a future release.
  Please refer to [deprecation documentation](../../docs/deprecations/fluentd-support.md) for more information ([#6339](https://github.com/signalfx/splunk-otel-collector/pull/6339))
- Already EOL Ansible v10 is no longer supported ([#6828](https://github.com/signalfx/splunk-otel-collector/pull/6828))

## ansible-v0.32.0

### 💡 Enhancements 💡

- Add support for the `splunk_otel_collector_command_line_args` option to
  configure the command line arguments for the Splunk OpenTelemetry Collector
  service.

### 🧰 Bug fixes 🧰

- Fix bug causing Windows deployment failure when specified variables had spaces in their values (relevant when `splunk_otel_collector_version` >= `0.98.0`). ([#6288](https://github.com/signalfx/splunk-otel-collector/pull/6288))
- Fix bug causing custom variables to not be set on Windows deployment (relevant when `splunk_otel_collector_version` >= `0.98.0`). ([#6288](https://github.com/signalfx/splunk-otel-collector/pull/6288))

## ansible-v0.31.0

### 🛑 Breaking changes 🛑

- Install the [Splunk Distribution of OpenTelemetry .NET](https://docs.splunk.com/observability/en/gdi/get-data-in/application/otel-dotnet/get-started.html#instrument-net-applications-for-splunk-observability-cloud-opentelemetry)
  instead of the `SignalFx Instrumentation for .NET`
  when setting `install_splunk_dotnet_auto_instrumentation` to `true`.
  Corresponding configuration options were renamed from `signalfx_dotnet_*` to `splunk_dotnet_*`.

## ansible-v0.30.0

### 💡 Enhancements 💡

- Add support for the `splunk_otel_auto_instrumentation_logs_exporter` option to configure the `OTEL_LOGS_EXPORTER` environment variable.

## ansible-v0.29.0

### 🛑 Breaking changes 🛑

- The default for the `splunk_otel_auto_instrumentation_otlp_endpoint` option has been changed from `http://127.0.0.1:4317`
  to `''` (empty), i.e. defer to the default `OTEL_EXPORTER_OTLP_ENDPOINT` value for each activated SDK.

### 💡 Enhancements 💡

- Add support for the `splunk_otel_auto_instrumentation_otlp_endpoint_protocol` and `splunk_otel_auto_instrumentation_metrics_exporter`
  options to configure the `OTEL_EXPORTER_OTLP_PROTOCOL` and `OTEL_METRICS_EXPORTER` environment variables, respectively.

## ansible-v0.28.0

- Initial support for [Splunk OpenTelemetry for .NET](https://github.com/signalfx/splunk-otel-dotnet) Auto
  Instrumentation on Linux (x86_64/amd64 only):
  - The .NET SDK is activated by default if the `install_splunk_otel_auto_instrumentation` option is set to `true` and
    `splunk_otel_auto_instrumentation_version` is `latest` or >= `0.99.0`.
  - Set the `splunk_otel_auto_instrumentation_sdks` option to `java` and/or `nodejs` to skip .NET auto instrumentation.

## ansible-v0.27.0

- `splunk_ballast_size_mib` is deprecated and removed. For Splunk Otel Collector version `0.97.0` or greater, `GOMEMLIMIT` env var is introduced. The default is set to 90% of the `SPLUNK_TOTAL_MEM_MIB`. For more information regarding the usage, please follow the instructions ([here](https://github.com/signalfx/splunk-otel-collector?tab=readme-ov-file#from-0961-to-0970)).

## ansible-v0.26.0

### 💡 Enhancements 💡

- Initial support for [Splunk OpenTelemetry for Node.js](https://github.com/signalfx/splunk-otel-js) Auto
  Instrumentation on Linux:
  - The Node.js SDK is installed and activated by default if the `install_splunk_otel_auto_instrumentation` option is set to `true`
    and the `npm --version` shell command is successful.
  - Set the `splunk_otel_auto_instrumentation_sdks` option to only `[java]` to skip Node.js auto instrumentation.
  - Use the `splunk_otel_auto_instrumentation_npm_path` option to specify a custom path for `npm`.
  - **Note:** This role does not manage the installation/configuration of Node.js, `npm`, or Node.js applications.

## ansible-v0.25.0

### 💡 Enhancements 💡

- On Windows the `SPLUNK_*` environment variables were moved from the machine scope to the collector service scope.
  It is possible that some instrumentations are relying on the machine-wide environment variables set by the installation. ([#3930](https://github.com/signalfx/splunk-otel-collector/pull/3930))

### 🧰 Bug fixes 🧰

- Use more secure assert calls ([#4024](https://github.com/signalfx/splunk-otel-collector/pull/4024))


## ansible-v0.25.0

### 💡 Enhancements 💡

- Initial support for [Splunk OpenTelemetry for Node.js](https://github.com/signalfx/splunk-otel-js) Auto Instrumentation on Linux

## ansible-v0.24.0

### 🚩 Deprecations 🚩

- The `splunk_otel_auto_instrumentation_generate_service_name` and `splunk_otel_auto_instrumentation_disable_telemetry`
  options are deprecated and only applicable if `splunk_otel_auto_instrumentation_version` is < `0.87.0`.

### 💡 Enhancements 💡

- Support Splunk OpenTelemetry Auto Instrumentation [v0.87.0](
  https://github.com/signalfx/splunk-otel-collector/releases/tag/v0.87.0) and newer (Java only).
- Support activation and configuration of auto instrumentation for only `systemd` services.
- Support setting the OTLP exporter endpoint for auto instrumentation (default: `http://127.0.0.1:4317`). Only
  applicable if `splunk_otel_auto_instrumentation_version` is `latest` or >= `0.87.0`.

### 🧰 Bug fixes 🧰

- Ensure loop variables for Windows tasks are defined

## ansible-v0.23.0

### 💡 Enhancements 💡

- Only propagate `splunk_listen_interface` to target SPLUNK_LISTEN_INTERFACE service environment variable if set.

## ansible-v0.22.0

### 💡 Enhancements 💡

- Support the `splunk_hec_token` option for Linux (thanks @chepati)

## ansible-v0.21.0

### 💡 Enhancements 💡

- Add support for the `splunk_listen_interface` and `signalfx_dotnet_auto_instrumentation_global_tags` options

### 🧰 Bug fixes 🧰

- Update default base url for downloading `td-agent` on Windows to `https://s3.amazonaws.com/packages.treasuredata.com`

## ansible-v0.20.0

### 🛑 Breaking changes 🛑

- Fluentd installation is ***disabled*** by default.
  - Specify the `install_fluentd: yes` role variable in your playbook to enable installation.

## ansible-v0.19.0

### 💡 Enhancements 💡

- Add support for Auto Instrumentation for .NET on Windows

## ansible-v0.18.0

### 💡 Enhancements 💡

- Add support for RHEL 9 and Amazon Linux 2023

## ansible-v0.17.0

### 🧰 Bug fixes 🧰

- Fix Windows templating [(#2960)](https://github.com/signalfx/splunk-otel-collector/pull/2960)

## ansible-v0.16.0

### 💡 Enhancements 💡

- Add support for additional options for Splunk OpenTelemetry Auto Instrumentation for Java (Linux only)

## ansible-v0.15.0

### 💡 Enhancements 💡

- Add `splunk_otel_collector_additional_env_vars` option to allow passing additional environment variables to the collector service

### 🧰 Bug fixes 🧰

- Fix custom URLs and HEC token configuration on windows

## ansible-v0.14.0

### 💡 Enhancements 💡

- Add `splunk_otel_collector_no_proxy` var to update service NO_PROXY environment variable (Linux only) [(#2482)](https://github.com/signalfx/splunk-otel-collector/pull/2482)

## ansible-v0.13.0

### 💡 Enhancements 💡

- Add `splunk_skip_repo` var to disable adding Splunk deb/rpm repos (#2249)

## ansible-v0.12.0

### 💡 Enhancements 💡

- Support installing with ansible and skipping restart of services (#1930)

## ansible-v0.11.0

### 💡 Enhancements 💡

- Support downloading the Splunk Collector Agent and fluentd using a proxy on Windows.

## ansible-v0.10.0

### 💡 Enhancements 💡

- Update default `td-agent` version to 4.3.2 to support log collection with fluentd on Ubuntu 22.04

## ansible-v0.9.0

### 💡 Enhancements 💡

- Initial support for Splunk OpenTelemetry Auto Instrumentation for Java (Linux only)

## ansible-v0.8.0

### 💡 Enhancements 💡

- Add support for Ubuntu 22.04 (collector only; log collection with Fluentd [not currently supported](https://www.fluentd.org/blog/td-agent-v4.3.1-has-been-released))

## ansible-v0.7.0

### 🛑 Breaking changes 🛑

- Removed support for Debian 8
- Bump minimum supported ansible version to 2.10

### 💡 Enhancements 💡

- Add support for Debian 11

## ansible-v0.6.0

### 🧰 Bug fixes 🧰

- Fix `SPLUNK_TRACE_URL` and `SPLUNK_HEC_URL` env vars (#1290)

## ansible-v0.5.0

### 💡 Enhancements 💡

- Bump default td-agent version to 4.3.0 (#1218)

### 🧰 Bug fixes 🧰

- Add `ansible.windows` as a galaxy dependency (#1229)

## ansible-v0.4.0

### 💡 Enhancements 💡

- Add an option to provide a custom configuration that will be merged into the
  default one using `splunk_config_override` var (#950)

## ansible-v0.3.0

### 🛑 Breaking changes 🛑

- Rename `agent_bundle_dir` parameter to `splunk_bundle_dir` (#810)

### 💡 Enhancements 💡

- Add Windows support (#646, #797)
- Add SUSE support (collector only) (#748)
- Use `template` instead of `copy` to manage the configuration file (#770)

## ansible-v0.2.0

- Add proxy support for otel collector service runtime level (#699)
- Drop `apt_key` deprecated module in favor of existing `get_url` task (#698)

## ansible-v0.1.3

- Add meta/runtime.yml (#690)

## ansible-v0.1.2

- Install libcap on RHEL platforms (#678)

## ansible-v0.1.1

### 🧰 Bug fixes 🧰

- Remove redundant import_tasks (#420)
- Fill fully qualified task names where missed (#420)
- Fix conditions to avoid warning (#420)

## ansible-v0.1.0

Initial version of `signalfx.splunk_otel_collector` Ansible Collection with
Linux support.
