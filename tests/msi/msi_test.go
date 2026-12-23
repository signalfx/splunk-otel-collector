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

//go:build windows && msi

package msi

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

const supervisorEnabledProperty = "SPLUNK_OPAMP_SUPERVISOR_ENABLED"

// Test structure for MSI installation tests
type msiTest struct {
	name                       string
	collectorMSIProperties     map[string]string
	genericMSIProperties       map[string]string
	expectedCustomEnvVars      map[string]string
	expectedSupervisorEndpoint string
	skipUninstall              bool
	skipSvcStart               bool
	skipSvcStop                bool
}

const (
	localSystemServiceAccount = "LocalSystem"
	virtualServiceAccount     = `NT SERVICE\splunk-otel-collector`
)

func TestMSI(t *testing.T) {
	msiInstallerPath := getInstallerPath(t)

	tests := []msiTest{
		{
			name: "default",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN": "fakeToken",
			},
		},
		{
			name: "default-plus-cli-args",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN": "fakeToken",
				"COLLECTOR_SVC_ARGS":  "--discovery --set=processors.batch.timeout=10s",
			},
		},
		{
			name: "localsystem-service-account",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":         "fakeToken",
				"SPLUNK_SERVICE_ACCOUNT_TYPE": "localsystem",
			},
		},
		{
			name: "gateway",
			collectorMSIProperties: map[string]string{
				"SPLUNK_SETUP_COLLECTOR_MODE": "gateway",
				"SPLUNK_ACCESS_TOKEN":         "testing123",
			},
		},
		{
			name: "realm",
			collectorMSIProperties: map[string]string{
				"SPLUNK_REALM":        "my-realm",
				"SPLUNK_ACCESS_TOKEN": "testing",
			},
		},
		{
			name: "ingest-url",
			collectorMSIProperties: map[string]string{
				"SPLUNK_INGEST_URL":   "https://fake.ingest.url",
				"SPLUNK_ACCESS_TOKEN": "testing",
			},
		},
		{
			name: "optional-params",
			collectorMSIProperties: map[string]string{
				"SPLUNK_MEMORY_TOTAL_MIB": "256",
				"SPLUNK_ACCESS_TOKEN":     "fakeToken",
			},
		},
		{
			name: "custom-environment-variables",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":          "fakeToken",
				"GOMEMLIMIT":                   "128MiB",
				"SPLUNK_ENVIRONMENT_VARIABLES": "CUSTOM_LIST=a%2Cb%2cc,CUSTOM_SPECIAL=a%3Bb%3Dc%25%20%22%5B%5D,CUSTOM_EMPTY=,CUSTOM_PLUS=a+b,CUSTOM_ONCE=%252C,GOMEMLIMIT=256MiB,splunk_access_token=customToken",
			},
			expectedCustomEnvVars: map[string]string{
				"CUSTOM_LIST":         "a,b,c",
				"CUSTOM_SPECIAL":      "a;b=c% \"[]",
				"CUSTOM_EMPTY":        "",
				"CUSTOM_PLUS":         "a+b",
				"CUSTOM_ONCE":         "%2C",
				"GOMEMLIMIT":          "256MiB",
				"SPLUNK_ACCESS_TOKEN": "customToken",
			},
		},
		{
			name: "platform-logs",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":         "fakeToken",
				"SPLUNK_PLATFORM_URL":         "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":       "platformToken",
				"SPLUNK_PLATFORM_LOGS_INDEX":  "otel_logs",
				"SPLUNK_SETUP_COLLECTOR_MODE": "agent",
			},
		},
		{
			// Mirrors how the Puppet/Ansible modules install the MSI: SPLUNK_CONFIG is
			// passed as a property. The service must still start with the given config.
			name: "splunk-config",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN": "fakeToken",
				"SPLUNK_CONFIG":       `C:\ProgramData\Splunk\OpenTelemetry Collector\agent_config.yaml`,
			},
		},
		{
			name: "splunk-config-and-platform-logs",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":         "fakeToken",
				"SPLUNK_CONFIG":               `C:\ProgramData\Splunk\OpenTelemetry Collector\agent_config.yaml`,
				"SPLUNK_PLATFORM_URL":         "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":       "platformToken",
				"SPLUNK_PLATFORM_LOGS_INDEX":  "otel_logs",
				"SPLUNK_SETUP_COLLECTOR_MODE": "agent",
			},
		},
		{
			name: "platform-metrics",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":           "fakeToken",
				"SPLUNK_PLATFORM_URL":           "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":         "platformToken",
				"SPLUNK_PLATFORM_METRICS_INDEX": "otel_metrics",
				"SPLUNK_SETUP_COLLECTOR_MODE":   "agent",
			},
		},
		{
			name: "supervisor-enabled",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":     "fakeToken",
				supervisorEnabledProperty: "true",
			},
		},
		{
			name: "platform-only-supervisor-enabled",
			collectorMSIProperties: map[string]string{
				supervisorEnabledProperty:     "true",
				"SPLUNK_PLATFORM_URL":         "https://splunk.example.com:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":       "platformToken",
				"SPLUNK_PLATFORM_LOGS_INDEX":  "otel_logs",
				"SPLUNK_PLATFORM_OPAMP_TOKEN": "platformOpAMPToken",
			},
			expectedSupervisorEndpoint: "https://splunk.example.com:8089/services/tenant/agent-management/v2/opamp/otel",
		},
		{
			name: "platform-only-supervisor-disabled",
			collectorMSIProperties: map[string]string{
				supervisorEnabledProperty:    "false",
				"SPLUNK_PLATFORM_URL":        "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":      "platformToken",
				"SPLUNK_PLATFORM_LOGS_INDEX": "otel_logs",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// MSI uninstall preserves supervisor_config.yaml because it is user-editable.
			// Remove a config left by an earlier subtest so this case verifies the
			// Platform endpoint generated on a fresh Supervisor start.
			if tt.expectedSupervisorEndpoint != "" {
				supervisorConfigPath := filepath.Join(
					os.Getenv("PROGRAMDATA"), "Splunk", "OpenTelemetry Collector", "supervisor", "supervisor_config.yaml",
				)
				if err := os.Remove(supervisorConfigPath); err != nil && !os.IsNotExist(err) {
					require.NoError(t, err)
				}
			}
			runMsiTest(t, tt, msiInstallerPath)
		})
	}
}

// TestCollectorReconfiguration tests the MSI use to change the settings of an installation of the same version.
func TestCollectorReconfiguration(t *testing.T) {
	msiInstallerPath := getInstallerPath(t)

	tests := []msiTest{
		{
			name: "first-install",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN": "1stInstall",
				"SPLUNK_REALM":        "1st",
			},
			skipUninstall: true,
			skipSvcStop:   true,
		},
		{
			name: "second-install",
			collectorMSIProperties: map[string]string{
				"SPLUNK_SETUP_COLLECTOR_MODE": "gateway",
				"SPLUNK_ACCESS_TOKEN":         "2ndInstall", // codespell:ignore nd
				"SPLUNK_REALM":                "2nd",
				"SPLUNK_MEMORY_TOTAL_MIB":     "256",
				"GODEBUG":                     "fips140=on",
			},
			genericMSIProperties: map[string]string{
				"REINSTALL": "SplunkCollectorConfiguration", // MSI property to reinstall the configuration
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runMsiTest(t, tt, msiInstallerPath)
		})
	}
}

func TestMSILaunchConditions(t *testing.T) {
	msiInstallerPath := getInstallerPath(t)

	tests := []struct {
		name                   string
		collectorMSIProperties map[string]string
		expectedLogMessage     string
	}{
		{
			name: "invalid-custom-environment",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":          "fakeToken",
				"SPLUNK_ENVIRONMENT_VARIABLES": "KEY=value,invalid-entry",
			},
			expectedLogMessage: "SPLUNK_ENVIRONMENT_VARIABLES must contain comma-separated KEY=VALUE entries",
		},
		{
			name: "platform-url-requires-platform-token",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN": "fakeToken",
				"SPLUNK_PLATFORM_URL": "http://localhost:8088/services/collector",
			},
			expectedLogMessage: "SPLUNK_PLATFORM_TOKEN is required when SPLUNK_PLATFORM_URL is set.",
		},
		{
			name: "platform-token-requires-platform-url",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":   "fakeToken",
				"SPLUNK_PLATFORM_TOKEN": "platformToken",
			},
			expectedLogMessage: "SPLUNK_PLATFORM_URL is required when SPLUNK_PLATFORM_TOKEN is set.",
		},
		{
			name: "platform-logs-index-requires-platform-url",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":        "fakeToken",
				"SPLUNK_PLATFORM_LOGS_INDEX": "otel_logs",
			},
			expectedLogMessage: "SPLUNK_PLATFORM_URL is required when SPLUNK_PLATFORM_LOGS_INDEX is set.",
		},
		{
			name: "platform-metrics-index-requires-platform-url",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":           "fakeToken",
				"SPLUNK_PLATFORM_METRICS_INDEX": "otel_metrics",
			},
			expectedLogMessage: "SPLUNK_PLATFORM_URL is required when SPLUNK_PLATFORM_METRICS_INDEX is set.",
		},
		{
			name: "platform-opamp-token-requires-enabled-supervisor",
			collectorMSIProperties: map[string]string{
				"SPLUNK_PLATFORM_URL":         "https://splunk.example.com:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":       "platformToken",
				"SPLUNK_PLATFORM_OPAMP_TOKEN": "platformOpAMPToken",
				supervisorEnabledProperty:     "false",
			},
			expectedLogMessage: "SPLUNK_OPAMP_SUPERVISOR_ENABLED is required when SPLUNK_PLATFORM_OPAMP_TOKEN is set.",
		},
		{
			name: "enabled-supervisor-requires-access-token-or-platform-opamp-token",
			collectorMSIProperties: map[string]string{
				supervisorEnabledProperty: "true",
			},
			expectedLogMessage: "An access token or a Platform URL and SPLUNK_PLATFORM_OPAMP_TOKEN are required to enable the Supervisor.",
		},
		{
			name: "platform-not-supported-in-gateway-mode",
			collectorMSIProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":         "fakeToken",
				"SPLUNK_SETUP_COLLECTOR_MODE": "gateway",
				"SPLUNK_PLATFORM_URL":         "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":       "platformToken",
			},
			expectedLogMessage: "Splunk Platform ingestion is not supported in gateway mode.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runMsiInstallFailureTest(t, msiTest{
				name:                   tt.name,
				collectorMSIProperties: tt.collectorMSIProperties,
			}, msiInstallerPath, tt.expectedLogMessage)
		})
	}
}

func TestExpectedCollectorServiceArgs(t *testing.T) {
	t.Setenv("PROGRAMDATA", `C:\ProgramData`)

	collectorConfigDir := filepath.Join(os.Getenv("PROGRAMDATA"), "Splunk", "OpenTelemetry Collector")
	defaultConfigArg := "--config " + quotedIfRequired(filepath.Join(collectorConfigDir, "agent_config.yaml"))
	logsConfigArg := "--config " + quotedIfRequired(filepath.Join(collectorConfigDir, "splunk_logs_config_windows.yaml"))
	metricsConfigArg := "--config " + quotedIfRequired(filepath.Join(collectorConfigDir, "splunk_metrics_config_windows.yaml"))
	mergeAppendFeatureGateArg := "--feature-gates=confmap.enableMergeAppendOption"
	splunkConfigArg := `--config "C:\custom\config.yaml"`

	tests := []struct {
		name                         string
		msiProperties                map[string]string
		expectedArgs                 string
		expectMergeAppendFeatureGate bool
	}{
		{
			name: "default-config-only",
			msiProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN": "fakeToken",
			},
			expectedArgs: defaultConfigArg,
		},
		{
			name: "default-platform-logs-config-only",
			msiProperties: map[string]string{
				"SPLUNK_PLATFORM_URL":   "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN": "platformToken",
			},
			expectedArgs: logsConfigArg,
		},
		{
			name: "logs-index-config-only",
			msiProperties: map[string]string{
				"SPLUNK_PLATFORM_URL":        "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":      "platformToken",
				"SPLUNK_PLATFORM_LOGS_INDEX": "otel_logs",
			},
			expectedArgs: logsConfigArg,
		},
		{
			name: "metrics-index-config-only",
			msiProperties: map[string]string{
				"SPLUNK_PLATFORM_URL":           "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":         "platformToken",
				"SPLUNK_PLATFORM_METRICS_INDEX": "otel_metrics",
			},
			expectedArgs: metricsConfigArg,
		},
		{
			name: "logs-and-metrics-index-configs",
			msiProperties: map[string]string{
				"SPLUNK_PLATFORM_URL":           "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":         "platformToken",
				"SPLUNK_PLATFORM_LOGS_INDEX":    "otel_logs",
				"SPLUNK_PLATFORM_METRICS_INDEX": "otel_metrics",
			},
			expectedArgs:                 strings.Join([]string{logsConfigArg, metricsConfigArg, mergeAppendFeatureGateArg}, " "),
			expectMergeAppendFeatureGate: true,
		},
		{
			name: "default-and-default-platform-logs-configs",
			msiProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":   "fakeToken",
				"SPLUNK_PLATFORM_URL":   "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN": "platformToken",
			},
			expectedArgs:                 strings.Join([]string{defaultConfigArg, logsConfigArg, mergeAppendFeatureGateArg}, " "),
			expectMergeAppendFeatureGate: true,
		},
		{
			name: "default-and-metrics-index-configs",
			msiProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":           "fakeToken",
				"SPLUNK_PLATFORM_URL":           "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":         "platformToken",
				"SPLUNK_PLATFORM_METRICS_INDEX": "otel_metrics",
			},
			expectedArgs:                 strings.Join([]string{defaultConfigArg, metricsConfigArg, mergeAppendFeatureGateArg}, " "),
			expectMergeAppendFeatureGate: true,
		},
		{
			name: "default-and-logs-and-metrics-index-configs",
			msiProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":           "fakeToken",
				"SPLUNK_PLATFORM_URL":           "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":         "platformToken",
				"SPLUNK_PLATFORM_LOGS_INDEX":    "otel_logs",
				"SPLUNK_PLATFORM_METRICS_INDEX": "otel_metrics",
			},
			expectedArgs:                 strings.Join([]string{defaultConfigArg, logsConfigArg, metricsConfigArg, mergeAppendFeatureGateArg}, " "),
			expectMergeAppendFeatureGate: true,
		},
		{
			// SPLUNK_CONFIG (set by the Puppet/Ansible modules) must be
			// honored and take precedence over the default config.
			name: "splunk-config-overrides-default",
			msiProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN": "fakeToken",
				"SPLUNK_CONFIG":       `C:\custom\config.yaml`,
			},
			expectedArgs: `--config "C:\custom\config.yaml"`,
		},
		{
			name: "splunk-config-with-user-svc-args",
			msiProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN": "fakeToken",
				"COLLECTOR_SVC_ARGS":  "--feature-gates=foo",
				"SPLUNK_CONFIG":       `C:\custom\config.yaml`,
			},
			expectedArgs: `--feature-gates=foo --config "C:\custom\config.yaml"`,
		},
		{
			// SPLUNK_CONFIG is the base config and the platform configs are
			// merged on top of it, same as install.sh --collector-config.
			name: "splunk-config-and-platform-logs",
			msiProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":   "fakeToken",
				"SPLUNK_CONFIG":         `C:\custom\config.yaml`,
				"SPLUNK_PLATFORM_URL":   "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN": "platformToken",
			},
			expectedArgs:                 strings.Join([]string{splunkConfigArg, logsConfigArg, mergeAppendFeatureGateArg}, " "),
			expectMergeAppendFeatureGate: true,
		},
		{
			name: "splunk-config-and-platform-metrics",
			msiProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":           "fakeToken",
				"SPLUNK_CONFIG":                 `C:\custom\config.yaml`,
				"SPLUNK_PLATFORM_URL":           "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":         "platformToken",
				"SPLUNK_PLATFORM_METRICS_INDEX": "otel_metrics",
			},
			expectedArgs:                 strings.Join([]string{splunkConfigArg, metricsConfigArg, mergeAppendFeatureGateArg}, " "),
			expectMergeAppendFeatureGate: true,
		},
		{
			name: "splunk-config-and-platform-logs-and-metrics",
			msiProperties: map[string]string{
				"SPLUNK_ACCESS_TOKEN":           "fakeToken",
				"SPLUNK_CONFIG":                 `C:\custom\config.yaml`,
				"SPLUNK_PLATFORM_URL":           "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN":         "platformToken",
				"SPLUNK_PLATFORM_LOGS_INDEX":    "otel_logs",
				"SPLUNK_PLATFORM_METRICS_INDEX": "otel_metrics",
			},
			expectedArgs:                 strings.Join([]string{splunkConfigArg, logsConfigArg, metricsConfigArg, mergeAppendFeatureGateArg}, " "),
			expectMergeAppendFeatureGate: true,
		},
		{
			name: "splunk-config-and-platform-logs-with-user-svc-args",
			msiProperties: map[string]string{
				"COLLECTOR_SVC_ARGS":    "--feature-gates=foo",
				"SPLUNK_CONFIG":         `C:\custom\config.yaml`,
				"SPLUNK_PLATFORM_URL":   "http://localhost:8088/services/collector",
				"SPLUNK_PLATFORM_TOKEN": "platformToken",
			},
			expectedArgs:                 strings.Join([]string{"--feature-gates=foo", splunkConfigArg, logsConfigArg, mergeAppendFeatureGateArg}, " "),
			expectMergeAppendFeatureGate: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			actualArgs := expectedCollectorServiceArgs(t, tt.msiProperties)
			assert.Equal(t, tt.expectedArgs, actualArgs)
			assert.Equal(
				t,
				tt.expectMergeAppendFeatureGate,
				strings.Contains(actualArgs, mergeAppendFeatureGateArg),
				"merge append feature gate presence does not match expectation",
			)
		})
	}
}

func runMsiTest(t *testing.T, test msiTest, msiInstallerPath string) {
	allMSIProperties := make(map[string]string)
	for key, value := range test.genericMSIProperties {
		allMSIProperties[key] = value
	}
	for key, value := range test.collectorMSIProperties {
		allMSIProperties[key] = value
	}

	// Build the MSI installation arguments and include the MSI properties map.
	installLogFile := filepath.Join(os.TempDir(), "install.log")
	args := []string{"/i", msiInstallerPath, "/qn", "/l*v", installLogFile}
	for key, value := range allMSIProperties {
		// Escape the key and value if they contain spaces or quotes
		// See https://learn.microsoft.com/en-us/windows/win32/msi/command-line-options
		if strings.Contains(value, "\"") || strings.Contains(value, " ") {
			value = strings.ReplaceAll(value, "\"", "\"\"")
			value = "\"" + value + "\""
		}
		args = append(args, key+"="+value)
	}

	// Run the MSI installer
	installCmd := exec.Command("msiexec")
	// msiexec is one of the noticeable exceptions about how to format the parameters,
	// see https://pkg.go.dev/os/exec#Command, so we need to join the args manually.
	cmdLine := strings.Join(args, " ")
	installCmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "msiexec " + cmdLine}
	t.Logf("Install command: %s", installCmd.SysProcAttr.CmdLine)
	err := installCmd.Run()
	if err != nil {
		// Log file is in UTF16 use the proper encoding to get a nice rendering on GH logs
		logFile, errLog := os.Open(installLogFile)
		if errLog != nil {
			t.Logf("Failed to open install log file: %v", errLog)
		} else {
			defer logFile.Close()
			scanner := bufio.NewScanner(transform.NewReader(
				logFile,
				unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder(),
			))
			for scanner.Scan() {
				t.Log(scanner.Text())
			}
			if err := scanner.Err(); err != nil {
				t.Logf("Error reading install log file: %v", err)
			}
		}
		require.Failf(t, "MSI installation failed", "Failed to install the MSI: %v\nArgs: %v", err, args)
	}

	if !test.skipUninstall {
		defer func() {
			// Uninstall the MSI
			uninstallCmd := exec.Command("msiexec")
			uninstallCmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "msiexec /x " + msiInstallerPath + " /qn"}
			errUninstallCmd := uninstallCmd.Run()
			t.Logf("Uninstall command: %s", uninstallCmd.SysProcAttr.CmdLine)
			require.NoError(t, errUninstallCmd, "Failed to uninstall the MSI: %v", errUninstallCmd)
		}()
	}

	// Verify the service
	scm, err := mgr.Connect()
	require.NoError(t, err)
	defer scm.Disconnect()

	service, err := scm.OpenService("splunk-otel-collector")
	require.NoError(t, err)
	defer service.Close()

	if !test.skipSvcStart {
		startServiceIfStopped(t, service)
	}
	if !test.skipSvcStop {
		defer func() {
			_, err = service.Control(svc.Stop)
			require.NoError(t, err)

			require.Eventually(t, func() bool {
				status, err := service.Query()
				require.NoError(t, err)
				return status.State == svc.Stopped
			}, 10*time.Second, 500*time.Millisecond, "Failed to stop the service")
		}()
	}

	// Wait for the service to reach the running state
	require.Eventually(t, func() bool {
		status, err := service.Query()
		require.NoError(t, err)
		return status.State == svc.Running
	}, 10*time.Second, 500*time.Millisecond, "Failed to start the service")

	svcConfig, err := service.Config()
	require.NoError(t, err, "Failed to get service configuration")

	assertServiceConfiguration(t, test.collectorMSIProperties, test.expectedCustomEnvVars, svcConfig)
	if test.expectedSupervisorEndpoint != "" {
		supervisorConfigPath := filepath.Join(
			os.Getenv("PROGRAMDATA"), "Splunk", "OpenTelemetry Collector", "supervisor", "supervisor_config.yaml",
		)
		supervisorConfig, err := os.ReadFile(supervisorConfigPath)
		require.NoError(t, err)
		assert.Contains(t, string(supervisorConfig), test.expectedSupervisorEndpoint)
	}
}

func startServiceIfStopped(t *testing.T, service *mgr.Service) {
	status, err := service.Query()
	require.NoError(t, err)
	if status.State == svc.Running {
		return
	}

	err = service.Start()
	require.NoError(t, err)
}

func runMsiInstallFailureTest(t *testing.T, test msiTest, msiInstallerPath, expectedLogMessage string) {
	allMSIProperties := make(map[string]string)
	for key, value := range test.genericMSIProperties {
		allMSIProperties[key] = value
	}
	for key, value := range test.collectorMSIProperties {
		allMSIProperties[key] = value
	}

	installLogFile := filepath.Join(os.TempDir(), "install.log")
	args := []string{"/i", msiInstallerPath, "/qn", "/l*v", installLogFile}
	for key, value := range allMSIProperties {
		if strings.Contains(value, "\"") || strings.Contains(value, " ") {
			value = strings.ReplaceAll(value, "\"", "\"\"")
			value = "\"" + value + "\""
		}
		args = append(args, key+"="+value)
	}

	installCmd := exec.Command("msiexec")
	cmdLine := strings.Join(args, " ")
	installCmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "msiexec " + cmdLine}
	t.Logf("Install command: %s", installCmd.SysProcAttr.CmdLine)

	err := installCmd.Run()
	require.Error(t, err, "MSI installation should fail")

	installLog := readInstallLog(t, installLogFile)
	assert.Contains(t, installLog, expectedLogMessage)
}

func assertServiceConfiguration(t *testing.T, msiProperties, expectedCustomEnvVars map[string]string, svcConfig mgr.Config) {
	programDataDir := os.Getenv("PROGRAMDATA")
	require.NotEmpty(t, programDataDir, "PROGRAMDATA environment variable is not set")
	programFilesDir := os.Getenv("PROGRAMFILES")
	require.NotEmpty(t, programFilesDir, "PROGRAMFILES environment variable is not set")
	installDir := filepath.Join(programFilesDir, "Splunk", "OpenTelemetry Collector")
	for _, executable := range []string{"otelcol.exe", "otelcollauncher.exe", "opampsupervisor.exe"} {
		assert.FileExists(t, filepath.Join(installDir, executable))
	}

	installRealm := optionalInstallPropertyOrDefault(msiProperties, "SPLUNK_REALM", "us0")
	ingestURL := optionalInstallPropertyOrDefault(msiProperties, "SPLUNK_INGEST_URL", "https://ingest."+installRealm+".observability.splunkcloud.com")
	installMode, ok := msiProperties["SPLUNK_SETUP_COLLECTOR_MODE"]
	if !ok {
		installMode = "agent"
	}

	configFileName := installMode + "_config.yaml"
	collectorProgramDataDir := filepath.Join(programDataDir, "Splunk", "OpenTelemetry Collector")
	configFileFullName := filepath.Join(collectorProgramDataDir, configFileName)
	assert.FileExists(t, configFileFullName)
	assert.NoFileExists(t, filepath.Join(programFilesDir, "Splunk", "OpenTelemetry Collector", configFileName))
	if msiProperties["SPLUNK_PLATFORM_URL"] != "" {
		logsConfigFileName := "splunk_logs_config_windows.yaml"
		assert.FileExists(t, filepath.Join(programDataDir, "Splunk", "OpenTelemetry Collector", logsConfigFileName))
		assert.NoFileExists(t, filepath.Join(programFilesDir, "Splunk", "OpenTelemetry Collector", logsConfigFileName))
		metricsConfigFileName := "splunk_metrics_config_windows.yaml"
		assert.FileExists(t, filepath.Join(programDataDir, "Splunk", "OpenTelemetry Collector", metricsConfigFileName))
		assert.NoFileExists(t, filepath.Join(programFilesDir, "Splunk", "OpenTelemetry Collector", metricsConfigFileName))
	}

	expectedEnvVars := map[string]string{
		"SPLUNK_ACCESS_TOKEN": msiProperties["SPLUNK_ACCESS_TOKEN"], // Required install property for a successful start of the service
		"SPLUNK_REALM":        installRealm,
		"SPLUNK_API_URL":      optionalInstallPropertyOrDefault(msiProperties, "SPLUNK_API_URL", "https://api."+installRealm+".observability.splunkcloud.com"),
		"SPLUNK_INGEST_URL":   ingestURL,
		"SPLUNK_HEC_URL":      ingestURL + "/v1/log",
		"SPLUNK_HEC_TOKEN":    optionalInstallPropertyOrDefault(msiProperties, "SPLUNK_HEC_TOKEN", msiProperties["SPLUNK_ACCESS_TOKEN"]),
	}
	if memoryTotalMib, ok := msiProperties["SPLUNK_MEMORY_TOTAL_MIB"]; ok {
		expectedEnvVars["SPLUNK_MEMORY_TOTAL_MIB"] = memoryTotalMib
	}
	if goDebug, ok := msiProperties["GODEBUG"]; ok {
		expectedEnvVars["GODEBUG"] = goDebug
	}
	for _, key := range []string{
		"GOMEMLIMIT",
		"SPLUNK_GATEWAY_URL",
		"SPLUNK_LISTEN_INTERFACE",
		"SPLUNK_MEMORY_LIMIT_MIB",
		"SPLUNK_PLATFORM_URL",
		"SPLUNK_PLATFORM_TOKEN",
		"SPLUNK_PLATFORM_OPAMP_TOKEN",
		"SPLUNK_PLATFORM_LOGS_INDEX",
		"SPLUNK_PLATFORM_METRICS_INDEX",
		supervisorEnabledProperty,
	} {
		if value, ok := msiProperties[key]; ok {
			expectedEnvVars[key] = value
		}
	}

	// Verify the environment variables set for the service
	for key, value := range expectedCustomEnvVars {
		expectedEnvVars[key] = value
	}
	svcEnvVars := getServiceEnvVars(t, "splunk-otel-collector")
	assert.Equal(t, expectedEnvVars, svcEnvVars)

	assert.Equal(t, expectedServiceCommand(t, expectedCollectorServiceArgs(t, msiProperties)), svcConfig.BinaryPathName)

	if msiProperties[supervisorEnabledProperty] == "true" {
		supervisorDir := filepath.Join(programDataDir, "Splunk", "OpenTelemetry Collector", "supervisor")
		require.Eventually(t, func() bool {
			_, configErr := os.Stat(filepath.Join(supervisorDir, "supervisor_config.yaml"))
			_, runtimeConfigErr := os.Stat(filepath.Join(supervisorDir, "supervisor_runtime_config.yaml"))
			return configErr == nil && runtimeConfigErr == nil
		}, 10*time.Second, 500*time.Millisecond, "Supervisor configuration files were not created")
	}

	expectedServiceAccount := virtualServiceAccount
	if msiProperties["SPLUNK_SERVICE_ACCOUNT_TYPE"] == "localsystem" {
		expectedServiceAccount = localSystemServiceAccount
	}
	assert.Equal(t, expectedServiceAccount, svcConfig.ServiceStartName)

	assertCollectorDirectoryAcl(t, installDir, "", "")
	assertCollectorDirectoryAcl(t, collectorProgramDataDir, "", "")
	if expectedServiceAccount == virtualServiceAccount {
		assertCollectorDirectoryAcl(t, installDir, virtualServiceAccount, "ReadAndExecute")
		assertCollectorDirectoryAcl(t, collectorProgramDataDir, virtualServiceAccount, "ReadAndExecute")
		assertCollectorDirectoryAcl(t, filepath.Join(collectorProgramDataDir, "FileStorage"), virtualServiceAccount, "Modify")
		assertCollectorDirectoryAcl(t, filepath.Join(collectorProgramDataDir, "FileStorage", "Temp"), virtualServiceAccount, "Modify")
		assertCollectorDirectoryAcl(t, filepath.Join(collectorProgramDataDir, "supervisor"), virtualServiceAccount, "Modify")
	}
}

func assertCollectorDirectoryAcl(t *testing.T, path, account, rights string) {
	t.Helper()

	output, err := exec.Command("icacls", path).CombinedOutput()
	require.NoErrorf(t, err, "Failed to read Collector directory ACL for %q: %s", path, output)

	acl := string(output)
	if account == "" {
		assert.NotContainsf(t, acl, "(I)", "Collector directory ACL for %q should be protected: %s", path, acl)
		return
	}

	expectedRight := map[string]string{
		"ReadAndExecute": "(RX)",
		"Modify":         "(M)",
	}[rights]
	require.NotEmptyf(t, expectedRight, "Unsupported expected ACL right %q", rights)

	for _, rule := range strings.Split(acl, "\n") {
		if strings.Contains(strings.ToLower(rule), strings.ToLower(account)) {
			assert.Containsf(t, rule, expectedRight, "Collector directory ACL for %q should grant %s %s: %s", path, account, rights, acl)
			return
		}
	}

	require.Failf(t, "Service account ACL is missing", "Collector directory ACL for %q should grant %s %s: %s", path, account, rights, acl)
}

func optionalInstallPropertyOrDefault(msiProperties map[string]string, key, defaultValue string) string {
	value, ok := msiProperties[key]
	if !ok {
		return defaultValue
	}
	return value
}

func getServiceEnvVars(t *testing.T, serviceName string) map[string]string {
	// Read the Environment set in the registry for the service.
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, "SYSTEM\\CurrentControlSet\\Services\\"+serviceName, registry.QUERY_VALUE)
	require.NoError(t, err)
	defer key.Close()

	svcEnv, _, err := key.GetStringsValue("Environment")
	require.NoError(t, err)

	envVars := make(map[string]string)
	for _, envVar := range svcEnv {
		parts := strings.SplitN(envVar, "=", 2)
		require.Len(t, parts, 2)
		assert.NotContains(t, envVars, parts[0], "Duplicate service environment variable %q", parts[0])
		envVars[parts[0]] = parts[1]
	}

	return envVars
}

func readInstallLog(t *testing.T, installLogFile string) string {
	logFile, err := os.Open(installLogFile)
	require.NoError(t, err, "Failed to open install log file")
	defer logFile.Close()

	var logLines []string
	scanner := bufio.NewScanner(transform.NewReader(
		logFile,
		unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewDecoder(),
	))
	for scanner.Scan() {
		logLines = append(logLines, scanner.Text())
	}
	require.NoError(t, scanner.Err(), "Error reading install log file")

	return strings.Join(logLines, "\n")
}

func getInstallerPath(t *testing.T) string {
	msiInstallerPath := os.Getenv("MSI_COLLECTOR_PATH")
	require.NotEmpty(t, msiInstallerPath, "MSI_COLLECTOR_PATH environment variable is not set")
	_, err := os.Stat(msiInstallerPath)
	require.NoError(t, err)
	if strings.Contains(msiInstallerPath, " ") {
		msiInstallerPath = "\"" + msiInstallerPath + "\""
	}
	return msiInstallerPath
}

func expectedCollectorServiceArgs(t *testing.T, msiProperties map[string]string) string {
	programDataDir := os.Getenv("PROGRAMDATA")
	require.NotEmpty(t, programDataDir, "PROGRAMDATA environment variable is not set")

	collectorServiceArgs := optionalInstallPropertyOrDefault(msiProperties, "COLLECTOR_SVC_ARGS", "")
	collectorServiceArgs = strings.Trim(collectorServiceArgs, "\"")
	collectorServiceArgs = strings.ReplaceAll(collectorServiceArgs, "\"\"", "\"")

	splunkConfig := msiProperties["SPLUNK_CONFIG"]
	if splunkConfig != "" {
		collectorServiceArgs = appendServiceArg(collectorServiceArgs, `--config "`+splunkConfig+`"`)
	} else if msiProperties["SPLUNK_ACCESS_TOKEN"] != "" {
		installMode := optionalInstallPropertyOrDefault(msiProperties, "SPLUNK_SETUP_COLLECTOR_MODE", "agent")
		configFileFullName := filepath.Join(programDataDir, "Splunk", "OpenTelemetry Collector", installMode+"_config.yaml")
		collectorServiceArgs = appendServiceArg(collectorServiceArgs, "--config "+quotedIfRequired(configFileFullName))
	}

	logsEnabled := msiProperties["SPLUNK_PLATFORM_URL"] != "" &&
		(msiProperties["SPLUNK_PLATFORM_LOGS_INDEX"] != "" || msiProperties["SPLUNK_PLATFORM_METRICS_INDEX"] == "")
	metricsEnabled := msiProperties["SPLUNK_PLATFORM_URL"] != "" && msiProperties["SPLUNK_PLATFORM_METRICS_INDEX"] != ""
	mergeConfigsEnabled := msiProperties["SPLUNK_PLATFORM_URL"] != "" &&
		(msiProperties["SPLUNK_ACCESS_TOKEN"] != "" || splunkConfig != "" || (logsEnabled && metricsEnabled))

	if logsEnabled {
		logsConfigFileFullName := filepath.Join(programDataDir, "Splunk", "OpenTelemetry Collector", "splunk_logs_config_windows.yaml")
		collectorServiceArgs = appendServiceArg(collectorServiceArgs, "--config "+quotedIfRequired(logsConfigFileFullName))
	}

	if metricsEnabled {
		metricsConfigFileFullName := filepath.Join(programDataDir, "Splunk", "OpenTelemetry Collector", "splunk_metrics_config_windows.yaml")
		collectorServiceArgs = appendServiceArg(collectorServiceArgs, "--config "+quotedIfRequired(metricsConfigFileFullName))
	}

	if mergeConfigsEnabled {
		collectorServiceArgs = appendServiceArg(collectorServiceArgs, "--feature-gates=confmap.enableMergeAppendOption")
	}

	return collectorServiceArgs
}

func appendServiceArg(collectorServiceArgs, arg string) string {
	if collectorServiceArgs == "" {
		return arg
	}
	return collectorServiceArgs + " " + arg
}

func expectedServiceCommand(t *testing.T, collectorServiceArgs string) string {
	programFilesDir := os.Getenv("PROGRAMFILES")
	require.NotEmpty(t, programFilesDir, "PROGRAMFILES environment variable is not set")

	collectorDir := filepath.Join(programFilesDir, "Splunk", "OpenTelemetry Collector")
	collectorExe := filepath.Join(collectorDir, "otelcollauncher.exe")

	if collectorServiceArgs == "" {
		return quotedIfRequired(collectorExe)
	}

	return quotedIfRequired(collectorExe) + " " + collectorServiceArgs
}

func quotedIfRequired(s string) string {
	if strings.Contains(s, "\"") || strings.Contains(s, " ") {
		s = strings.ReplaceAll(s, "\"", "\"\"")
		return "\"" + s + "\""
	}
	return s
}
