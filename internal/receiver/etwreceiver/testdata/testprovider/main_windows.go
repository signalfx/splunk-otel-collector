// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

// This executable emits the record shapes used by the otel-arrow ETW tests.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"net"
	"os"
	"regexp"
	"time"

	"github.com/Microsoft/go-winio/pkg/etw"
)

const keyword = 1

type variant struct {
	Provider string `json:"provider"`
	Event    string `json:"event"`
	GUID     string `json:"guid"`
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() (result error) {
	scenario := flag.String("case", "host", "host or containers")
	runID := flag.String("run-id", "", "a unique marker for this test run")
	origin := flag.String("origin", "host", "host or container")
	describe := flag.Bool("describe", false, "print provider identities as JSON")
	flag.Parse()

	if !regexp.MustCompile("^[a-z0-9]{1,32}$").MatchString(*runID) {
		return errors.New("-run-id must contain 1 to 32 lowercase letters or digits")
	}

	var variants []variant
	switch *scenario {
	case "host":
		if *origin != "host" {
			return errors.New("the host case requires -origin host")
		}
		variants = []variant{
			{Provider: "OtapEtwE2E.Dynamic." + *runID, Event: "E2eDynamicEvent"},
			{Provider: "OtapEtwE2E.GuidDynamic." + *runID, Event: "E2eGuidDynamicEvent"},
			{Provider: "OtapEtwE2E.Static", Event: "E2eStaticEvent"},
		}
	case "containers":
		if *origin != "host" && *origin != "container" {
			return errors.New("-origin must be host or container")
		}
		variants = []variant{
			{Provider: "OtapEtwE2E.Silo.Static", Event: "SiloStaticEvent"},
			{Provider: "OtapEtwE2E.Silo.Dynamic." + *runID, Event: "SiloDynamicEvent"},
			{Provider: "OtapEtwE2E.Silo.Control." + *runID, Event: "SiloControlEvent"},
		}
	default:
		return errors.New("-case must be host or containers")
	}

	providers := make([]*etw.Provider, 0, len(variants))
	defer func() {
		for _, provider := range providers {
			result = errors.Join(result, provider.Close())
		}
	}()
	for i := range variants {
		provider, err := etw.NewProvider(variants[i].Provider, nil)
		if err != nil {
			return fmt.Errorf("register %s: %w", variants[i].Provider, err)
		}
		providers = append(providers, provider)
		variants[i].GUID = provider.ID.String()
	}
	if *describe {
		return json.NewEncoder(os.Stdout).Encode(variants)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if *scenario == "host" {
		if err := emitHost(ctx, providers, variants, *runID); err != nil {
			return err
		}
	} else if err := emitContainerCase(ctx, providers, variants, *runID, *origin); err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(os.Getpid())
}

func emitHost(ctx context.Context, providers []*etw.Provider, variants []variant, runID string) error {
	if err := waitForProvider(ctx, providers...); err != nil {
		return err
	}
	// The fixed provider in this fixture models the upstream static schema
	// while using the same runtime Go writer as the dynamic providers.
	fields := []etw.FieldOpt{
		etw.StringField("run_id", runID),
		etw.Uint32Field("MyAnswer", 42),
		etw.Uint64Field("MyBigCount", 1_000_000_000_001),
		etw.Int32Field("MyDelta", -7),
		etw.Float64Field("MyPi", math.Pi),
		etw.BoolField("MyBool", true),
		etw.StringField("MyMessage", "hello-from-test"),
		etw.StringField("MyWideMessage", "wide☃"),
		etw.Time("MyFiletime", time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)),
		etw.Struct("MyNested", etw.Uint32Field("NestedAnswer", 99), etw.StringField("NestedMessage", "nested-from-dynamic")),
	}
	for i, provider := range providers {
		if err := write(provider, variants[i].Event, etw.LevelInfo, fields); err != nil {
			return err
		}
	}
	return nil
}

func emitContainerCase(ctx context.Context, providers []*etw.Provider, variants []variant, runID, origin string) error {
	static, dynamic, control := providers[0], providers[1], providers[2]
	inContainer := origin == "container"
	if inContainer {
		if err := waitForProvider(ctx, static, dynamic); err != nil {
			return err
		}
		if control.IsEnabledForLevelAndKeywords(etw.LevelInfo, keyword) {
			return errors.New("the host-only control provider was enabled inside the container")
		}
	} else if err := waitForProvider(ctx, dynamic, control); err != nil {
		return err
	}
	if dynamic.IsEnabledForLevelAndKeywords(etw.LevelVerbose, keyword) {
		return errors.New("the dynamic provider was enabled at verbose level")
	}
	for seq := uint32(0); seq < 3; seq++ {
		fields := []etw.FieldOpt{etw.StringField("run_id", runID), etw.StringField("origin", origin), etw.Uint32Field("seq", seq)}
		if err := write(control, variants[2].Event, etw.LevelInfo, fields); err != nil {
			return err
		}
		if err := write(dynamic, "SiloDynamicVerboseEvent", etw.LevelVerbose, fields); err != nil {
			return err
		}
		if err := write(dynamic, variants[1].Event, etw.LevelInfo, fields); err != nil {
			return err
		}
		if inContainer {
			if err := write(static, variants[0].Event, etw.LevelInfo, fields); err != nil {
				return err
			}
		}
	}
	if inContainer {
		lookupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// The isolated lookup may fail. Windows still emits DNS Client
		// telemetry for its unique query name.
		_, _ = net.DefaultResolver.LookupHost(lookupCtx, "otap-etw-silo-"+runID+".invalid")
	}
	return nil
}

func waitForProvider(ctx context.Context, providers ...*etw.Provider) error {
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for _, provider := range providers {
		for !provider.IsEnabledForLevelAndKeywords(etw.LevelInfo, keyword) {
			select {
			case <-ctx.Done():
				return fmt.Errorf("provider %s was not enabled: %w", provider.ID, ctx.Err())
			case <-ticker.C:
			}
		}
	}
	return nil
}

func write(provider *etw.Provider, name string, level etw.Level, fields []etw.FieldOpt) error {
	opts := []etw.EventOpt{etw.WithLevel(level), etw.WithKeyword(keyword)}
	if err := provider.WriteEvent(name, opts, fields); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	return nil
}
