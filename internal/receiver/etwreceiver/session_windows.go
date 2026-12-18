// Copyright Splunk, Inc.
// Copyright The ETW Receiver Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows && (amd64 || arm64)

package etwreceiver

import (
	"context"
	"crypto/sha1" // #nosec G505 -- TraceLogging provider IDs are defined using SHA-1.
	"encoding/binary"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"go.opentelemetry.io/collector/receiver"
	"go.uber.org/zap"
	"golang.org/x/sys/windows"

	"github.com/signalfx/splunk-otel-collector/internal/receiver/etwreceiver/internal/etw"
)

const sessionQueueSize = 256

var sessions = sessionRegistry{entries: make(map[string]*sharedSession)}

type sessionRegistry struct {
	entries map[string]*sharedSession
	mu      sync.Mutex
}

type resolvedProvider struct {
	name   string
	native etw.Provider
}

type sharedSession struct {
	log         *zap.Logger
	reader      *etw.Consumer
	queue       chan etw.Record
	done        chan struct{}
	ready       chan struct{}
	released    chan struct{}
	subscribers map[chan decodedRecord]uint64
	processErr  error
	owner       string
	providers   []resolvedProvider
	config      runtimeConfig
	controller  etw.Controller
	dropped     atomic.Uint64
	mu          sync.Mutex
	stopping    atomic.Bool
	finished    bool
}

func (registry *sessionRegistry) subscribe(ctx context.Context, settings receiver.Settings, config runtimeConfig, events chan decodedRecord) (*sharedSession, error) {
	providers, err := resolveProviders(config.Providers, settings.Logger)
	if err != nil {
		return nil, err
	}
	key := strings.ToUpper(config.SessionName)
	for ctx.Err() == nil {
		registry.mu.Lock()
		session := registry.entries[key]
		if session == nil {
			session = &sharedSession{
				config:      config,
				owner:       settings.ID.String(),
				log:         settings.Logger.With(zap.String("session_name", config.SessionName)),
				providers:   providers,
				queue:       make(chan etw.Record, sessionQueueSize),
				done:        make(chan struct{}),
				ready:       make(chan struct{}),
				released:    make(chan struct{}),
				subscribers: map[chan decodedRecord]uint64{events: 0},
			}
			registry.entries[key] = session
			registry.mu.Unlock()

			err := session.start(ctx)
			if err != nil {
				registry.release(session)
			}
			close(session.ready)
			if err != nil {
				return nil, fmt.Errorf("start receiver %s for ETW session %q: %w", settings.ID, config.SessionName, err)
			}
			return session, nil
		}
		wait := session.ready
		if session.stopping.Load() {
			wait = session.released
		} else {
			select {
			case <-session.ready:
				err := session.addSubscriber(settings, config, providers, events)
				registry.mu.Unlock()
				if err != nil {
					return nil, err
				}
				return session, nil
			default:
			}
		}
		registry.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return nil, ctx.Err()
}

func (s *sharedSession) addSubscriber(settings receiver.Settings, config runtimeConfig, providers []resolvedProvider, events chan decodedRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return fmt.Errorf("ETW session %q has ended; shut down its current receivers before restarting it", config.SessionName)
	}
	if !s.matches(config, providers) {
		return fmt.Errorf("receiver %s requested settings that conflict with receiver %s for ETW session %q", settings.ID, s.owner, config.SessionName)
	}
	s.subscribers[events] = 0
	return nil
}

func (registry *sessionRegistry) release(session *sharedSession) {
	registry.mu.Lock()
	delete(registry.entries, strings.ToUpper(session.config.SessionName))
	close(session.released)
	registry.mu.Unlock()
}

func (s *sharedSession) matches(config runtimeConfig, providers []resolvedProvider) bool {
	return s.config.Mode == config.Mode &&
		s.config.OnConflict == config.OnConflict &&
		s.config.Batching == config.Batching &&
		reflect.DeepEqual(s.providers, providers)
}

func (s *sharedSession) start(ctx context.Context) (err error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	switch s.config.Mode {
	case "standard":
		s.controller, err = nativeController.create(ctx, s.config.SessionName, s.config.OnConflict, s.log)
		if err != nil {
			return err
		}
	case "attach":
	default:
		return fmt.Errorf("unsupported ETW session mode %q", s.config.Mode)
	}
	defer func() {
		if err == nil {
			return
		}
		if s.controller != 0 {
			err = errors.Join(err, s.controller.Stop())
		}
		if s.reader != nil {
			err = errors.Join(err, s.reader.Close())
		}
	}()

	s.reader, err = etw.OpenTrace(s.config.SessionName, func(record etw.Record) {
		select {
		case s.queue <- record:
		default:
			s.dropped.Add(1)
		}
	})
	if err != nil {
		return err
	}
	for _, provider := range s.providers {
		if err = s.controller.Enable(provider.native); err != nil {
			return fmt.Errorf("enable provider %s: %w", formatGUID(provider.native.GUID), err)
		}
	}
	go func() {
		s.endProcess(s.reader.Process())
	}()
	go s.dispatch()
	return nil
}

func (s *sharedSession) endProcess(err error) {
	if !s.stopping.Load() {
		if err == nil {
			err = errors.New("real-time trace ended")
		}
		s.processErr = fmt.Errorf("ETW session %q stopped unexpectedly: %w", s.config.SessionName, err)
	}
	close(s.queue)
}

func (s *sharedSession) terminalError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished {
		return s.processErr
	}
	return nil
}

var nativeController = controllerOperations{
	start: etw.StartTrace,
	stop:  etw.StopTraceByName,
	query: etw.QueryTraceByName,
}

type controllerOperations struct {
	start func(string) (etw.Controller, error)
	stop  func(string) error
	query func(string) (etw.Stats, error)
}

func (operations controllerOperations) create(ctx context.Context, name, onConflict string, log *zap.Logger) (etw.Controller, error) {
	controller, err := operations.start(name)
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return controller, err
	}
	if onConflict != "replace" {
		return 0, fmt.Errorf("ETW logger already in use; choose a different session_name or allow replacement: %w", err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return 0, ctxErr
	}
	stopErr := operations.stop(name)
	switch {
	case stopErr == nil, errors.Is(stopErr, windows.ERROR_MORE_DATA),
		errors.Is(stopErr, windows.ERROR_WMI_INSTANCE_NOT_FOUND):
	case errors.Is(stopErr, windows.ERROR_ACTIVE_CONNECTIONS):
		if waitErr := operations.waitForStop(ctx, name); waitErr != nil {
			return 0, waitErr
		}
	default:
		return 0, fmt.Errorf("stop existing logger: %w", stopErr)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return 0, ctxErr
	}
	controller, err = operations.start(name)
	if err != nil {
		return 0, fmt.Errorf("start logger after replacement attempt: %w", err)
	}
	log.Info("Replaced existing ETW logger")
	return controller, nil
}

func (operations controllerOperations) waitForStop(ctx context.Context, name string) error {
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	probe := time.NewTicker(50 * time.Millisecond)
	defer probe.Stop()
	for {
		_, err := operations.query(name)
		if errors.Is(err, windows.ERROR_WMI_INSTANCE_NOT_FOUND) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("query a stopping ETW logger: %w", err)
		}
		select {
		case <-wait.Done():
			return fmt.Errorf("wait for existing ETW logger to stop: %w", wait.Err())
		case <-probe.C:
		}
	}
}

func (s *sharedSession) dispatch() {
	defer close(s.done)
	providerNames := make(map[etw.GUID]string, len(s.providers))
	for _, provider := range s.providers {
		providerNames[provider.native.GUID] = provider.name
	}
	var decodeFailures uint64
	for record := range s.queue {
		decoded, err := etw.Decode(record)
		if err != nil {
			decodeFailures++
		}
		name := decoded.ProviderName
		if name == "" {
			name = providerNames[record.ProviderID]
		}
		record.UserData = nil
		entry := decodedRecord{record: record, eventName: decoded.EventName, providerName: name, fields: decoded.Fields}
		s.mu.Lock()
		for subscriber, dropped := range s.subscribers {
			select {
			case subscriber <- entry:
			default:
				s.subscribers[subscriber] = dropped + 1
			}
		}
		s.mu.Unlock()
	}
	if dropped := s.dropped.Load(); dropped != 0 {
		s.log.Warn("ETW callback queue dropped events", zap.Uint64("events", dropped))
	}
	if decodeFailures != 0 {
		s.log.Debug("ETW payload decoding failures", zap.Uint64("events", decodeFailures))
	}
	s.mu.Lock()
	s.finished = true
	for subscriber := range s.subscribers {
		close(subscriber)
	}
	s.mu.Unlock()
}

func (registry *sessionRegistry) unsubscribe(ctx context.Context, session *sharedSession, events chan decodedRecord) error {
	registry.mu.Lock()
	session.mu.Lock()
	last := len(session.subscribers) == 1
	if !last {
		session.removeSubscriber(events)
		session.mu.Unlock()
		registry.mu.Unlock()
		return nil
	}
	session.stopping.Store(true)
	session.mu.Unlock()
	registry.mu.Unlock()

	var err error
	if session.controller != 0 {
		err = session.controller.Stop()
	}
	err = errors.Join(err, session.reader.Close())
	select {
	case <-session.done:
		registry.release(session)
	case <-ctx.Done():
		err = errors.Join(err, ctx.Err())
		go func() {
			<-session.done
			registry.release(session)
		}()
	}
	session.mu.Lock()
	session.removeSubscriber(events)
	session.mu.Unlock()
	return err
}

// removeSubscriber is called with the session lock held.
func (s *sharedSession) removeSubscriber(events chan decodedRecord) {
	if dropped := s.subscribers[events]; dropped != 0 {
		s.log.Warn("ETW subscriber queue dropped events", zap.Uint64("events", dropped))
	}
	delete(s.subscribers, events)
	if !s.finished {
		close(events)
	}
}

func resolveProviders(configs []runtimeProvider, log *zap.Logger) ([]resolvedProvider, error) {
	providers := make([]resolvedProvider, 0, len(configs))
	seen := make(map[etw.GUID]bool, len(configs))
	for _, config := range configs {
		var guid etw.GUID
		var err error
		switch {
		case config.GUID != "":
			guid, err = windows.GUIDFromString("{" + config.GUID + "}")
			if err != nil {
				return nil, fmt.Errorf("parse ETW provider GUID %q: %w", config.GUID, err)
			}
		case config.Kind == "tracelogging":
			guid, err = traceLoggingGUID(config.Name)
		default:
			var manifest bool
			guid, manifest, err = etw.ResolveProvider(config.Name)
			if err != nil {
				if config.Kind == "manifest" || len(config.EventIDs) != 0 {
					return nil, fmt.Errorf("resolve registered ETW provider %q: %w", config.Name, err)
				}
				log.Debug("Using the TraceLogging name hash", zap.String("provider", config.Name), zap.Error(err))
				guid, err = traceLoggingGUID(config.Name)
			}
			if len(config.EventIDs) != 0 && !manifest {
				return nil, fmt.Errorf("event_ids requires a registered manifest provider, got %q", config.Name)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("derive TraceLogging GUID for %q; configure the provider guid directly: %w", config.Name, err)
		}
		if seen[guid] {
			return nil, fmt.Errorf("duplicate resolved ETW provider %s", formatGUID(guid))
		}
		seen[guid] = true
		providers = append(providers, resolvedProvider{name: config.Name, native: etw.Provider{
			GUID:               guid,
			Level:              config.Level,
			Keywords:           config.Keywords,
			EventIDs:           config.EventIDs,
			EnableInContainers: config.EnableInContainers,
		}})
	}
	return providers, nil
}

func traceLoggingGUID(name string) (etw.GUID, error) {
	// EventSource's namespace and UUID transform are part of its provider identity.
	namespace := [...]byte{0x48, 0x2c, 0x2d, 0xb2, 0xc3, 0x90, 0x47, 0xc8, 0x87, 0xf8, 0x1a, 0x15, 0xbf, 0xc1, 0x30, 0xfb}
	input := append([]byte(nil), namespace[:]...)
	for _, char := range utf16.Encode([]rune(strings.ToUpper(name))) {
		input = binary.BigEndian.AppendUint16(input, char)
	}
	hash := sha1.New() // #nosec G401 -- TraceLogging provider IDs are defined using SHA-1.
	if _, err := hash.Write(input); err != nil {
		return etw.GUID{}, err
	}
	sum := hash.Sum(nil)
	sum[7] = sum[7]&0x0f | 0x50
	return etw.GUID{
		Data1: binary.LittleEndian.Uint32(sum[:4]),
		Data2: binary.LittleEndian.Uint16(sum[4:6]),
		Data3: binary.LittleEndian.Uint16(sum[6:8]),
		Data4: [8]byte(sum[8:16]),
	}, nil
}
