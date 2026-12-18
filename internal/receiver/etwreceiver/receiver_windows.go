// Copyright Splunk, Inc.
// Copyright The ETW Receiver Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows && (amd64 || arm64)

package etwreceiver

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componentstatus"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/receiver"
	"go.opentelemetry.io/collector/receiver/receiverhelper"
	"go.uber.org/zap"

	"github.com/signalfx/splunk-otel-collector/internal/receiver/etwreceiver/internal/etw"
)

type logsReceiver struct {
	obs      *receiverhelper.ObsReport
	session  *sharedSession
	events   chan decodedRecord
	done     chan struct{}
	cancel   context.CancelFunc
	next     consumer.Logs
	settings receiver.Settings
	config   runtimeConfig
}

func newLogsReceiver(settings receiver.Settings, config runtimeConfig, next consumer.Logs) (receiver.Logs, error) {
	obs, err := receiverhelper.NewObsReport(receiverhelper.ObsReportSettings{
		ReceiverID:             settings.ID,
		Transport:              "etw",
		ReceiverCreateSettings: settings,
	})
	if err != nil {
		return nil, err
	}
	return &logsReceiver{settings: settings, config: config, next: next, obs: obs}, nil
}

func (r *logsReceiver) Start(ctx context.Context, host component.Host) error {
	events := make(chan decodedRecord, sessionQueueSize)
	session, err := sessions.subscribe(ctx, r.settings, r.config, events)
	if err != nil {
		return err
	}
	r.session = session
	r.events = events
	r.done = make(chan struct{})
	deliveryContext, cancel := context.WithCancel(context.WithoutCancel(ctx))
	r.cancel = cancel
	go r.consume(deliveryContext, host, session)
	return nil
}

func (r *logsReceiver) Shutdown(ctx context.Context) error {
	if r.session == nil {
		return nil
	}
	err := sessions.unsubscribe(ctx, r.session, r.events)
	r.session = nil
	defer r.cancel()
	select {
	case <-r.done:
		return err
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	}
}

func (r *logsReceiver) consume(ctx context.Context, host component.Host, session *sharedSession) {
	defer close(r.done)
	timer := time.NewTimer(r.config.Batching.MaxDuration)
	timer.Stop()
	defer timer.Stop()

	var deadline <-chan time.Time
	var batch []decodedRecord
	flush := func() {
		if len(batch) == 0 {
			return
		}
		timer.Stop()
		deadline = nil
		logs := plog.NewLogs()
		scope := logs.ResourceLogs().AppendEmpty().ScopeLogs().AppendEmpty()
		scope.Scope().SetName("etw")
		records := scope.LogRecords()
		records.EnsureCapacity(len(batch))
		observed := pcommon.NewTimestampFromTime(time.Now())
		for i := range batch {
			appendLog(records.AppendEmpty(), batch[i], observed)
		}
		count := records.Len()
		clear(batch)
		batch = batch[:0]
		opCtx := r.obs.StartLogsOp(ctx)
		err := r.next.ConsumeLogs(opCtx, logs)
		r.obs.EndLogsOp(opCtx, "etw", count, err)
		if err != nil {
			r.settings.Logger.Warn("ETW batch was refused", zap.Int("records", count), zap.Error(err))
		}
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-deadline:
			flush()
		case entry, ok := <-r.events:
			if !ok {
				if err := session.terminalError(); err != nil {
					r.settings.Logger.Error("ETW delivery ended", zap.Error(err))
					componentstatus.ReportStatus(host, componentstatus.NewPermanentErrorEvent(err))
				}
				flush()
				return
			}
			if len(batch) == 0 {
				timer.Reset(r.config.Batching.MaxDuration)
				deadline = timer.C
			}
			batch = append(batch, entry)
			if len(batch) == int(r.config.Batching.MaxSize) {
				flush()
			}
		}
	}
}

type decodedRecord struct {
	fields       map[string]any
	eventName    string
	providerName string
	record       etw.Record
}

func appendLog(log plog.LogRecord, entry decodedRecord, observed pcommon.Timestamp) {
	event := entry.record
	if !event.Timestamp.IsZero() {
		log.SetTimestamp(pcommon.NewTimestampFromTime(event.Timestamp))
	}
	log.SetObservedTimestamp(observed)
	if entry.eventName == "" {
		log.SetEventName(fmt.Sprintf("etw.%d", event.ID))
	} else {
		log.SetEventName(entry.eventName)
	}
	number, severityText := severity(event.Level)
	log.SetSeverityNumber(number)
	log.SetSeverityText(severityText)

	attrs := log.Attributes()
	attrs.PutStr("etw.provider.id", formatGUID(event.ProviderID))
	if entry.providerName != "" {
		attrs.PutStr("etw.provider.name", entry.providerName)
	}
	attrs.PutInt("etw.event.id", int64(event.ID))
	attrs.PutInt("etw.level", int64(event.Level))
	attrs.PutInt("etw.opcode", int64(event.Opcode))
	attrs.PutInt("etw.version", int64(event.Version))
	keywords := int64(math.MaxInt64)
	if event.Keywords <= math.MaxInt64 {
		keywords = int64(event.Keywords)
	} else {
		attrs.PutStr("etw.keywords.hex", fmt.Sprintf("0x%016x", event.Keywords))
	}
	attrs.PutInt("etw.keywords", keywords)
	attrs.PutInt("etw.process.id", int64(event.ProcessID))
	attrs.PutInt("etw.thread.id", int64(event.ThreadID))
	if event.ActivityID != (etw.GUID{}) {
		attrs.PutStr("etw.activity.id", formatGUID(event.ActivityID))
	}
	setContainerID(attrs, event.ExtendedData)

	var reserved pcommon.Map
	wroteReserved := false
	for name, value := range entry.fields {
		if name == "" {
			continue
		}
		target := attrs
		if strings.HasPrefix(name, "etw.") {
			if !wroteReserved {
				reserved = attrs.PutEmptyMap("etw.payload")
				wroteReserved = true
			}
			target = reserved
		}
		if err := target.PutEmpty(name).FromRaw(value); err != nil {
			target.Remove(name)
		}
	}
}

func setContainerID(attrs pcommon.Map, extended []etw.ExtendedDataItem) {
	for _, item := range extended {
		if item.Type != etw.ExtendedDataContainerID {
			continue
		}
		id := strings.TrimSuffix(string(item.Data), "\x00")
		if id == "" || len(id) > 256 {
			continue
		}
		if strings.IndexFunc(id, func(c rune) bool { return c < 0x20 || c > 0x7e }) == -1 {
			attrs.PutStr("etw.container.id", id)
			return
		}
	}
}

func formatGUID(guid etw.GUID) string {
	return strings.ToLower(strings.Trim(guid.String(), "{}"))
}

func severity(level uint8) (plog.SeverityNumber, string) {
	switch level {
	case 0:
		return plog.SeverityNumberUnspecified, "LOG_ALWAYS"
	case 1:
		return plog.SeverityNumberFatal, "CRITICAL"
	case 2:
		return plog.SeverityNumberError, "ERROR"
	case 3:
		return plog.SeverityNumberWarn, "WARNING"
	case 4:
		return plog.SeverityNumberInfo, "INFO"
	case 5:
		return plog.SeverityNumberDebug, "VERBOSE"
	default:
		return plog.SeverityNumberUnspecified, ""
	}
}
