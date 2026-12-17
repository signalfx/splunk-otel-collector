// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows && (amd64 || arm64)

package etw

import (
	"encoding/binary"
	"errors"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestTraceABI(t *testing.T) {
	var props nativeTraceProperties
	var logfile nativeTraceLogfile
	var record nativeEventRecord
	var enable nativeEnableTraceParameters
	var filter nativeEventFilterDescriptor
	var extended nativeExtendedDataItem
	tests := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"WNODE_HEADER", unsafe.Sizeof(props.Wnode), 48},
		{"EVENT_TRACE_PROPERTIES", unsafe.Sizeof(props), 120},
		{"EVENT_TRACE_PROPERTIES.LogFileMode", unsafe.Offsetof(props.LogFileMode), 64},
		{"EVENT_TRACE_PROPERTIES.LoggerNameOffset", unsafe.Offsetof(props.LoggerNameOffset), 116},
		{"EVENT_TRACE_LOGFILEW", unsafe.Sizeof(logfile), 448},
		{"EVENT_TRACE_LOGFILEW.ProcessTraceMode", unsafe.Offsetof(logfile.ProcessTraceMode), 28},
		{"EVENT_TRACE_LOGFILEW.EventRecordCallback", unsafe.Offsetof(logfile.EventCallback), 424},
		{"EVENT_TRACE_LOGFILEW.Context", unsafe.Offsetof(logfile.Context), 440},
		{"EVENT_RECORD", unsafe.Sizeof(record), 112},
		{"EVENT_RECORD.ExtendedData", unsafe.Offsetof(record.ExtendedData), 88},
		{"EVENT_RECORD.UserContext", unsafe.Offsetof(record.Context), 104},
		{"EVENT_HEADER", unsafe.Sizeof(record.Header), 80},
		{"EVENT_HEADER.EventDescriptor", unsafe.Offsetof(record.Header.Descriptor), 40},
		{"EVENT_HEADER_EXTENDED_DATA_ITEM", unsafe.Sizeof(extended), 16},
		{"EVENT_HEADER_EXTENDED_DATA_ITEM.DataPtr", unsafe.Offsetof(extended.Data), 8},
		{"ENABLE_TRACE_PARAMETERS", unsafe.Sizeof(enable), 48},
		{"ENABLE_TRACE_PARAMETERS.EnableFilterDesc", unsafe.Offsetof(enable.EnableFilter), 32},
		{"EVENT_FILTER_DESCRIPTOR", unsafe.Sizeof(filter), 16},
	}
	for _, test := range tests {
		if test.got != test.want {
			t.Errorf("%s: got %d, want %d", test.name, test.got, test.want)
		}
	}
}

func TestTraceRecordCopiesCallbackMemory(t *testing.T) {
	const container = "container"
	user := [...]byte{1, 2}
	extended := []byte(container)
	entry := nativeExtendedDataItem{Type: ExtendedDataContainerID, Linkage: 1, DataSize: uint16(len(container)), Data: &extended[0]}
	native := nativeEventRecord{
		Header: nativeEventHeader{
			ProcessID:  12,
			Timestamp:  116444736000000010,
			Descriptor: nativeEventDescriptor{ID: 42, Keywords: 1 << 63},
		},
		ExtendedData:      &entry,
		ExtendedDataCount: 1,
		UserData:          &user[0],
		UserDataLength:    uint16(len(user)),
	}
	record := copyTraceRecord(&native)
	user[0], extended[0] = 0, 0
	if record.ProcessID != 12 || record.ID != 42 || record.Keywords != 1<<63 || !record.Timestamp.Equal(time.Unix(0, 1000)) {
		t.Fatalf("unexpected record header: %+v", record)
	}
	if record.UserData[0] != 1 || string(record.ExtendedData[0].Data) != "container" || record.ExtendedData[0].Linkage != 1 {
		t.Fatalf("unexpected owned event data: %+v", record)
	}
}

func TestLookupNativeProvider(t *testing.T) {
	name, err := windows.UTF16FromString("Fixture")
	if err != nil {
		t.Fatal(err)
	}
	const nameOffset = providerListHeaderSize + providerInfoSize
	data := make([]byte, nameOffset+len(name)*2)
	binary.LittleEndian.PutUint32(data[:4], 1)
	binary.LittleEndian.PutUint32(data[providerListHeaderSize:], 42)
	binary.LittleEndian.PutUint32(data[nameOffset-4:], nameOffset)
	for i, code := range name {
		binary.LittleEndian.PutUint16(data[nameOffset+2*i:], code)
	}
	guid, manifest, err := lookupNativeProvider(data, "fIXTURE")
	if err != nil || guid.Data1 != 42 || !manifest {
		t.Fatalf("case-insensitive manifest lookup: guid=%v manifest=%v err=%v", guid, manifest, err)
	}
	binary.LittleEndian.PutUint32(data[nameOffset-8:], 1)
	_, manifest, err = lookupNativeProvider(data, "Fixture")
	if err != nil || manifest {
		t.Fatalf("WBEM lookup: manifest=%v err=%v", manifest, err)
	}
	_, _, err = lookupNativeProvider(data, "Other")
	if !errors.Is(err, ErrProviderNotFound) {
		t.Fatalf("provider lookup: %v", err)
	}
}
