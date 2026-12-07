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

// Program otelcol is the OpenTelemetry Collector that collects stats
// and traces and exports to a configured backend.
package otelcol

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log"
	"os"

	flag "github.com/spf13/pflag"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/otelcol"
	"go.uber.org/zap"

	"github.com/signalfx/splunk-otel-collector/internal/components"
	"github.com/signalfx/splunk-otel-collector/internal/configconverter"
	"github.com/signalfx/splunk-otel-collector/internal/confmapprovider/configsource"
	"github.com/signalfx/splunk-otel-collector/internal/modularinput"
	"github.com/signalfx/splunk-otel-collector/internal/settings"
	"github.com/signalfx/splunk-otel-collector/internal/version"
)

const modularinputStanzaPrefix = "Splunk_TA_otel://"

//go:embed ta_scheme.xml
var modularInputSchemeXML string

var (
	// Function variables to facilitate testing
	stdinReader  io.Reader = os.Stdin
	stdoutWriter io.Writer = os.Stdout
	exitFn                 = os.Exit
)

// RunOptions configures Collector settings that can vary across distributions.
type RunOptions struct {
	ProviderFactories       []confmap.ProviderFactory // Factories appended after the Collector's default providers.
	ReplaceDefaultProviders bool                      // Replaces the default providers with ProviderFactories.
	BuildInfo               *component.BuildInfo      // Overrides the default Collector build information when non-nil.
}

// RunFromCmdLine parses command-line arguments and starts the configured Collector.
func RunFromCmdLine(args []string, runFunc func(otelcol.CollectorSettings) error) {
	RunFromCmdLineWithOptions(args, components.Get, RunOptions{}, runFunc)
}

// RunFromCmdLineWithFactories starts the Collector using the supplied component factories.
func RunFromCmdLineWithFactories(
	args []string,
	factoriesFunc func() (otelcol.Factories, error),
	runFunc func(otelcol.CollectorSettings) error,
) {
	RunFromCmdLineWithOptions(args, factoriesFunc, RunOptions{}, runFunc)
}

// RunFromCmdLineWithOptions starts the Collector with distribution-specific component and provider factories.
func RunFromCmdLineWithOptions(
	args []string,
	factoriesFunc func() (otelcol.Factories, error),
	options RunOptions,
	runFunc func(otelcol.CollectorSettings) error,
) {
	// TODO: Use same format as the collector
	log.SetFlags(log.Ldate | log.Ltime | log.Lshortfile)

	// Handle the cases of running as a TA
	args, taRunMode, err := modularinput.HandleLaunchAsTA(args, stdinReader, modularinputStanzaPrefix, modularInputSchemeXML, validateTAArguments)
	if taRunMode != modularinput.NotTARunMode {
		log.SetFlags(0)
		log.SetOutput(os.Stderr)
	}
	if err != nil {
		log.Fatalf("ERROR checking launch as TA modular input: %v", err)
	}
	if taRunMode == modularinput.IntrospectionTARunMode {
		// Introspection mode is used by Splunk to get the modular input scheme XML.
		// modularinput.HandleLaunchAsTA will have already written the scheme XML to stdout, so just exit successfully.
		exitFn(0)
		return
	}

	collectorSettings, err := settings.New(args[1:])
	if err != nil {
		if taRunMode == modularinput.ValidationTARunMode {
			if writeErr := modularinput.WriteValidationError(stdoutWriter, err.Error()); writeErr != nil {
				log.Printf("ERROR writing validation error: %v\n", writeErr)
			}
			exitFn(1)
			return
		}
		// Exit if --help flag was supplied and usage help was displayed.
		if errors.Is(err, flag.ErrHelp) {
			exitFn(0)
			return
		}

		log.Fatalf(`invalid settings detected: %v. Use "--help" to show valid usage`, err)
	}

	telemetryHook := configsource.NewTelemetryHook()
	confMapConverterFactories := collectorSettings.ConfMapConverterFactories()
	dryRun := configconverter.NewDryRun(collectorSettings.IsDryRun(), confMapConverterFactories)
	expvarConverter := configconverter.GetExpvarConverter()
	confMapConverterFactories = append(confMapConverterFactories,
		configconverter.ConverterFactoryFromConverter(dryRun),
		configconverter.ConverterFactoryFromFunc(configconverter.InjectConfigSourceTelemetryExtension),
		configconverter.ConverterFactoryFromFunc(configconverter.RemoveSplunkOpAMPIfFeatureGateDisabled),
		configconverter.ConverterFactoryFromConverter(expvarConverter)) // `expvarConverter` must be last to expose the effective config correctly

	configSourceProvider := configsource.New(zap.NewNop(), []configsource.Hook{expvarConverter, dryRun, telemetryHook})

	var providerFactories []confmap.ProviderFactory
	if !options.ReplaceDefaultProviders {
		providerFactories = append(providerFactories, collectorSettings.ConfMapProviderFactories()...)
	}
	providerFactories = append(providerFactories, options.ProviderFactories...)
	for i, pf := range providerFactories {
		providerFactories[i] = configSourceProvider.Wrap(pf)
	}

	serviceSettings := otelcol.CollectorSettings{
		BuildInfo: buildInfo(options),
		Factories: func() (otelcol.Factories, error) {
			var factoryErr error
			var factorySet otelcol.Factories

			factorySet, factoryErr = factoriesFunc()
			if factoryErr != nil {
				return otelcol.Factories{}, factoryErr
			}

			return components.ApplyTARunnerFeatureGate(factorySet), nil
		},
		ConfigProviderSettings: otelcol.ConfigProviderSettings{
			ResolverSettings: confmap.ResolverSettings{
				URIs:               collectorSettings.ResolverURIs(),
				ProviderFactories:  providerFactories,
				ConverterFactories: confMapConverterFactories,
			},
		},
	}

	allArgs := args[:1]
	allArgs = append(allArgs, collectorSettings.ColCoreArgs()...)
	os.Args = allArgs
	if err = runFunc(serviceSettings); err != nil {
		if taRunMode == modularinput.ValidationTARunMode {
			if writeErr := modularinput.WriteValidationError(stdoutWriter, err.Error()); writeErr != nil {
				log.Printf("ERROR writing validation error: %v\n", writeErr)
			}
			exitFn(1)
			return
		}
		log.Fatal(err)
	}
}

func buildInfo(options RunOptions) component.BuildInfo {
	if options.BuildInfo != nil {
		return *options.BuildInfo
	}

	return component.BuildInfo{
		Command: "otelcol",
		Version: version.Version,
	}
}

// validateTAArguments validates the modular input parameters sent by Splunk
// when running as a TA with the argument '--validate-arguments'.
// It sets args[1] to "validate" so the collector runs in validate sub-command mode.
func validateTAArguments(_ *modularinput.ValidationItems, args []string) ([]string, error) {
	args[1] = "validate"
	return args, nil
}

var otelcolCmdTestCtx context.Context // Use to control termination during tests.

// RunInteractive starts the Collector in interactive mode.
func RunInteractive(settings otelcol.CollectorSettings) error {
	cmd := otelcol.NewCommand(settings)
	if otelcolCmdTestCtx != nil {
		cmd.SetContext(otelcolCmdTestCtx)
	}
	if err := cmd.Execute(); err != nil {
		return fmt.Errorf("application run finished with error: %w", err)
	}

	return nil
}
