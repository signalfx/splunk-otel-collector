// Copyright Splunk, Inc.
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

package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/relabel"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/client"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.opentelemetry.io/collector/exporter/exportertest"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"gopkg.in/yaml.v3"
)

const batchPartitionHeader = "X-SF-Token"

type hostMetricsBatchingConfig struct {
	Exporters map[string]struct {
		SendingQueue map[string]any `yaml:"sending_queue"`
	}
	Receivers map[string]struct {
		Config struct {
			ScrapeConfigs []struct {
				MetricRelabelConfigs []*relabel.Config `yaml:"metric_relabel_configs"`
			} `yaml:"scrape_configs"`
		}
	}
	Service struct {
		Pipelines map[string]struct {
			Receivers  []string
			Processors []string
			Exporters  []string
		}
	}
}

func readHostMetricsBatchingConfig(t *testing.T, path string) hostMetricsBatchingConfig {
	t.Helper()
	data, err := os.ReadFile(filepath.FromSlash(path))
	require.NoError(t, err)
	var cfg hostMetricsBatchingConfig
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	return cfg
}

func TestShippedHostMetricsBatching(t *testing.T) {
	for _, tt := range []struct {
		path, metricsExporter, internalExporter, alternateExporter string
	}{
		{"config/collector/agent_config.yaml", "signalfx/metrics", "signalfx/metrics", "otlp_grpc/gateway"},
		{"config/collector/gateway_config.yaml", "signalfx", "signalfx/internal", ""},
		{"config/collector/ecs_ec2_config.yaml", "signalfx", "signalfx", ""},
		{"config/collector/fargate_config.yaml", "signalfx", "", ""},
		{"config/collector/full_config_linux.yaml", "signalfx", "signalfx", ""},
		{"config/collector/otlp_config_linux.yaml", "signalfx", "signalfx", ""},
		{"config/collector/upstream_agent_config.yaml", "signalfx", "signalfx", "otlp_grpc/gateway"},
		{"fips/config/agent_config.yaml", "signalfx", "signalfx", ""},
		{"fips/config/gateway_config.yaml", "signalfx", "signalfx/internal", ""},
		{"fips/config/ecs_ec2_config.yaml", "signalfx", "signalfx", ""},
		{"fips/config/fargate_config.yaml", "signalfx", "", ""},
		{"fips/config/otlp_config_linux.yaml", "signalfx", "signalfx", ""},
	} {
		t.Run(tt.path, func(t *testing.T) {
			cfg := readHostMetricsBatchingConfig(t, tt.path)
			for pipelineName, exporterName := range map[string]string{
				"metrics": tt.metricsExporter, "metrics/internal": tt.internalExporter,
			} {
				if exporterName == "" {
					// Fargate scrapes internal metrics through its main metrics pipeline.
					require.NotContains(t, cfg.Service.Pipelines, pipelineName)
					require.Contains(t, cfg.Service.Pipelines["metrics"].Receivers, "prometheus/internal")
					continue
				}
				pipeline, ok := cfg.Service.Pipelines[pipelineName]
				require.True(t, ok, "missing pipeline %s", pipelineName)
				require.Equal(t, []string{exporterName}, pipeline.Exporters, pipelineName)
				require.NotContains(t, pipeline.Processors, "batch", pipelineName)
				if pipelineName == "metrics/internal" {
					require.Contains(t, pipeline.Receivers, "prometheus/internal")
				}
				cfg.metricsQueue(t, exporterName)
			}
			if tt.alternateExporter != "" {
				cfg.metricsQueue(t, tt.alternateExporter)
			}

			for name, pipeline := range cfg.Service.Pipelines {
				switch strings.SplitN(name, "/", 2)[0] {
				case "logs", "traces":
					for _, exporterName := range pipeline.Exporters {
						require.NotContains(t, cfg.Exporters[exporterName].SendingQueue, "batch", "%s uses %s", name, exporterName)
					}
				}
			}
			if pipeline, ok := cfg.Service.Pipelines["logs/signalfx"]; ok {
				require.Equal(t, []string{"signalfx"}, pipeline.Exporters)
				require.Contains(t, pipeline.Processors, "batch")
			}

			scrapes := cfg.Receivers["prometheus/internal"].Config.ScrapeConfigs
			require.Len(t, scrapes, 1)
			for _, metric := range []struct {
				name string
				keep bool
			}{
				{"otelcol_exporter_enqueue_size_bucket", false},
				{"otelcol_exporter_queue_batch_send_size_bucket", false},
				{"otelcol_processor_batch_batch_send_size_bucket", false},
				{"otelcol_exporter_queue_size", true},
				{"otelcol_exporter_sent_metric_points", true},
			} {
				builder := labels.NewBuilder(labels.FromStrings(model.MetricNameLabel, metric.name))
				require.Equal(t, metric.keep, relabel.ProcessBuilder(builder, scrapes[0].MetricRelabelConfigs...), metric.name)
			}
		})
	}
}

func (cfg hostMetricsBatchingConfig) metricsQueue(t *testing.T, name string) exporterhelper.QueueBatchConfig {
	t.Helper()
	exporterConfig, ok := cfg.Exporters[name]
	require.True(t, ok, "missing exporter %s", name)
	queue := exporterhelper.NewDefaultQueueConfig()
	require.NoError(t, confmap.NewFromStringMap(exporterConfig.SendingQueue).Unmarshal(&queue))
	batch := queue.Batch.Get()
	require.NotNil(t, batch, "%s must enable queue batching", name)
	require.Equal(t, []string{batchPartitionHeader}, batch.Partition.MetadataKeys, name)
	return queue
}

func TestShippedHostMetricsTokenPartitioning(t *testing.T) {
	cfg := readHostMetricsBatchingConfig(t, "config/collector/gateway_config.yaml")
	queue := cfg.metricsQueue(t, "signalfx")
	// Drain on shutdown so this test does not depend on when the batch timer fires.
	queue.Batch.Get().FlushTimeout = time.Hour

	type sentBatch struct {
		tokens []string
		names  []string
	}
	var mu sync.Mutex
	var sent []sentBatch
	settings := exportertest.NewNopSettings(exportertest.NopType)
	exp, err := exporterhelper.NewMetrics(t.Context(), settings, &queue, func(ctx context.Context, md pmetric.Metrics) error {
		batch := sentBatch{tokens: client.FromContext(ctx).Metadata.Get(batchPartitionHeader)}
		for _, rm := range md.ResourceMetrics().All() {
			for _, sm := range rm.ScopeMetrics().All() {
				for _, metric := range sm.Metrics().All() {
					batch.names = append(batch.names, metric.Name())
				}
			}
		}
		slices.Sort(batch.names)
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, batch)
		return nil
	}, exporterhelper.WithQueue(configoptional.Some(queue)))
	require.NoError(t, err)
	require.NoError(t, exp.Start(t.Context(), componenttest.NewNopHost()))
	shutdown := sync.OnceValue(func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return exp.Shutdown(ctx)
	})
	t.Cleanup(func() { require.NoError(t, shutdown()) })

	for _, input := range []struct {
		name, header string
		values       []string
	}{
		{"test.a1", batchPartitionHeader, []string{"synthetic-a"}},
		{"test.b1", batchPartitionHeader, []string{"synthetic-b"}},
		{"test.missing", "", nil},
		{"test.empty", batchPartitionHeader, []string{""}},
		{"test.a2", "x-sf-token", []string{"synthetic-a"}},
		{"test.b2", batchPartitionHeader, []string{"synthetic-b"}},
	} {
		ctx := t.Context()
		if input.header != "" {
			ctx = client.NewContext(ctx, client.Info{
				Metadata: client.NewMetadata(map[string][]string{input.header: input.values}),
			})
		}
		md := pmetric.NewMetrics()
		metric := md.ResourceMetrics().AppendEmpty().ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
		metric.SetName(input.name)
		metric.SetEmptyGauge().DataPoints().AppendEmpty().SetIntValue(1)
		require.NoError(t, exp.ConsumeMetrics(ctx, md))
	}

	require.NoError(t, shutdown())
	require.ElementsMatch(t, []sentBatch{
		{tokens: []string{"synthetic-a"}, names: []string{"test.a1", "test.a2"}},
		{tokens: []string{"synthetic-b"}, names: []string{"test.b1", "test.b2"}},
		{tokens: nil, names: []string{"test.missing"}},
		{tokens: []string{""}, names: []string{"test.empty"}},
	}, sent)
}
