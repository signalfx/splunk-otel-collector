// Copyright Splunk, Inc.
// Copyright The ETW Receiver Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows || (!amd64 && !arm64)

package etwreceiver

import (
	"errors"

	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"
)

func newLogsReceiver(receiver.Settings, runtimeConfig, consumer.Logs) (receiver.Logs, error) {
	return nil, errors.New("the ETW receiver requires Windows amd64 or arm64")
}
