// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows && (amd64 || arm64)

package etw

import (
	"errors"
	"fmt"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	maxLoggerName             = 1024
	wnodeFlagTracedGUID       = 0x00020000
	eventTraceRealTimeMode    = 0x00000100
	processTraceRealTimeMode  = 0x00000100
	processTraceEventRecord   = 0x10000000
	controlTraceQuery         = 0
	controlTraceStop          = 1
	enableProvider            = 1
	enableTraceParametersV2   = 2
	filterTypeEventID         = 0x80000200
	maxFilterEventIDs         = 64
	enablePropertySilos       = 0x00000400
	enablePropertyContainerID = 0x00000800
	ExtendedDataContainerID   = 0x0010
)

var (
	advapi             = windows.NewLazySystemDLL("advapi32.dll")
	nativeStartTrace   = advapi.NewProc("StartTraceW")
	nativeControlTrace = advapi.NewProc("ControlTraceW")
	nativeEnableTrace  = advapi.NewProc("EnableTraceEx2")
	nativeOpenTrace    = advapi.NewProc("OpenTraceW")
	nativeProcessTrace = advapi.NewProc("ProcessTrace")
	nativeCloseTrace   = advapi.NewProc("CloseTrace")

	// OpenTrace retains its context until processing ends. A numeric key keeps
	// the Go callback reachable without passing a Go pointer to the system.
	traceCallbacks  sync.Map // map[uintptr]func(Record)
	traceCallbackID atomic.Uintptr
	nativeEventCB   = windows.NewCallback(dispatchTraceEvent)
)

type GUID = windows.GUID

type Provider struct {
	EventIDs           []uint16
	GUID               GUID
	Keywords           uint64
	Level              uint8
	EnableInContainers bool
}

type Record struct {
	Timestamp     time.Time
	UserData      []byte
	ExtendedData  []ExtendedDataItem
	ProviderID    GUID
	ActivityID    GUID
	Keywords      uint64
	ProcessID     uint32
	ThreadID      uint32
	BufferContext uint32
	ID            uint16
	Task          uint16
	Flags         uint16
	EventProperty uint16
	Version       uint8
	Channel       uint8
	Level         uint8
	Opcode        uint8
}

type ExtendedDataItem struct {
	Data      []byte
	Type      uint16
	Reserved1 uint16
	Linkage   uint16
}

type Stats struct {
	EventsLost          uint32
	BuffersWritten      uint32
	LogBuffersLost      uint32
	RealTimeBuffersLost uint32
}

// Controller is the control handle returned by StartTraceW. It is distinct
// from the processing handle returned by OpenTraceW.
type Controller uint64

type nativeWnodeHeader struct {
	BufferSize        uint32
	ProviderID        uint32
	HistoricalContext uint64
	Timestamp         int64
	GUID              GUID
	ClientContext     uint32
	Flags             uint32
}

type nativeTraceProperties struct {
	Wnode               nativeWnodeHeader
	BufferSize          uint32
	MinimumBuffers      uint32
	MaximumBuffers      uint32
	MaximumFileSize     uint32
	LogFileMode         uint32
	FlushTimer          uint32
	EnableFlags         uint32
	AgeLimit            int32
	NumberOfBuffers     uint32
	FreeBuffers         uint32
	EventsLost          uint32
	BuffersWritten      uint32
	LogBuffersLost      uint32
	RealTimeBuffersLost uint32
	LoggerThreadID      uintptr
	LogFileNameOffset   uint32
	LoggerNameOffset    uint32
}

type nativeTracePropertiesBuffer struct {
	Properties nativeTraceProperties
	LoggerName [maxLoggerName + 1]uint16
	LogFile    [maxLoggerName + 1]uint16
}

type nativeEventFilterDescriptor struct {
	Data *uint16 // ULONGLONG pointer value; this binding targets 64-bit Windows.
	Size uint32
	Type uint32
}

//nolint:govet // Field order matches ENABLE_TRACE_PARAMETERS in the Windows ABI.
type nativeEnableTraceParameters struct {
	Version         uint32
	EnableProperty  uint32
	ControlFlags    uint32
	SourceID        GUID
	EnableFilter    *nativeEventFilterDescriptor
	FilterDescCount uint32
}

type nativeEventDescriptor struct {
	ID       uint16
	Version  uint8
	Channel  uint8
	Level    uint8
	Opcode   uint8
	Task     uint16
	Keywords uint64
}

type nativeEventHeader struct {
	Size          uint16
	HeaderType    uint16
	Flags         uint16
	EventProperty uint16
	ThreadID      uint32
	ProcessID     uint32
	Timestamp     int64
	ProviderID    GUID
	Descriptor    nativeEventDescriptor
	ProcessorTime uint64
	ActivityID    GUID
}

//nolint:govet // Field order matches EVENT_HEADER_EXTENDED_DATA_ITEM in the Windows ABI.
type nativeExtendedDataItem struct {
	Reserved1 uint16
	Type      uint16
	Linkage   uint16
	DataSize  uint16
	Data      *byte // ULONGLONG pointer value on 64-bit Windows.
}

//nolint:govet // Field order matches EVENT_RECORD in the Windows ABI.
type nativeEventRecord struct {
	Header            nativeEventHeader
	BufferContext     uint32
	ExtendedDataCount uint16
	UserDataLength    uint16
	ExtendedData      *nativeExtendedDataItem
	UserData          *byte
	Context           uintptr
}

//nolint:govet // Field order matches EVENT_TRACE_LOGFILEW in the Windows ABI.
type nativeTraceLogfile struct {
	LogFileName      *uint16
	LoggerName       *uint16
	CurrentTime      int64
	BuffersRead      uint32
	ProcessTraceMode uint32
	CurrentEvent     [88]byte  // EVENT_TRACE, unused with EVENT_RECORD callbacks.
	LogfileHeader    [280]byte // TRACE_LOGFILE_HEADER, populated by OpenTraceW.
	BufferCallback   uintptr
	BufferSize       uint32
	Filled           uint32
	EventsLost       uint32
	EventCallback    uintptr
	IsKernelTrace    uint32
	Context          uintptr
}

func nativeLoggerName(name string) ([]uint16, error) {
	encoded, err := windows.UTF16FromString(name)
	if err != nil {
		return nil, fmt.Errorf("ETW session name: %w", err)
	}
	if len(encoded) < 2 || len(encoded) > maxLoggerName+1 {
		return nil, fmt.Errorf("ETW session name must contain 1–%d UTF-16 code units", maxLoggerName)
	}
	return encoded, nil
}

func StartTrace(name string) (Controller, error) {
	encoded, err := nativeLoggerName(name)
	if err != nil {
		return 0, err
	}
	var buffer nativeTracePropertiesBuffer
	props := &buffer.Properties
	props.Wnode.BufferSize = uint32(unsafe.Sizeof(buffer))
	props.Wnode.ClientContext = 1 // QPC. ProcessTrace converts to FILETIME.
	props.Wnode.Flags = wnodeFlagTracedGUID
	props.LogFileMode = eventTraceRealTimeMode
	props.LoggerNameOffset = uint32(unsafe.Offsetof(buffer.LoggerName))
	var handle Controller
	status, _, _ := nativeStartTrace.Call(uintptr(unsafe.Pointer(&handle)), uintptr(unsafe.Pointer(&encoded[0])), uintptr(unsafe.Pointer(props))) // #nosec G103 -- StartTraceW reads the name and properties and returns the handle synchronously.
	return handle, traceStatus("StartTraceW", status)
}

func StopTraceByName(name string) error {
	encoded, err := nativeLoggerName(name)
	if err != nil {
		return err
	}
	_, err = controlTrace(0, &encoded[0], controlTraceStop)
	return err
}

func QueryTraceByName(name string) (Stats, error) {
	encoded, err := nativeLoggerName(name)
	if err != nil {
		return Stats{}, err
	}
	return controlTrace(0, &encoded[0], controlTraceQuery)
}

func (c Controller) Stop() error {
	_, err := controlTrace(c, nil, controlTraceStop)
	return err
}

func (c Controller) Stats() (Stats, error) {
	return controlTrace(c, nil, controlTraceQuery)
}

func controlTrace(handle Controller, name *uint16, code uintptr) (Stats, error) {
	var buffer nativeTracePropertiesBuffer
	props := &buffer.Properties
	props.Wnode.BufferSize = uint32(unsafe.Sizeof(buffer))
	props.LoggerNameOffset = uint32(unsafe.Offsetof(buffer.LoggerName))
	props.LogFileNameOffset = uint32(unsafe.Offsetof(buffer.LogFile))
	status, _, _ := nativeControlTrace.Call(uintptr(handle), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(props)), code) // #nosec G103 -- ControlTraceW reads the name and fills the properties synchronously.
	return Stats{
		EventsLost:          props.EventsLost,
		BuffersWritten:      props.BuffersWritten,
		LogBuffersLost:      props.LogBuffersLost,
		RealTimeBuffersLost: props.RealTimeBuffersLost,
	}, traceStatus("ControlTraceW", status)
}

func (c Controller) Enable(provider Provider) error {
	if len(provider.EventIDs) > maxFilterEventIDs {
		return fmt.Errorf("ETW event ID filter accepts at most %d IDs", maxFilterEventIDs)
	}
	parameters := nativeEnableTraceParameters{Version: enableTraceParametersV2}
	if provider.EnableInContainers {
		parameters.EnableProperty = enablePropertySilos | enablePropertyContainerID
	}
	var data [2 + maxFilterEventIDs]uint16
	if len(provider.EventIDs) > 0 {
		// EVENT_FILTER_EVENT_ID starts with two byte fields, then Count.
		// The first byte selects inclusion and the second is reserved.
		data[0] = 1
		data[1] = uint16(len(provider.EventIDs)) // #nosec G115 -- The event ID count is capped above.
		copy(data[2:], provider.EventIDs)
		parameters.EnableFilter = &nativeEventFilterDescriptor{
			Data: &data[0],
			Size: uint32(2 * (2 + len(provider.EventIDs))), // #nosec G115 -- The event ID count is capped above.
			Type: filterTypeEventID,
		}
		parameters.FilterDescCount = 1
	}
	const timeoutMilliseconds = 5000
	status, _, _ := nativeEnableTrace.Call(uintptr(c), uintptr(unsafe.Pointer(&provider.GUID)), enableProvider, // #nosec G103 -- ETW reads this provider GUID during the call.
		uintptr(provider.Level), uintptr(provider.Keywords), 0, timeoutMilliseconds, uintptr(unsafe.Pointer(&parameters))) // #nosec G103 -- ETW reads the enable parameters during the call.
	return traceStatus("EnableTraceEx2", status)
}

type Consumer struct {
	handle uintptr
	token  uintptr

	mu      sync.Mutex
	started bool
	closed  bool
}

func OpenTrace(name string, deliver func(Record)) (*Consumer, error) {
	if deliver == nil {
		return nil, errors.New("OpenTraceW requires an event callback")
	}
	encoded, err := nativeLoggerName(name)
	if err != nil {
		return nil, err
	}
	token := traceCallbackID.Add(1)
	traceCallbacks.Store(token, deliver)
	logfile := nativeTraceLogfile{
		LoggerName:       &encoded[0],
		ProcessTraceMode: processTraceRealTimeMode | processTraceEventRecord,
		EventCallback:    nativeEventCB,
		Context:          token,
	}
	handle, _, lastErr := nativeOpenTrace.Call(uintptr(unsafe.Pointer(&logfile))) // #nosec G103 -- OpenTraceW consumes the logger descriptor synchronously.
	if handle == ^uintptr(0) {
		traceCallbacks.Delete(token)
		return nil, fmt.Errorf("OpenTraceW: %w", lastErr)
	}
	return &Consumer{handle: handle, token: token}, nil
}

// Process blocks until Windows ends delivery. Call Close from another
// goroutine to stop consuming this real-time trace.
func (c *Consumer) Process() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	if c.started {
		c.mu.Unlock()
		return errors.New("ProcessTrace may only run once per consumer")
	}
	c.started = true
	c.mu.Unlock()
	defer traceCallbacks.Delete(c.token)

	status, _, _ := nativeProcessTrace.Call(uintptr(unsafe.Pointer(&c.handle)), 1, 0, 0) // #nosec G103 -- ProcessTrace holds this trace handle for the duration of the call.
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	err := traceStatus("ProcessTrace", status)
	canceled := errors.Is(err, windows.ERROR_CANCELLED) //nolint:misspell
	if closed && (errors.Is(err, windows.ERROR_INVALID_HANDLE) || canceled) {
		return nil
	}
	return err
}

func (c *Consumer) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	status, _, _ := nativeCloseTrace.Call(c.handle)
	if status != 0 && status != uintptr(windows.ERROR_CTX_CLOSE_PENDING) {
		return traceStatus("CloseTrace", status)
	}
	c.closed = true
	if !c.started {
		traceCallbacks.Delete(c.token)
	}
	return nil
}

func dispatchTraceEvent(event *nativeEventRecord) uintptr {
	callback, exists := traceCallbacks.Load(event.Context)
	if exists {
		callback.(func(Record))(copyTraceRecord(event))
	}
	return 0
}

func copyTraceRecord(event *nativeEventRecord) Record {
	header := &event.Header
	descriptor := &header.Descriptor
	record := Record{
		ProviderID:    header.ProviderID,
		ActivityID:    header.ActivityID,
		ProcessID:     header.ProcessID,
		ThreadID:      header.ThreadID,
		ID:            descriptor.ID,
		Version:       descriptor.Version,
		Channel:       descriptor.Channel,
		Level:         descriptor.Level,
		Opcode:        descriptor.Opcode,
		Task:          descriptor.Task,
		Flags:         header.Flags,
		EventProperty: header.EventProperty,
		BufferContext: event.BufferContext,
		Keywords:      descriptor.Keywords,
	}
	if header.Timestamp > 0 {
		ft := windows.Filetime{LowDateTime: uint32(header.Timestamp), HighDateTime: uint32(header.Timestamp >> 32)} // #nosec G115 -- Split the 64-bit timestamp into two 32-bit words.
		record.Timestamp = time.Unix(0, ft.Nanoseconds())
	}
	if event.UserData != nil {
		record.UserData = slices.Clone(unsafe.Slice(event.UserData, int(event.UserDataLength))) // #nosec G103 -- Copy the callback's payload before Windows releases it.
	}
	if event.ExtendedData != nil && event.ExtendedDataCount > 0 {
		record.ExtendedData = make([]ExtendedDataItem, 0, int(event.ExtendedDataCount))
		items := unsafe.Slice(event.ExtendedData, int(event.ExtendedDataCount)) // #nosec G103 -- Copy the callback's extended data while it is valid.
		for _, item := range items {
			copied := ExtendedDataItem{Type: item.Type, Reserved1: item.Reserved1, Linkage: item.Linkage}
			if item.Data != nil {
				copied.Data = slices.Clone(unsafe.Slice(item.Data, int(item.DataSize))) // #nosec G103 -- The callback supplies the size for this extended item.
			}
			record.ExtendedData = append(record.ExtendedData, copied)
		}
	}
	runtime.KeepAlive(event)
	return record
}

func traceStatus(operation string, status uintptr) error {
	if status == 0 {
		return nil
	}
	return fmt.Errorf("%s: %w", operation, windows.Errno(status))
}
