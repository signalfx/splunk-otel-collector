//go:build linux && amd64 && cgo && singlefilebaseline

// Copyright Splunk, Inc.
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//      http://www.apache.org/licenses/LICENSE-2.0
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

#include "singlefile_restore.h"
#include <string.h>

// cgo also links a temporary executable without our linker script.
// The final native link provides all four definitions.
extern const uint8_t __otelcol_packed_begin[] __attribute__((weak));
extern const uint8_t __otelcol_packed_end[] __attribute__((weak));
extern uint8_t __otelcol_metadata_begin[] __attribute__((weak));
extern const uint8_t __otelcol_metadata_end[] __attribute__((weak));

static void restore_metadata(void)
{
    uintptr_t packed = (uintptr_t)__otelcol_packed_begin;
    uintptr_t packed_end = (uintptr_t)__otelcol_packed_end;
    uintptr_t target = (uintptr_t)__otelcol_metadata_begin;
    uintptr_t target_end = (uintptr_t)__otelcol_metadata_end;
    size_t page = (size_t)getpagesize();
    uint64_t compressed_size;
    if (packed == 0 || packed_end <= packed || packed_end - packed < sizeof(compressed_size) ||
        target == 0 || target_end <= target || packed_end != target ||
        packed % page != 0 || target % page != 0 || target_end % page != 0) {
        fail("invalid ELF metadata layout");
    }

    memcpy(&compressed_size, (const void *)packed, sizeof(compressed_size));
    if (compressed_size == 0) {
        // The reference build still has the full file-backed metadata.
        return;
    }
    if (compressed_size > packed_end - packed - sizeof(compressed_size)) {
        fail("invalid compressed metadata length");
    }
    restore_go_metadata((const uint8_t *)packed + sizeof(compressed_size),
        compressed_size, (uint8_t *)target, target_end - target);
    if (mprotect((void *)packed, packed_end - packed, PROT_READ) != 0) {
        fail("cannot protect compressed metadata pages");
    }
}

// Some static liblzma builds select their CRC implementation in a constructor.
// The linker places this callback after the normal libc initialization array.
static void (*const initialize_metadata)(void)
    __attribute__((used, section(".otelcol_init"))) = restore_metadata;
