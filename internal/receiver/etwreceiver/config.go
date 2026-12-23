// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

package etwreceiver

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"go.opentelemetry.io/collector/confmap"
)

const (
	defaultSessionName = "OtelCollectorETW"
	defaultMaxSize     = 512
	defaultMaxDuration = 100 * time.Millisecond
	maxEventIDs        = 64
)

// Config contains the settings for one ETW receiver instance.
type Config struct {
	SessionName *string          `mapstructure:"session_name,omitempty"`
	Session     SessionConfig    `mapstructure:"session"`
	Providers   []ProviderConfig `mapstructure:"providers,omitempty"`
	Batching    BatchConfig      `mapstructure:"batching"`
}

// SessionConfig configures how the receiver opens an ETW session.
type SessionConfig struct {
	OnConflict *string `mapstructure:"on_conflict,omitempty"`
	Mode       string  `mapstructure:"mode"`
}

// ProviderConfig selects a provider and its ETW filters.
type ProviderConfig struct {
	Name               *string  `mapstructure:"name,omitempty"`
	GUID               *string  `mapstructure:"guid,omitempty"`
	Kind               string   `mapstructure:"kind,omitempty"`
	Level              string   `mapstructure:"level,omitempty"`
	EventIDs           []uint16 `mapstructure:"event_ids,omitempty"`
	Keywords           uint64   `mapstructure:"keywords,omitempty"`
	EnableInContainers bool     `mapstructure:"enable_in_containers,omitempty"`
}

// BatchConfig sets the maximum number of records and age of a pending batch.
type BatchConfig struct {
	MaxSize     uint16        `mapstructure:"max_size"`
	MaxDuration time.Duration `mapstructure:"max_duration"`
}

type runtimeConfig struct {
	SessionName string
	Mode        string
	OnConflict  string
	Providers   []runtimeProvider
	Batching    BatchConfig
}

type runtimeProvider struct {
	Name               string
	GUID               string
	Kind               string
	EventIDs           []uint16
	Keywords           uint64
	Level              uint8
	EnableInContainers bool
}

func defaultConfig() *Config {
	return &Config{
		Session: SessionConfig{Mode: "standard"},
		Batching: BatchConfig{
			MaxSize:     defaultMaxSize,
			MaxDuration: defaultMaxDuration,
		},
	}
}

// Unmarshal overlays settings on the receiver defaults and distinguishes omitted names.
func (c *Config) Unmarshal(conf *confmap.Conf) error {
	type configWithoutUnmarshal Config
	decoded := configWithoutUnmarshal(*defaultConfig())
	if err := conf.Unmarshal(&decoded); err != nil {
		return err
	}
	if conf.IsSet("session_name") && decoded.SessionName == nil {
		return errors.New("session_name must be a nonblank string")
	}
	if conf.IsSet("session::on_conflict") && decoded.Session.OnConflict == nil {
		return errors.New("session.on_conflict must be replace or fail")
	}
	*c = Config(decoded)
	return nil
}

// Unmarshal checks the size before converting it to the receiver's record count.
func (b *BatchConfig) Unmarshal(conf *confmap.Conf) error {
	decoded := struct {
		MaxSize     any           `mapstructure:"max_size"`
		MaxDuration time.Duration `mapstructure:"max_duration"`
	}{MaxSize: defaultMaxSize, MaxDuration: defaultMaxDuration}
	if err := conf.Unmarshal(&decoded); err != nil {
		return err
	}
	maxSize, err := readUint(decoded.MaxSize, 16, false)
	if err != nil || maxSize == 0 {
		return errors.New("max_size must be an integer from 1 through 65535")
	}
	*b = BatchConfig{MaxSize: uint16(maxSize), MaxDuration: decoded.MaxDuration} // #nosec G115 -- readUint bounds max_size to 16 bits.
	return nil
}

// Unmarshal checks keyword masks and event IDs before converting them to native widths.
func (p *ProviderConfig) Unmarshal(conf *confmap.Conf) error {
	decoded := struct {
		Name               *string `mapstructure:"name"`
		GUID               *string `mapstructure:"guid"`
		Kind               string  `mapstructure:"kind"`
		Level              string  `mapstructure:"level"`
		Keywords           any     `mapstructure:"keywords"`
		EventIDs           []any   `mapstructure:"event_ids"`
		EnableInContainers bool    `mapstructure:"enable_in_containers"`
	}{Level: "information"}
	if err := conf.Unmarshal(&decoded); err != nil {
		return err
	}
	if (conf.IsSet("name") && decoded.Name == nil) || (conf.IsSet("guid") && decoded.GUID == nil) {
		return errors.New("name or guid must be a nonblank string")
	}
	if conf.IsSet("kind") && decoded.Kind == "" {
		return errors.New("kind must be manifest or tracelogging when set")
	}
	if decoded.Level == "" {
		return errors.New("level must be a named ETW level")
	}
	var keywords uint64
	if conf.IsSet("keywords") {
		var err error
		keywords, err = readUint(decoded.Keywords, 64, true)
		if err != nil {
			return fmt.Errorf("keywords must be a 64-bit unsigned integer or a hexadecimal mask: %w", err)
		}
	}
	var eventIDs []uint16
	if conf.IsSet("event_ids") {
		eventIDs = make([]uint16, 0, len(decoded.EventIDs))
		for i, value := range decoded.EventIDs {
			id, err := readUint(value, 16, false)
			if err != nil {
				return fmt.Errorf("event_ids[%d] must be a 16-bit unsigned integer: %w", i, err)
			}
			eventIDs = append(eventIDs, uint16(id)) // #nosec G115 -- readUint bounds event IDs to 16 bits.
		}
	}
	*p = ProviderConfig{
		Name: decoded.Name, GUID: decoded.GUID, Kind: decoded.Kind, Level: decoded.Level,
		Keywords: keywords, EventIDs: eventIDs, EnableInContainers: decoded.EnableInContainers,
	}
	return nil
}

// Validate checks settings independent of the Collector instance name and platform.
func (c *Config) Validate() error {
	_, err := c.effectiveConfig("")
	return err
}

func (c *Config) effectiveConfig(instanceName string) (runtimeConfig, error) {
	if c == nil {
		c = defaultConfig()
	}
	mode := c.Session.Mode
	if mode != "standard" && mode != "attach" {
		return runtimeConfig{}, errors.New("session.mode must be standard or attach")
	}
	var name string
	switch {
	case c.SessionName != nil:
		name = *c.SessionName
	case mode == "standard" && instanceName == "":
		name = defaultSessionName
	default:
		return runtimeConfig{}, errors.New("session_name is required for a named receiver or attach mode")
	}
	if strings.TrimSpace(name) == "" || strings.ContainsRune(name, 0) || len(utf16.Encode([]rune(name))) > 1024 {
		return runtimeConfig{}, errors.New("session_name must be a nonblank ETW name of up to 1024 UTF-16 code units without NUL")
	}
	if mode == "standard" && strings.EqualFold(name, "NT Kernel Logger") {
		return runtimeConfig{}, errors.New("session_name NT Kernel Logger is reserved for the kernel logger")
	}
	if c.Batching.MaxSize == 0 || c.Batching.MaxDuration <= 0 {
		return runtimeConfig{}, errors.New("batching requires positive max_size and max_duration")
	}
	if mode == "attach" {
		if c.Session.OnConflict != nil || len(c.Providers) > 0 {
			return runtimeConfig{}, errors.New("attach mode cannot configure providers or session.on_conflict")
		}
		return runtimeConfig{SessionName: name, Mode: mode, Batching: c.Batching}, nil
	}
	conflict := "replace"
	if c.Session.OnConflict != nil {
		conflict = *c.Session.OnConflict
	}
	if conflict != "replace" && conflict != "fail" {
		return runtimeConfig{}, errors.New("session.on_conflict must be replace or fail")
	}
	if len(c.Providers) == 0 {
		return runtimeConfig{}, errors.New("standard mode requires at least one provider")
	}
	providers := make([]runtimeProvider, 0, len(c.Providers))
	guids := make(map[string]struct{}, len(c.Providers))
	for i, provider := range c.Providers {
		effective, err := provider.effectiveProvider()
		if err != nil {
			return runtimeConfig{}, fmt.Errorf("providers[%d]: %w", i, err)
		}
		if effective.GUID != "" {
			if _, exists := guids[effective.GUID]; exists {
				return runtimeConfig{}, fmt.Errorf("providers[%d]: duplicate provider guid %s", i, effective.GUID)
			}
			guids[effective.GUID] = struct{}{}
		}
		providers = append(providers, effective)
	}
	return runtimeConfig{SessionName: name, Mode: mode, OnConflict: conflict, Providers: providers, Batching: c.Batching}, nil
}

func (p ProviderConfig) effectiveProvider() (runtimeProvider, error) {
	if (p.Name == nil) == (p.GUID == nil) {
		return runtimeProvider{}, errors.New("exactly one of name or guid is required")
	}
	provider := runtimeProvider{Kind: p.Kind, Keywords: p.Keywords, EnableInContainers: p.EnableInContainers}
	if p.Name != nil {
		if strings.TrimSpace(*p.Name) == "" || strings.ContainsRune(*p.Name, 0) {
			return runtimeProvider{}, errors.New("name must be nonblank and contain no NUL")
		}
		provider.Name = *p.Name
	} else {
		if !validGUID(*p.GUID) {
			return runtimeProvider{}, errors.New("guid must use the canonical hyphenated form")
		}
		provider.GUID = strings.ToLower(*p.GUID)
		if p.Kind != "" {
			return runtimeProvider{}, errors.New("kind applies only to providers selected by name")
		}
	}
	if p.Kind != "" && p.Kind != "manifest" && p.Kind != "tracelogging" {
		return runtimeProvider{}, errors.New("kind must be manifest or tracelogging when set")
	}
	switch p.Level {
	case "critical":
		provider.Level = 1
	case "error":
		provider.Level = 2
	case "warning":
		provider.Level = 3
	case "", "information":
		provider.Level = 4
	case "verbose":
		provider.Level = 5
	default:
		return runtimeProvider{}, errors.New("level must be critical, error, warning, information, or verbose")
	}
	if p.EventIDs != nil {
		if p.Name == nil || p.Kind == "tracelogging" {
			return runtimeProvider{}, errors.New("event_ids requires a name resolving to a registered manifest provider")
		}
		ids := slices.Clone(p.EventIDs)
		slices.Sort(ids)
		ids = slices.Compact(ids)
		if len(ids) == 0 || len(ids) > maxEventIDs {
			return runtimeProvider{}, fmt.Errorf("event_ids must contain 1 through %d unique IDs", maxEventIDs)
		}
		provider.EventIDs = ids
	}
	return provider, nil
}

func validGUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
				return false
			}
		}
	}
	return true
}

// readUint keeps confmap from rounding fractional values or truncating narrow integers.
func readUint(value any, bits int, allowString bool) (uint64, error) {
	switch value := value.(type) {
	case json.Number:
		return strconv.ParseUint(string(value), 10, bits)
	case string:
		if allowString {
			if strings.HasPrefix(value, "0x") || strings.HasPrefix(value, "0X") {
				return strconv.ParseUint(value[2:], 16, bits)
			}
			return strconv.ParseUint(value, 10, bits)
		}
	}
	var valueUint uint64
	num := reflect.ValueOf(value)
	switch num.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		signed := num.Int()
		if signed < 0 {
			return 0, errors.New("negative integer")
		}
		valueUint = uint64(signed)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		valueUint = num.Uint()
	default:
		return 0, errors.New("expected an unsigned integer")
	}
	if bits < 64 && valueUint >= uint64(1)<<bits {
		return 0, fmt.Errorf("integer exceeds %d bits", bits)
	}
	return valueUint, nil
}
