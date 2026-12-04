//go:build darwin && arm64 && cgo && singlefilebaseline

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
#include <mach-o/dyld.h>
#include <mach-o/getsect.h>
#include <mach-o/ldsyms.h>
#include <mach/vm_prot.h>
#include <string.h>

static const struct segment_command_64 *metadata_segment(void)
{
    const struct load_command *command = (const void *)(&_mh_execute_header + 1);
    for (uint32_t i = 0; i < _mh_execute_header.ncmds; i++) {
        if (command->cmd == LC_SEGMENT_64) {
            const struct segment_command_64 *segment = (const void *)command;
            if (strncmp(segment->segname, "__GO_META", sizeof(segment->segname)) == 0) {
                return segment;
            }
        }
        command = (const void *)((const uint8_t *)command + command->cmdsize);
    }
    fail("missing metadata segment");
}

// dyld calls this initializer before the Go runtime starts.
static void restore_metadata(void) __attribute__((constructor));
static void restore_metadata(void)
{
    const struct segment_command_64 *segment = metadata_segment();
    unsigned long payload_size = 0;
    const uint8_t *payload = getsectiondata(&_mh_execute_header, "__GO_PACK",
        "__packed_go", &payload_size);
    uint64_t compressed_size;
    if (!payload || payload_size < sizeof(compressed_size)) {
        fail("missing compressed metadata");
    }
    memcpy(&compressed_size, payload, sizeof(compressed_size));
    if (segment->filesize != 0 && compressed_size == 0) {
        // The reference build has its complete, file-backed metadata.
        return;
    }

    uintptr_t address = segment->vmaddr + (uintptr_t)_dyld_get_image_vmaddr_slide(0);
    size_t page = (size_t)getpagesize();
    if (segment->filesize != 0 || segment->nsects != 1 || segment->vmsize == 0 ||
        segment->initprot != (VM_PROT_READ | VM_PROT_WRITE) ||
        (segment->maxprot & VM_PROT_EXECUTE) != 0 ||
        address % page != 0 || segment->vmsize % page != 0 ||
        compressed_size == 0 || compressed_size > payload_size - sizeof(compressed_size)) {
        fail("invalid packed layout");
    }
    const struct section_64 *section = (const void *)(segment + 1);
    if (strncmp(section->sectname, "__gopclntab", sizeof(section->sectname)) != 0 ||
        (section->flags & SECTION_TYPE) != S_ZEROFILL || section->offset != 0 ||
        section->addr != segment->vmaddr || section->size > segment->vmsize) {
        fail("invalid metadata section");
    }

    restore_go_metadata(payload + sizeof(compressed_size), compressed_size,
        (uint8_t *)address, segment->vmsize);
}
