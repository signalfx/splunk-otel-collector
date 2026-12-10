// Copyright Splunk, Inc.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package splunktafifo

import (
	"context"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"
)

func createLogs(_ context.Context, _ receiver.Settings, cfg component.Config, _ consumer.Logs) (receiver.Logs, error) {
	return nil, cfg.(*Config).Validate()
}
