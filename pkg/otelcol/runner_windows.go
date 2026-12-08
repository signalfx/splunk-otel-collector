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

//go:build windows

package otelcol

import (
	"fmt"
	"log"
	"os"
	"strings"
	"syscall"

	"github.com/shirou/gopsutil/v4/process"
	collectorotelcol "go.opentelemetry.io/collector/otelcol"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const (
	failedToStartServiceError              = "failed to start service: %w"
	noWindowsServiceDisabledValue          = "0"
	noWindowsServiceEnvironmentVariable    = "NO_WINDOWS_SERVICE"
	otelcolLauncherProcessName             = "otelcollauncher.exe"
	unableToGetParentProcessError          = "unable to get parent process: %w"
	unableToGetParentProcessNameLogMessage = "ERROR unable to get parent process name: %v\n"
)

var parentProcessNameFn = parentProcessName

// RunCollector runs the Collector as a Windows service, or interactively when
// the process was started outside the Service Control Manager.
func RunCollector(settings collectorotelcol.CollectorSettings) error {
	// Keep the override for callers that need to force interactive mode.
	if value, present := os.LookupEnv(noWindowsServiceEnvironmentVariable); present && value != noWindowsServiceDisabledValue {
		return RunInteractive(settings)
	}

	if err := svc.Run("", collectorotelcol.NewSvcHandler(settings)); err != nil {
		errno, ok := err.(syscall.Errno)
		if ok && errno == windows.ERROR_FAILED_SERVICE_CONTROLLER_CONNECT {
			// The process was not started by the Service Control Manager.
			if isParentProcessOtelcolLauncher() {
				return RunInteractiveWithWindowsEventLog(settings)
			}
			return RunInteractive(settings)
		}

		return fmt.Errorf(failedToStartServiceError, err)
	}

	return nil
}

func isParentProcessOtelcolLauncher() bool {
	parentName, err := parentProcessNameFn()
	if err != nil {
		log.Printf(unableToGetParentProcessNameLogMessage, err)
		return false
	}
	return strings.EqualFold(parentName, otelcolLauncherProcessName)
}

func parentProcessName() (string, error) {
	parentProc, err := process.NewProcess(int32(os.Getppid())) //nolint:gosec // disable G115
	if err != nil {
		return "", fmt.Errorf(unableToGetParentProcessError, err)
	}
	return parentProc.Name()
}
