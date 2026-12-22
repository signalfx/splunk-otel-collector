---

<p align="center">
  <strong>
    <a href="#install-the-collector">Install</a>
    &nbsp;&nbsp;&bull;&nbsp;&nbsp;
    <a href="#deployment-options">Deployment options</a>
    &nbsp;&nbsp;&bull;&nbsp;&nbsp;
    <a href="docs/components.md">Components</a>
    &nbsp;&nbsp;&bull;&nbsp;&nbsp;
    <a href="docs/troubleshooting.md">Troubleshooting</a>
    &nbsp;&nbsp;&bull;&nbsp;&nbsp;
    <a href="CONTRIBUTING.md">Contributing</a>
  </strong>
</p>

<p align="center">
  <a href="https://github.com/signalfx/splunk-otel-collector/actions/workflows/build-and-test.yml?query=branch%3Amain">
    <img alt="Build Status" src="https://img.shields.io/github/actions/workflow/status/signalfx/splunk-otel-collector/build-and-test.yml?branch=main&style=for-the-badge">
  </a>
  <a href="https://github.com/signalfx/splunk-otel-collector/releases">
    <img alt="GitHub release (latest by date including pre-releases)" src="https://img.shields.io/github/v/release/signalfx/splunk-otel-collector?include_prereleases&style=for-the-badge">
  </a>
</p>

---

# Splunk OpenTelemetry Collector

The Splunk Distribution of the [OpenTelemetry Collector](https://github.com/open-telemetry/opentelemetry-collector) receives, processes, and exports telemetry for [Splunk Observability Cloud](https://www.splunk.com/en_us/products/observability.html) and [Splunk Platform](https://www.splunk.com/en_us/products/platform.html). It supports [metrics](https://www.splunk.com/en_us/products/infrastructure-monitoring.html), [traces](https://www.splunk.com/en_us/products/apm-application-performance-monitoring.html), and [logs](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-linux/collect-logs-with-the-collector-for-linux).

For logs on [Splunk Cloud](https://www.splunk.com/en_us/products/splunk-cloud-platform.html) or [Splunk Enterprise](https://www.splunk.com/en_us/products/splunk-enterprise.html), see [Collect logs on Linux](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-linux/collect-logs-with-the-collector-for-linux) or [Windows](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-windows/collect-logs-with-the-collector-for-windows).

## Install the Collector

For a single host, use the installer script for your operating system:

- [Linux installer](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-linux/install-the-collector-for-linux-script)
- [Windows installer](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-windows/install-the-collector-for-windows-script)

Before you begin, have a [Splunk access token](https://docs.splunk.com/observability/admin/authentication/authentication-tokens/org-tokens.html) and your [Splunk realm](https://dev.splunk.com/observability/docs/realms_in_endpoints/) ready. The platform guides walk through installation and configuration.

For Kubernetes, start with the [Splunk OpenTelemetry Collector Helm chart](https://github.com/signalfx/splunk-otel-collector-chart). For other deployment targets, see [Deployment options](#deployment-options).

## Next steps

- [Collect logs on Linux](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-linux/collect-logs-with-the-collector-for-linux) or [Windows](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-windows/collect-logs-with-the-collector-for-windows)
- [Monitor the Collector](https://docs.splunk.com/observability/en/gdi/opentelemetry/opentelemetry.html#otel-monitoring)
- [Troubleshoot common issues](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/troubleshooting)
- Review [security](https://docs.splunk.com/Observability/gdi/opentelemetry/security.html) and [sizing](https://docs.splunk.com/Observability/gdi/opentelemetry/sizing.html) before production deployment

## Deployment options

The Collector supports the following deployment methods:

- Kubernetes: [Helm](https://github.com/signalfx/splunk-otel-collector-chart) (recommended), [Operator](https://github.com/signalfx/splunk-otel-collector-operator), or [YAML examples](https://github.com/signalfx/splunk-otel-collector-chart/tree/main/examples)
- [HashiCorp Nomad](./deployments/nomad)
- Linux: [Installer script](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-linux/install-the-collector-for-linux-script), [manual packages and Docker](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-linux/install-the-collector-for-linux-manual), or configuration management with [Ansible](https://galaxy.ansible.com/ui/repo/published/signalfx/splunk_otel_collector/), [Chef](https://supermarket.chef.io/cookbooks/splunk_otel_collector), [Puppet](https://forge.puppet.com/modules/signalfx/splunk_otel_collector), or [Salt](https://github.com/signalfx/splunk-otel-collector/tree/main/deployments/salt)
- Windows: [Installer script](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-windows/install-the-collector-for-windows-script), [manual installation](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/collector-for-windows/install-the-collector-for-windows-manually), or configuration management with [Ansible](https://galaxy.ansible.com/ui/repo/published/signalfx/splunk_otel_collector/), [Chef](https://supermarket.chef.io/cookbooks/splunk_otel_collector), or [Puppet](https://forge.puppet.com/modules/signalfx/splunk_otel_collector)
- [Heroku](https://github.com/signalfx/splunk-otel-collector-heroku#getting-started)

See [Architecture](https://help.splunk.com/en/splunk-observability-cloud/manage-data/splunk-distribution-of-the-opentelemetry-collector/get-started-with-the-splunk-distribution-of-the-opentelemetry-collector/get-started-understand-and-use-the-collector/deployment-modes) for deployment patterns and the [examples](./examples) directory for additional use cases.

## Configuration and components

The [component list](docs/components.md) links to supported receivers, processors, exporters, and extensions. The [default agent configuration](https://github.com/signalfx/splunk-otel-collector/blob/main/cmd/otelcol/config/collector/agent_config.yaml) is a starting point for most environments; the [full Linux configuration](https://github.com/signalfx/splunk-otel-collector/blob/main/cmd/otelcol/config/collector/full_config_linux.yaml) includes comments and documentation links.

Advanced configuration includes [configuration sources](https://github.com/signalfx/splunk-otel-collector/tree/main/internal/configsource).

## Upgrading

For version-specific configuration and package migration guidance, see the [upgrade guidelines](docs/upgrade-guidelines.md).

## Using the upstream OpenTelemetry Collector

The upstream [contrib distribution](https://github.com/open-telemetry/opentelemetry-collector-contrib) can be used instead, but does not include this distribution's packaging, configuration sources, or all capabilities included in this distribution. Splunk provides best-effort support for upstream Collector deployments. See the [upstream example configuration](https://github.com/signalfx/splunk-otel-collector/blob/main/cmd/otelcol/config/collector/upstream_agent_config.yaml) for infrastructure correlation settings.

## License

[Apache Software License version 2.0](./LICENSE).

