// Copyright Splunk, Inc.
// Copyright The ETW Receiver Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows && (amd64 || arm64)

package etwreceiver

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/receiver"
	"go.uber.org/zap"
	"golang.org/x/sys/windows"

	"github.com/signalfx/splunk-otel-collector/internal/receiver/etwreceiver/internal/etw"
)

func TestDispatchEndsSubscriptions(t *testing.T) {
	for _, test := range []struct {
		native   error
		name     string
		stopping bool
	}{
		{name: "external stop"},
		{name: "native error", native: windows.ERROR_ACCESS_DENIED},
		{name: "normal shutdown", stopping: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			first, second := make(chan decodedRecord, 1), make(chan decodedRecord, 1)
			s := &sharedSession{
				config:      runtimeConfig{SessionName: "test"},
				log:         zap.NewNop(),
				queue:       make(chan etw.Record, 1),
				done:        make(chan struct{}),
				subscribers: map[chan decodedRecord]uint64{first: 0, second: 0},
			}
			s.stopping.Store(test.stopping)
			go s.dispatch()
			s.endProcess(test.native)
			<-s.done
			for _, sub := range []chan decodedRecord{first, second} {
				_, open := <-sub
				require.False(t, open)
			}
			switch {
			case test.stopping:
				require.NoError(t, s.terminalError())
			case test.native != nil:
				require.ErrorIs(t, s.terminalError(), test.native)
			default:
				require.ErrorContains(t, s.terminalError(), "stopped unexpectedly")
			}
			require.ErrorContains(t, s.addSubscriber(receiver.Settings{}, s.config, nil, make(chan decodedRecord)), "has ended")
			s.mu.Lock()
			s.removeSubscriber(first)
			s.removeSubscriber(second)
			s.mu.Unlock()
		})
	}
}

func TestCreateETWControllerOnConflict(t *testing.T) {
	tests := []struct {
		name       string
		policy     string
		stopError  error
		retryError error
		wantError  error
		calls      []string
	}{
		{"preserve", "fail", nil, nil, windows.ERROR_ALREADY_EXISTS, []string{"start"}},
		{"replace", "replace", nil, nil, nil, []string{"start", "stop", "start"}},
		{"stopped with more data", "replace", windows.ERROR_MORE_DATA, nil, nil, []string{"start", "stop", "start"}},
		{"logger already stopped", "replace", windows.ERROR_WMI_INSTANCE_NOT_FOUND, nil, nil, []string{"start", "stop", "start"}},
		{"logger still stopping", "replace", windows.ERROR_ACTIVE_CONNECTIONS, nil, nil, []string{"start", "stop", "query", "start"}},
		{"stop denied", "replace", windows.ERROR_ACCESS_DENIED, nil, windows.ERROR_ACCESS_DENIED, []string{"start", "stop"}},
		{"second collision", "replace", nil, windows.ERROR_ALREADY_EXISTS, windows.ERROR_ALREADY_EXISTS, []string{"start", "stop", "start"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			const name = "ETW-test-replacement"
			var calls []string
			controller := controllerOperations{
				start: func(requested string) (etw.Controller, error) {
					if requested != name {
						t.Fatalf("start session %q, want %q", requested, name)
					}
					calls = append(calls, "start")
					if len(calls) == 1 {
						return 0, windows.ERROR_ALREADY_EXISTS
					}
					if test.retryError != nil {
						return 0, test.retryError
					}
					return 123, nil
				},
				stop: func(requested string) error {
					if requested != name {
						t.Fatalf("stop session %q, want %q", requested, name)
					}
					calls = append(calls, "stop")
					return test.stopError
				},
				query: func(requested string) (etw.Stats, error) {
					if requested != name {
						t.Fatalf("query session %q, want %q", requested, name)
					}
					calls = append(calls, "query")
					return etw.Stats{}, windows.ERROR_WMI_INSTANCE_NOT_FOUND
				},
			}
			handle, err := controller.create(context.Background(), name, test.policy, zap.NewNop())
			if !errors.Is(err, test.wantError) || (err == nil && handle != 123) {
				t.Errorf("create returned handle %d and error %v; want error %v", handle, err, test.wantError)
			}
			if !slices.Equal(calls, test.calls) {
				t.Errorf("calls = %v, want %v", calls, test.calls)
			}
		})
	}
}
