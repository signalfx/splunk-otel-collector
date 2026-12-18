// Copyright Splunk, Inc.
// Copyright The ETW Receiver Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows && (amd64 || arm64)

package etwreceiver

import (
	"crypto/fips140"
	"testing"

	"go.opentelemetry.io/collector/pdata/plog"

	"github.com/signalfx/splunk-otel-collector/internal/receiver/etwreceiver/internal/etw"
)

func TestTraceLoggingGUID(t *testing.T) {
	const expected = "b3864c38-4273-58c5-545b-8b3608343471"
	for _, provider := range []string{"MyProvider", "myprovider"} {
		guid, err := traceLoggingGUID(provider)
		if fips140.Enforced() {
			if err == nil {
				t.Fatal("expected SHA-1 to be rejected in FIPS-only mode")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := formatGUID(guid); got != expected {
			t.Errorf("traceLoggingGUID(%q) = %s, want %s", provider, got, expected)
		}
	}
}

func TestAppendETWLog(t *testing.T) {
	log := plog.NewLogRecord()
	appendLog(log, decodedRecord{
		record: etw.Record{ID: 3006, Level: 4, Keywords: 1<<63 | 1},
		fields: map[string]any{"QueryName": "test.invalid", "etw.level": "payload"},
	}, 1)
	if log.EventName() != "etw.3006" || log.SeverityNumber() != plog.SeverityNumberInfo || log.SeverityText() != "INFO" {
		t.Fatalf("unexpected log header: %s %v %s", log.EventName(), log.SeverityNumber(), log.SeverityText())
	}
	attributes := log.Attributes().AsRaw()
	if attributes["QueryName"] != "test.invalid" || attributes["etw.keywords.hex"] != "0x8000000000000001" || attributes["etw.level"] != int64(4) {
		t.Fatalf("unexpected attributes: %#v", attributes)
	}
	reserved, ok := attributes["etw.payload"].(map[string]any)
	if !ok || reserved["etw.level"] != "payload" {
		t.Fatalf("missing redirected payload: %#v", attributes)
	}
}
