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

#include <dlfcn.h>
#include <lzma.h>
#include <mach-o/dyld.h>
#include <mach-o/getsect.h>
#include <stdint.h>
#include <stdio.h>
#include <string.h>
#include <sys/mman.h>
#include <unistd.h>

struct metadata_range {
    uint8_t *address;
    size_t size;
};

static void fail(const char *message)
{
    fprintf(stderr, "could not restore baseline metadata: %s\n", message);
    _exit(125);
}

static struct metadata_range memory_range(const uint8_t *uuid)
{
    const struct mach_header_64 *main = (const void *)_dyld_get_image_header(0);
    if (!main || main->magic != MH_MAGIC_64) {
        fail("missing executable header");
    }
    const struct segment_command_64 *text = NULL;
    const struct uuid_command *image_uuid = NULL;
    const struct load_command *command = (const void *)(main + 1);
    for (uint32_t i = 0; i < main->ncmds; i++) {
        if (command->cmd == LC_UUID) {
            image_uuid = (const void *)command;
        } else if (command->cmd == LC_SEGMENT_64) {
            const struct segment_command_64 *segment = (const void *)command;
            if (strncmp(segment->segname, "__TEXT", sizeof(segment->segname)) == 0) {
                text = segment;
            }
        }
        command = (const void *)((const uint8_t *)command + command->cmdsize);
    }
    if (!image_uuid || memcmp(image_uuid->uuid, uuid, sizeof(image_uuid->uuid)) != 0) {
        fail("initializer library does not match the executable");
    }
    if (!text || !text->nsects || text->fileoff != 0 || text->vmsize <= text->filesize) {
        fail("missing reserved __TEXT tail");
    }

    // Remap only the zero-filled tail, which starts beyond any code or
    // file-backed bytes. Keep the restored pages non-executable.
    const struct section_64 *sections = (const void *)(text + 1);
    const struct section_64 *tail = &sections[text->nsects - 1];
    uintptr_t address = (uintptr_t)main + text->filesize;
    size_t size = text->vmsize - text->filesize;
    size_t page = (size_t)getpagesize();
    if (strncmp(tail->sectname, "__gopclntab", sizeof(tail->sectname)) != 0 ||
        (tail->flags & SECTION_TYPE) != S_ZEROFILL || tail->offset != 0 ||
        tail->addr != text->vmaddr + text->filesize || tail->size != size ||
        address % page != 0 || size % page != 0) {
        fail("invalid zero-filled Go metadata range");
    }
    return (struct metadata_range){(uint8_t *)address, size};
}

// dyld calls this before the executable's Go entry point.
static void restore(void) __attribute__((constructor));
static void restore(void)
{
    Dl_info info;
    if (!dladdr((const void *)&restore, &info)) {
        fail("cannot locate initializer library");
    }
    const struct mach_header_64 *library = info.dli_fbase;
    unsigned long packed_size = 0, uuid_size = 0;
    const uint8_t *packed = getsectiondata(library, "__DATA_CONST", "__packed_go", &packed_size);
    const uint8_t *uuid = getsectiondata(library, "__DATA_CONST", "__go_image_uuid", &uuid_size);
    if (!packed || !packed_size || !uuid || uuid_size != 16) {
        fail("missing embedded metadata or executable UUID");
    }

    struct metadata_range target = memory_range(uuid);
    if (mmap(target.address, target.size, PROT_READ | PROT_WRITE,
            MAP_ANON | MAP_PRIVATE | MAP_FIXED, -1, 0) != target.address) {
        fail("cannot map metadata pages");
    }

    uint64_t limit = 64 * 1024 * 1024;
    size_t consumed = 0, produced = 0;
    lzma_ret result = lzma_stream_buffer_decode(&limit, 0, NULL, packed, &consumed,
        packed_size, target.address, &produced, target.size);
    if (result != LZMA_OK || consumed != packed_size || produced != target.size) {
        fail("XZ payload did not decode to the expected size");
    }
    if (mprotect(target.address, target.size, PROT_READ) != 0) {
        fail("cannot protect restored metadata pages");
    }
}
