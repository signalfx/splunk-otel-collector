// Copyright Splunk, Inc.
// Copyright The ETW Receiver Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows && (amd64 || arm64)

package etw

import (
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	traceEventInfoHeaderSize = 112
	propertyInfoSize         = 24
	propertyStruct           = 0x1
	propertyParamCount       = 0x4
	propertyParamFixedCount  = 0x20
	decodingSourceTlg        = 3
	maxMetadataSize          = 1 << 20
	maxPropertySize          = 65535
	maxDecodedProperties     = 256
)

var (
	decodeDLL             = windows.NewLazySystemDLL("tdh.dll")
	getEventInfo          = decodeDLL.NewProc("TdhGetEventInformation")
	getPropertySize       = decodeDLL.NewProc("TdhGetPropertySize")
	getProperty           = decodeDLL.NewProc("TdhGetProperty")
	errInvalidEventSchema = errors.New("malformed ETW event schema")
)

// Decoded describes the provider information and typed event payload TDH found.
type Decoded struct {
	Fields       map[string]any
	ProviderName string
	EventName    string
}

type propertyDescriptor struct {
	name       uint64
	arrayIndex uint32
	reserved   uint32
}

// Decode uses TDH on an owned EVENT_RECORD snapshot. Header and decoded fields
// remain usable when TDH reports an error on an individual payload field.
func Decode(record Record) (Decoded, error) {
	if len(record.ExtendedData) > math.MaxUint16 || len(record.UserData) > math.MaxUint16 {
		return Decoded{}, errInvalidEventSchema
	}
	extended := make([]nativeExtendedDataItem, len(record.ExtendedData))
	for i, item := range record.ExtendedData {
		if len(item.Data) > math.MaxUint16 {
			return Decoded{}, errInvalidEventSchema
		}
		extended[i] = nativeExtendedDataItem{
			Reserved1: item.Reserved1, Type: item.Type, Linkage: item.Linkage,
			DataSize: uint16(len(item.Data)), Data: unsafe.SliceData(item.Data), // #nosec G103 G115 -- TDH reads the owned extended data whose length was checked above.
		}
	}
	native := &nativeEventRecord{
		Header: nativeEventHeader{
			Size: uint16(unsafe.Sizeof(nativeEventHeader{})), Flags: record.Flags,
			EventProperty: record.EventProperty, ThreadID: record.ThreadID, ProcessID: record.ProcessID,
			ProviderID: record.ProviderID, ActivityID: record.ActivityID,
			Descriptor: nativeEventDescriptor{
				ID: record.ID, Version: record.Version, Channel: record.Channel, Level: record.Level,
				Opcode: record.Opcode, Task: record.Task, Keywords: record.Keywords,
			},
		},
		BufferContext: record.BufferContext, ExtendedDataCount: uint16(len(record.ExtendedData)), // #nosec G115 -- The extended data count was checked above.
		UserDataLength: uint16(len(record.UserData)), ExtendedData: unsafe.SliceData(extended), // #nosec G103 G115 -- TDH reads the owned snapshot whose payload length was checked above.
		UserData: unsafe.SliceData(record.UserData), // #nosec G103 -- TDH reads the owned event payload.
	}
	metadata, err := loadEventInfo(native)
	if err != nil {
		return Decoded{}, err
	}
	decoded := Decoded{
		ProviderName: utf16StringAt(metadata, binary.LittleEndian.Uint32(metadata[52:56])),
		Fields:       make(map[string]any),
	}
	// The name offset shares a union with ActivityIDNameOffset for older formats.
	if binary.LittleEndian.Uint32(metadata[48:52]) == decodingSourceTlg {
		decoded.EventName = utf16StringAt(metadata, binary.LittleEndian.Uint32(metadata[92:96]))
	}
	count := binary.LittleEndian.Uint32(metadata[100:104])
	topLevel := binary.LittleEndian.Uint32(metadata[104:108])
	if count > maxDecodedProperties || topLevel > count || int(count) > (len(metadata)-traceEventInfoHeaderSize)/propertyInfoSize {
		return decoded, errInvalidEventSchema
	}

	decoder := fieldDecoder{record: native, metadata: metadata, fields: decoded.Fields, count: count}
	for i := uint32(0); i < topLevel; i++ {
		decoder.decode(i, "", nil)
	}
	runtime.KeepAlive(metadata)
	runtime.KeepAlive(record)
	runtime.KeepAlive(extended)
	return decoded, decoder.firstError
}

func loadEventInfo(event *nativeEventRecord) ([]byte, error) {
	var size uint32
	ret, _, _ := getEventInfo.Call(uintptr(unsafe.Pointer(event)), 0, 0, 0, uintptr(unsafe.Pointer(&size))) // #nosec G103 -- TDH reports the event metadata size synchronously.
	if err := windows.Errno(ret); err != windows.ERROR_INSUFFICIENT_BUFFER {
		return nil, fmt.Errorf("size ETW event metadata: %w", err)
	}
	if size < traceEventInfoHeaderSize || size > maxMetadataSize {
		return nil, errInvalidEventSchema
	}
	buffer := make([]byte, size)
	ret, _, _ = getEventInfo.Call(uintptr(unsafe.Pointer(event)), 0, 0, // #nosec G103 -- TDH reads the owned record during this call.
		uintptr(unsafe.Pointer(unsafe.SliceData(buffer))), uintptr(unsafe.Pointer(&size))) // #nosec G103 -- TDH fills the metadata buffer during this call.
	if ret != 0 {
		return nil, fmt.Errorf("read ETW event metadata: %w", windows.Errno(ret))
	}
	if size < traceEventInfoHeaderSize || int(size) > len(buffer) {
		return nil, errInvalidEventSchema
	}
	return buffer[:size], nil
}

type fieldDecoder struct {
	record     *nativeEventRecord
	fields     map[string]any
	firstError error
	metadata   []byte
	count      uint32
}

func (d *fieldDecoder) decode(index uint32, prefix string, path []propertyDescriptor) {
	if index >= d.count || len(path) >= 4 {
		d.fail(errInvalidEventSchema)
		return
	}
	offset := traceEventInfoHeaderSize + int(index)*propertyInfoSize
	property := d.metadata[offset : offset+propertyInfoSize]
	flags := binary.LittleEndian.Uint32(property[0:4])
	nameOffset := binary.LittleEndian.Uint32(property[4:8])
	name := utf16StringAt(d.metadata, nameOffset)
	if name == "" {
		d.fail(errInvalidEventSchema)
		return
	}
	path = append(path, propertyDescriptor{
		name: uint64(uintptr(unsafe.Pointer(&d.metadata[nameOffset]))), // #nosec G103 -- TDH expects a pointer to the validated property name.
	})
	count := uint32(binary.LittleEndian.Uint16(property[16:18]))
	if flags&propertyParamCount != 0 {
		// The union contains an index of another property, not a fixed count.
		// Variable-length arrays are kept out of this first decoding milestone.
		d.fail(fmt.Errorf("variable-length ETW field %q", prefix+name))
		return
	}
	if flags&propertyStruct != 0 {
		first := uint32(binary.LittleEndian.Uint16(property[8:10]))
		members := uint32(binary.LittleEndian.Uint16(property[10:12]))
		if first <= index || first+members > d.count || count > maxDecodedProperties {
			d.fail(errInvalidEventSchema)
			return
		}
		if count < 2 {
			for child := first; child < first+members; child++ {
				d.decode(child, prefix+name+".", path)
			}
			return
		}
		for i := range count {
			path[len(path)-1].arrayIndex = i
			for child := first; child < first+members; child++ {
				d.decode(child, fmt.Sprintf("%s%s.%d.", prefix, name, i), path)
			}
		}
		return
	}

	inType := binary.LittleEndian.Uint16(property[8:10])
	if count > 1 || flags&propertyParamFixedCount != 0 {
		if count > maxDecodedProperties {
			d.fail(errInvalidEventSchema)
			return
		}
		values := make([]any, 0, count)
		for i := range count {
			path[len(path)-1].arrayIndex = i
			data, err := d.read(path)
			if err != nil {
				d.fail(err)
				return
			}
			values = append(values, propertyValue(inType, data))
		}
		d.fields[prefix+name] = values
		return
	}
	data, err := d.read(path)
	if err != nil {
		d.fail(fmt.Errorf("decode ETW field %q: %w", prefix+name, err))
		return
	}
	d.fields[prefix+name] = propertyValue(inType, data)
}

func (d *fieldDecoder) fail(err error) {
	if d.firstError == nil {
		d.firstError = err
	}
}

func (d *fieldDecoder) read(path []propertyDescriptor) ([]byte, error) {
	var size uint32
	ret, _, _ := getPropertySize.Call(uintptr(unsafe.Pointer(d.record)), 0, 0, // #nosec G103 -- TDH reads the owned record during this call.
		uintptr(len(path)), uintptr(unsafe.Pointer(unsafe.SliceData(path))), uintptr(unsafe.Pointer(&size))) // #nosec G103 -- TDH reads the descriptors and returns the field size.
	if ret != 0 {
		return nil, windows.Errno(ret)
	}
	if size > maxPropertySize {
		return nil, errInvalidEventSchema
	}
	if size == 0 {
		return nil, nil
	}
	buffer := make([]byte, size)
	ret, _, _ = getProperty.Call(uintptr(unsafe.Pointer(d.record)), 0, 0, // #nosec G103 -- TDH reads the owned record during this call.
		uintptr(len(path)), uintptr(unsafe.Pointer(unsafe.SliceData(path))), uintptr(size), // #nosec G103 -- TDH reads the descriptors during this call.
		uintptr(unsafe.Pointer(unsafe.SliceData(buffer)))) // #nosec G103 -- TDH fills the field buffer during this call.
	if ret != 0 {
		return nil, windows.Errno(ret)
	}
	return buffer, nil
}

func utf16StringAt(data []byte, offset uint32) string {
	if offset == 0 || offset%2 != 0 || int(offset) >= len(data) {
		return ""
	}
	return utf16String(data[offset:])
}

func utf16String(data []byte) string {
	text := make([]uint16, 0, len(data)/2)
	for len(data) >= 2 {
		letter := binary.LittleEndian.Uint16(data)
		if letter == 0 {
			break
		}
		text = append(text, letter)
		data = data[2:]
	}
	return string(utf16.Decode(text))
}

func propertyValue(inType uint16, data []byte) any {
	switch inType {
	case 1: // Unicode string
		return utf16String(data)
	case 2: // ANSI string, including UTF-8 TraceLogging strings
		return strings.ToValidUTF8(strings.TrimRight(string(data), "\x00"), "\uFFFD")
	case 3: // INT8
		if len(data) == 1 {
			return int64(int8(data[0]))
		}
	case 4: // UINT8
		if len(data) == 1 {
			return int64(data[0])
		}
	case 5, 6: // INT16, UINT16
		if len(data) == 2 {
			value := binary.LittleEndian.Uint16(data)
			if inType == 5 {
				return int64(int16(value)) // #nosec G115 -- Interpret the signed INT16 payload bits.
			}
			return int64(value)
		}
	case 7, 8, 13, 20: // INT32, UINT32, BOOL, HEXINT32
		if len(data) == 4 {
			value := binary.LittleEndian.Uint32(data)
			if inType == 7 {
				return int64(int32(value)) // #nosec G115 -- Interpret the signed INT32 payload bits.
			}
			return int64(value)
		}
	case 9, 10, 21: // INT64, UINT64, HEXINT64
		if len(data) == 8 {
			value := binary.LittleEndian.Uint64(data)
			if inType == 9 {
				return int64(value) // #nosec G115 -- Interpret the signed INT64 payload bits.
			}
			if value <= math.MaxInt64 {
				return int64(value)
			}
			return int64(math.MaxInt64)
		}
	case 11: // FLOAT
		if len(data) == 4 {
			return float64(math.Float32frombits(binary.LittleEndian.Uint32(data)))
		}
	case 12: // DOUBLE
		if len(data) == 8 {
			return math.Float64frombits(binary.LittleEndian.Uint64(data))
		}
	case 15: // GUID
		if len(data) == 16 {
			return hex.EncodeToString(data)
		}
	case 17: // FILETIME
		if len(data) == 8 {
			value := binary.LittleEndian.Uint64(data)
			if value <= math.MaxInt64 {
				ticks := int64(value) - 116444736000000000
				if ticks >= math.MinInt64/100 && ticks <= math.MaxInt64/100 {
					return ticks * 100
				}
			}
		}
	}
	return data
}
