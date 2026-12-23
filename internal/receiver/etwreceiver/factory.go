// Copyright Splunk, Inc.
// Copyright The ETW Receiver Authors
// SPDX-License-Identifier: Apache-2.0

package etwreceiver

import (
	"context"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"

	"github.com/signalfx/splunk-otel-collector/internal/receiver/etwreceiver/internal/metadata"
)

// NewFactory creates the ETW logs receiver factory.
func NewFactory() receiver.Factory {
	return receiver.NewFactory(
		metadata.Type,
		func() component.Config { return defaultConfig() },
		receiver.WithLogs(createLogs, metadata.LogsStability),
	)
}

func createLogs(_ context.Context, settings receiver.Settings, cfg component.Config, next consumer.Logs) (receiver.Logs, error) {
	effective, err := cfg.(*Config).effectiveConfig(settings.ID.Name())
	if err != nil {
		return nil, err
	}
	return newLogsReceiver(settings, effective, next)
}
