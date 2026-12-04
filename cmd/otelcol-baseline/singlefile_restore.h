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

#ifndef BASELINE_SINGLEFILE_RESTORE_H
#define BASELINE_SINGLEFILE_RESTORE_H

#include <lzma.h>
#include <stdint.h>
#include <stdio.h>
#include <sys/mman.h>
#include <unistd.h>

static _Noreturn void fail(const char *message)
{
    fprintf(stderr, "could not restore embedded Go metadata: %s\n", message);
    _exit(125);
}

static void restore_go_metadata(const uint8_t *compressed, size_t compressed_size,
    uint8_t *target, size_t target_size)
{
    uint64_t limit = 64 * 1024 * 1024;
    size_t consumed = 0, produced = 0;
    lzma_ret result = lzma_stream_buffer_decode(&limit, 0, NULL, compressed,
        &consumed, compressed_size, target, &produced, target_size);
    if (result != LZMA_OK || consumed != compressed_size || produced != target_size) {
        fail("XZ payload did not decode to the expected size");
    }
    if (mprotect(target, target_size, PROT_READ) != 0) {
        fail("cannot protect restored metadata pages");
    }
}

#endif
