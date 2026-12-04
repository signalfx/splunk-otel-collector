# Copyright Splunk, Inc.
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#      http://www.apache.org/licenses/LICENSE-2.0
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

"""Pack Go metadata at the end of a statically linked Linux amd64 ELF load segment."""

import lzma
import struct

ELF_HEADER = struct.Struct("<16sHHIQQQIHHHHHH")
PROGRAM_HEADER = struct.Struct("<II6Q")
SECTION_HEADER = struct.Struct("<II4QII2Q")

PAGE_SIZE = 4096
PT_LOAD = 1
PT_DYNAMIC = 2
PT_INTERP = 3
READ_WRITE = 6
SHT_PROGBITS = 1
SHT_RELA = 4
SHT_NOBITS = 8
SHT_REL = 9


def read_table(binary, layout, offset, count):
    if not offset or not count or offset + count * layout.size > len(binary):
        raise ValueError("truncated or missing ELF header table")
    return [list(layout.unpack_from(binary, offset + i * layout.size)) for i in range(count)]


def read_sections(binary, sections, string_index):
    if string_index >= len(sections):
        raise ValueError("missing ELF section names")
    names_offset, names_size = sections[string_index][4:6]
    if names_offset + names_size > len(binary):
        raise ValueError("truncated ELF section names")
    names = binary[names_offset:names_offset + names_size]
    result = {}
    for section in sections:
        name_index = section[0]
        end = names.find(b"\0", name_index)
        if end < 0:
            raise ValueError("invalid ELF section name")
        result[names[name_index:end]] = section
    return result


def check_relocations(binary, sections, start, end):
    # Even a static libc uses startup relocations for IFUNCs. The initializer
    # must not overwrite the results of any relocation in the packed ranges.
    for section in sections:
        if section[1] not in (SHT_REL, SHT_RELA):
            continue
        offset, size = section[4:6]
        entry_size = 24 if section[1] == SHT_RELA else 16
        if section[9] != entry_size or size % entry_size or offset + size > len(binary):
            raise ValueError("invalid ELF relocation table")
        for entry in range(offset, offset + size, entry_size):
            address, = struct.unpack_from("<Q", binary, entry)
            if start <= address < end:
                raise ValueError("unexpected relocation in packed ELF sections")


def pack_elf(reference, destination):
    original = reference.read_bytes()
    header = list(ELF_HEADER.unpack_from(original))
    if (header[0][:7] != b"\x7fELF\x02\x01\x01" or header[1:3] != [2, 62]
            or header[8:10] != [ELF_HEADER.size, PROGRAM_HEADER.size]
            or header[11] != SECTION_HEADER.size):
        raise ValueError("expected a native amd64 ELF executable")
    program_offset, section_offset = header[5:7]
    programs = read_table(original, PROGRAM_HEADER, program_offset, header[10])
    sections = read_table(original, SECTION_HEADER, section_offset, header[12])
    if any(item[0] in (PT_DYNAMIC, PT_INTERP) for item in programs):
        raise ValueError("expected a statically linked ELF executable")
    named = read_sections(original, sections, header[13])
    if b".otelcol_packed" not in named or b".otelcol_metadata" not in named:
        raise ValueError("missing packed payload or Go metadata section")
    slot, metadata = named[b".otelcol_packed"], named[b".otelcol_metadata"]
    slot_address, start, slot_size = slot[3:6]
    metadata_address, metadata_offset, metadata_size = metadata[3:6]
    end = metadata_offset + metadata_size
    program_end = program_offset + header[10] * PROGRAM_HEADER.size
    if (slot[1] != SHT_PROGBITS or metadata[1] != SHT_PROGBITS
            or not slot_size or not metadata_size
            or any(value % PAGE_SIZE for value in
                   (start, slot_size, metadata_size, slot_address, metadata_address))
            or start + slot_size != metadata_offset
            or slot_address + slot_size != metadata_address
            or not ELF_HEADER.size <= program_offset <= program_end <= start
            or not end <= section_offset):
        raise ValueError("expected aligned, contiguous ELF metadata and payload sections")

    targets = [item for item in programs if item[0:2] == [PT_LOAD, READ_WRITE]
               and item[2] <= start and item[2] + item[5] == end
               and item[3] + start - item[2] == slot_address and item[6] >= item[5]]
    if len(targets) != 1:
        raise ValueError("expected packed sections at the end of one writable load segment")
    target = targets[0]
    for program in programs:
        if program is not target and program[5] and program[2] < end and start < program[2] + program[5]:
            raise ValueError("another ELF program header overlaps the packed sections")
    for section in sections:
        if (section is not slot and section is not metadata and section[1] != SHT_NOBITS
                and section[5] and section[4] < end and start < section[4] + section[5]):
            raise ValueError("another ELF section overlaps the packed sections")
    check_relocations(original, sections, slot_address, metadata_address + metadata_size)

    compressed = lzma.compress(original[metadata_offset:end], preset=6 | lzma.PRESET_EXTREME)
    payload = struct.pack("<Q", len(compressed)) + compressed
    padded = (len(payload) + PAGE_SIZE - 1) & -PAGE_SIZE
    if padded > slot_size:
        raise ValueError("compressed metadata exceeds the reserved ELF payload capacity")
    removed = end - start - padded
    file_end = start + padded

    target[5] = file_end - target[2]
    for program in programs:
        if program is not target and program[2] >= end:
            program[2] -= removed
            if program[0] == PT_LOAD and program[7] and (program[2] - program[3]) % program[7]:
                raise ValueError("packing would misalign an ELF load segment")
    slot[5] = len(payload)
    metadata[1] = SHT_NOBITS
    metadata[4] = file_end
    for section in sections:
        if section is not slot and section is not metadata:
            if section[4] >= end:
                section[4] -= removed
            elif section[1] == SHT_NOBITS and section[4] >= start:
                section[4] = file_end
    header[6] = section_offset - removed

    section_end = section_offset + len(sections) * SECTION_HEADER.size
    with destination.open("wb") as output:
        output.write(ELF_HEADER.pack(*header))
        output.write(memoryview(original)[ELF_HEADER.size:program_offset])
        for program in programs:
            output.write(PROGRAM_HEADER.pack(*program))
        output.write(memoryview(original)[program_end:start])
        output.write(payload.ljust(padded, b"\0"))
        output.write(memoryview(original)[end:section_offset])
        for section in sections:
            output.write(SECTION_HEADER.pack(*section))
        output.write(memoryview(original)[section_end:])
    destination.chmod(0o755)
    return destination.stat().st_size
