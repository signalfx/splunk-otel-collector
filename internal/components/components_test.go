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

package components

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
)

func TestDefaultComponents(t *testing.T) {
	expectedExtensions := []string{
		"ack",
		"aws_iam_db_auth",
		"azure_auth",
		"basic_auth",
		"bearertokenauth",
		"config_source_telemetry",
		"disk_queue_storage",
		"docker_observer",
		"ecs_observer",
		"file_storage",
		"google_cloud_logentry_encoding",
		"headers_setter",
		"health_check",
		"healthcheckv2",
		"host_observer",
		"http_forwarder",
		"k8s_leader_elector",
		"k8s_observer",
		"oauth2client",
		"opamp",
		"oracle_encoding",
		"pprof",
		"smartagent",
		"splunk_auth",
		"text_encoding",
		"zpages",
	}
	expectedExtensionAliases := map[string]string{
		"basicauth":                    "basic_auth",
		"googlecloudlogentry_encoding": "google_cloud_logentry_encoding",
		"azureauth":                    "azure_auth",
	}
	expectedReceivers := []string{
		"active_directory_ds",
		"apache",
		"apache_spark",
		"aws_cloudwatch",
		"awscontainerinsightreceiver",
		"awsecscontainermetrics",
		"azure_blob",
		"azure_event_hub",
		"azure_monitor",
		"carbon",
		"chrony",
		"cisco_os",
		"cloud_foundry",
		"collectd",
		"discovery",
		"dns_check",
		"docker_stats",
		"elasticsearch",
		"file_log",
		"file_stats",
		"fluent_forward",
		"gnmi",
		"googlecloudpubsub",
		"haproxy",
		"host_metrics",
		"http_check",
		"icmp_check",
		"iis",
		"influxdb",
		"jaeger",
		"journald",
		"k8s_cluster",
		"k8s_events",
		"k8s_objects",
		"kafka",
		"kafka_metrics",
		"kubelet_stats",
		"memcached",
		"mongodb",
		"mongodb_atlas",
		"mysql",
		"nginx",
		"nop",
		"ntp",
		"oracledb",
		"otlp",
		"postgresql",
		"pprof",
		"prometheus",
		"prometheus_remote_write",
		"prometheus_simple",
		"promql",
		"ptp",
		"purefa",
		"rabbitmq",
		"receiver_creator",
		"redis",
		"saphana",
		"smartagent",
		"snmp",
		"snowflake",
		"splunk_enterprise",
		"splunk_hec",
		"sql_query",
		"sql_server",
		"ssh_check",
		"statsd",
		"syslog",
		"systemd",
		"tcp_check",
		"tcp_log",
		"tls_check",
		"udp_log",
		"vcenter",
		"windows_event_log",
		"windows_perf_counters",
		"windows_service",
		"yang_grpc",
		"zipkin",
		"zookeeper",
	}
	if runtime.GOOS == "windows" && (runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64") {
		expectedReceivers = append(expectedReceivers, "etw")
	}
	expectedReceiverAliases := map[string]string{
		"apachespark":           "apache_spark",
		"awscloudwatch":         "aws_cloudwatch",
		"azureblob":             "azure_blob",
		"azureeventhub":         "azure_event_hub",
		"azuremonitor":          "azure_monitor",
		"ciscoos":               "cisco_os",
		"cloudfoundry":          "cloud_foundry",
		"filelog":               "file_log",
		"filestats":             "file_stats",
		"fluentforward":         "fluent_forward",
		"hostmetrics":           "host_metrics",
		"httpcheck":             "http_check",
		"icmpcheckreceiver":     "icmp_check",
		"k8sobjects":            "k8s_objects",
		"kafkametrics":          "kafka_metrics",
		"kubeletstats":          "kubelet_stats",
		"mongodbatlas":          "mongodb_atlas",
		"prometheusremotewrite": "prometheus_remote_write",
		"splunkenterprise":      "splunk_enterprise",
		"sqlquery":              "sql_query",
		"sqlserver":             "sql_server",
		"sshcheck":              "ssh_check",
		"tcpcheck":              "tcp_check",
		"tcplog":                "tcp_log",
		"tlscheck":              "tls_check",
		"udplog":                "udp_log",
		"windowseventlog":       "windows_event_log",
		"windowsperfcounters":   "windows_perf_counters",
		"windowsservice":        "windows_service",
		"yanggrpc":              "yang_grpc",
	}
	expectedProcessors := []string{
		"attributes",
		"batch",
		"cumulative_to_delta",
		"filter",
		"groupbyattrs",
		"k8s_attributes",
		"logstransform",
		"lookup",
		"memory_limiter",
		"metricsgeneration",
		"metrics_transform",
		"probabilistic_sampler",
		"redaction",
		"resource",
		"resource_detection",
		"rolling_span_latency",
		"span",
		"tail_sampling",
		"transform",
	}
	expectedProcessorAliases := map[string]string{
		"cumulativetodelta": "cumulative_to_delta",
		"k8sattributes":     "k8s_attributes",
		"metricstransform":  "metrics_transform",
		"resourcedetection": "resource_detection",
	}
	expectedExporters := []string{
		"awskinesis",
		"awss3",
		"debug",
		"file",
		"google_cloud_storage",
		"kafka",
		"load_balancing",
		"nop",
		"otlp_grpc",
		"otlp_http",
		"prometheus_remote_write",
		"signalfx",
		"splunk_hec",
		"splunk_modinput",
	}
	expectedExporterAliases := map[string]string{
		"loadbalancing":         "load_balancing",
		"otlp":                  "otlp_grpc",
		"otlphttp":              "otlp_http",
		"googlecloudstorage":    "google_cloud_storage",
		"prometheusremotewrite": "prometheus_remote_write",
	}
	expectedConnectors := []string{
		"count",
		"forward",
		"routing",
		"span_metrics",
		"sum",
	}
	expectedConnectorAliases := map[string]string{
		"spanmetrics": "span_metrics",
	}

	factories, err := Get()
	require.NoError(t, err)

	exts := factories.Extensions
	assert.Len(t, exts, len(expectedExtensions)+len(expectedExtensionAliases))
	for _, k := range expectedExtensions {
		v, ok := exts[component.MustNewType(k)]
		assert.True(t, ok)
		assert.Equal(t, k, v.Type().String())
	}
	for alias, actual := range expectedExtensionAliases {
		v, ok := exts[component.MustNewType(alias)]
		require.True(t, ok, "Missing expected extension alias "+alias)
		assert.Equal(t, actual, v.Type().String())
	}

	recvs := factories.Receivers
	t.Log(expectedReceivers)
	assert.Len(t, recvs, len(expectedReceivers)+len(expectedReceiverAliases))
	t.Log(expectedReceiverAliases)
	for _, k := range expectedReceivers {
		v, ok := recvs[component.MustNewType(k)]
		require.True(t, ok, k)
		assert.Equal(t, k, v.Type().String())
	}
	for alias, actual := range expectedReceiverAliases {
		v, ok := recvs[component.MustNewType(alias)]
		require.True(t, ok, "Missing expected exporter alias "+alias)
		assert.Equal(t, actual, v.Type().String())
	}

	procs := factories.Processors
	assert.Len(t, procs, len(expectedProcessors)+len(expectedProcessorAliases))
	for _, k := range expectedProcessors {
		v, ok := procs[component.MustNewType(k)]
		require.True(t, ok, "Missing expected processor "+k)
		assert.Equal(t, k, v.Type().String())
	}
	for alias, actual := range expectedProcessorAliases {
		v, ok := procs[component.MustNewType(alias)]
		require.True(t, ok, "Missing expected processor alias "+alias)
		assert.Equal(t, actual, v.Type().String())
	}

	exps := factories.Exporters
	assert.Len(t, exps, len(expectedExporters)+len(expectedExporterAliases))
	for _, k := range expectedExporters {
		v, ok := exps[component.MustNewType(k)]
		require.True(t, ok)
		assert.Equal(t, k, v.Type().String())
	}
	for alias, actual := range expectedExporterAliases {
		v, ok := exps[component.MustNewType(alias)]
		require.True(t, ok, "Missing expected exporter alias "+alias)
		assert.Equal(t, actual, v.Type().String())
	}

	conns := factories.Connectors
	assert.Len(t, conns, len(expectedConnectors)+len(expectedConnectorAliases))
	for _, k := range expectedConnectors {
		v, ok := conns[component.MustNewType(k)]
		require.True(t, ok, "Missing expected connector "+k)
		assert.Equal(t, k, v.Type().String())
	}
	for alias, actual := range expectedConnectorAliases {
		v, ok := conns[component.MustNewType(alias)]
		require.True(t, ok, "Missing expected connector alias "+alias)
		assert.Equal(t, actual, v.Type().String())
	}
}
