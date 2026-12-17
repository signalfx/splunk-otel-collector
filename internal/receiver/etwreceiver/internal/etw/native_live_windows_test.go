// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows && (amd64 || arm64)

package etw

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestNativeRealTimeSession(t *testing.T) {
	if os.Getenv("OTEL_ETW_RUN_LIVE") != "1" {
		t.Skip("set OTEL_ETW_RUN_LIVE=1 on an authorized Windows ETW test host")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	const providerName = "Microsoft-Windows-Kernel-Process"
	guid, manifest, resolveErr := ResolveProvider(providerName)
	if resolveErr != nil || !manifest {
		t.Fatalf("resolve %s: manifest=%v err=%v", providerName, manifest, resolveErr)
	}
	sessionName := fmt.Sprintf("OtelCollectorETW-Native-Test-%d", os.Getpid())
	controller, startErr := StartTrace(sessionName)
	if startErr != nil {
		t.Fatalf("start isolated ETW session: %v", startErr)
	}
	stopped := false
	defer func() {
		if !stopped {
			if err := controller.Stop(); err != nil {
				t.Errorf("stop isolated ETW session during cleanup: %v", err)
			}
		}
	}()

	events := make(chan Record, 1)
	consumer, openErr := OpenTrace(sessionName, func(event Record) {
		if event.ProviderID == guid {
			select {
			case events <- event:
			default:
			}
		}
	})
	if openErr != nil {
		t.Fatal(openErr)
	}
	processing := make(chan error, 1)
	go func() { processing <- consumer.Process() }()
	defer func() {
		if err := consumer.Close(); err != nil {
			t.Errorf("close isolated consumer during cleanup: %v", err)
		}
	}()

	const processStartEventID = 1
	if err := controller.Enable(Provider{GUID: guid, Level: 5, EventIDs: []uint16{processStartEventID}}); err != nil {
		t.Fatal(err)
	}
	if err := exec.CommandContext(ctx, "cmd.exe", "/d", "/c", "exit", "0").Run(); err != nil {
		t.Fatalf("start fixture process: %v", err)
	}
	select {
	case event := <-events:
		if event.ID != processStartEventID || event.Timestamp.IsZero() {
			t.Fatalf("unexpected process event: id=%d time=%v", event.ID, event.Timestamp)
		}
	case err := <-processing:
		t.Fatalf("ProcessTrace exited before delivering a process event: %v", err)
	case <-ctx.Done():
		t.Fatalf("await process fixture event: %v", ctx.Err())
	}

	if _, err := controller.Stats(); err != nil {
		t.Fatal(err)
	}
	if err := consumer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-processing:
		if err != nil {
			t.Fatalf("ProcessTrace after CloseTrace: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("await ProcessTrace after CloseTrace: %v", ctx.Err())
	}
	if err := controller.Stop(); err != nil {
		t.Fatal(err)
	}
	stopped = true
	restarted, err := StartTrace(sessionName)
	if err != nil {
		t.Fatalf("restart isolated ETW session with the same name: %v", err)
	}
	if err := restarted.Stop(); err != nil {
		t.Fatalf("stop restarted isolated ETW session: %v", err)
	}
}
