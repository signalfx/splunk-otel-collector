// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

//go:build windows && (amd64 || arm64)

package etw

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	providerListHeaderSize = 8
	providerInfoSize       = 24
	maxProviderListBytes   = 16 << 20
	manifestSchemaSource   = 0
)

var (
	ErrProviderNotFound = errors.New("registered ETW provider not found")
	nativeEnumProviders = windows.NewLazySystemDLL("tdh.dll").NewProc("TdhEnumerateProviders")
)

// ResolveProvider looks up a registered manifest or WBEM provider by name.
// Only manifest providers are eligible for stable event-ID filtering.
func ResolveProvider(name string) (GUID, bool, error) {
	var data []byte
	// Registration may change between the sizing and enumeration calls.
	for range 4 {
		size := uint32(len(data))                                                                                                 // #nosec G115 -- The allocation below caps the provider list size.
		status, _, _ := nativeEnumProviders.Call(uintptr(unsafe.Pointer(unsafe.SliceData(data))), uintptr(unsafe.Pointer(&size))) // #nosec G103 -- TDH fills this buffer synchronously.
		if status == 0 {
			if int(size) > len(data) {
				return GUID{}, false, errors.New("TdhEnumerateProviders returned an invalid provider list size")
			}
			return lookupNativeProvider(data[:size], name)
		}
		if status != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			return GUID{}, false, traceStatus("TdhEnumerateProviders", status)
		}
		if size > maxProviderListBytes || int(size) <= len(data) {
			return GUID{}, false, fmt.Errorf("TdhEnumerateProviders requested an invalid provider list size of %d bytes", size)
		}
		data = make([]byte, size)
	}
	return GUID{}, false, errors.New("TdhEnumerateProviders could not retrieve a stable provider list")
}

func lookupNativeProvider(data []byte, wanted string) (GUID, bool, error) {
	if len(data) < providerListHeaderSize {
		return GUID{}, false, errors.New("TdhEnumerateProviders returned a truncated provider list")
	}
	count := int(binary.LittleEndian.Uint32(data[:4]))
	if count > (len(data)-providerListHeaderSize)/providerInfoSize {
		return GUID{}, false, errors.New("TdhEnumerateProviders returned a truncated provider list")
	}
	lastEntry := providerListHeaderSize + count*providerInfoSize
	for i := range count {
		offset := providerListHeaderSize + i*providerInfoSize
		entry := data[offset : offset+providerInfoSize]
		nameOffset := int(binary.LittleEndian.Uint32(entry[20:24]))
		if nameOffset < lastEntry || nameOffset > len(data)-2 || nameOffset%2 != 0 {
			continue
		}
		wide := unsafe.Slice((*uint16)(unsafe.Pointer(&data[nameOffset])), (len(data)-nameOffset)/2) // #nosec G103 -- The offset is aligned and bounded by the returned buffer.
		if strings.EqualFold(windows.UTF16ToString(wide), wanted) {
			guid := GUID{
				Data1: binary.LittleEndian.Uint32(entry[:4]),
				Data2: binary.LittleEndian.Uint16(entry[4:6]),
				Data3: binary.LittleEndian.Uint16(entry[6:8]),
				Data4: [8]byte(entry[8:16]),
			}
			return guid, binary.LittleEndian.Uint32(entry[16:20]) == manifestSchemaSource, nil
		}
	}
	return GUID{}, false, fmt.Errorf("%w: %s", ErrProviderNotFound, wanted)
}
