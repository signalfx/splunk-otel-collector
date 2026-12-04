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

"""Build a single executable that restores its Go metadata in memory."""

import argparse
import lzma
import os
from pathlib import Path
import platform
import shlex
import shutil
import struct
import subprocess
import tempfile

from linux_singlefile import pack_elf
from memory_pack import FILE_OFFSETS, PAGE_SIZE, S_ZEROFILL, UNCHANGED
from memory_pack import load_commands, name_at, sections
from pack import LC_SEGMENT_64, MACH_HEADER, SIZE_LIMIT, go_metadata_range, xz_link_arguments

METADATA_SEGMENT = b"__GO_META"
PAYLOAD_SEGMENT = b"__GO_PACK"
PAYLOAD_CAPACITY = 32 * 1024 * 1024
COMMAND_OFFSETS = {
    **FILE_OFFSETS,
    0x26: (8,),  # LC_FUNCTION_STARTS
    0x29: (8,),  # LC_DATA_IN_CODE
}


def segment_range(segment, section_name):
    if len(sections(segment)) != 1 or name_at(segment, 72) != section_name:
        raise ValueError(f"expected one {section_name!r} section")
    address, vm_size, offset, size = struct.unpack_from("<4Q", segment, 24)
    section_address, section_size, section_offset, _, relocation, relocations = (
        struct.unpack_from("<QQIIII", segment, 72 + 32)
    )
    if (not offset or offset % PAGE_SIZE or size % PAGE_SIZE or vm_size != size
            or address % PAGE_SIZE or not 0 < section_size <= size
            or address != section_address or offset != section_offset
            or relocation or relocations):
        raise ValueError(f"unexpected layout for {section_name!r}")
    return offset, size


def check_fixups(reference):
    # dyld applies fixups before the initializer. Neither of the sections
    # replaced by the packer may contain a fixup.
    process = subprocess.Popen(
        ["xcrun", "dyld_info", "-fixups", reference], stdout=subprocess.PIPE,
    )
    found = False
    with process.stdout as stream:
        for line in stream:
            fields = line.split(None, 1)
            if fields and fields[0] in (METADATA_SEGMENT, PAYLOAD_SEGMENT):
                found = True
    if process.wait() or found:
        raise ValueError("could not verify that metadata and payload segments have no fixups")


def pack_executable(reference, destination):
    original = reference.read_bytes()
    go_metadata_range(original)
    header = MACH_HEADER.unpack_from(original)
    commands = load_commands(original, header)
    segments = {bytes(name_at(item, 8)): item for cmd, item in commands if cmd == LC_SEGMENT_64}
    if METADATA_SEGMENT not in segments or PAYLOAD_SEGMENT not in segments:
        raise ValueError("reserved metadata or payload segment is missing")
    metadata, slot = segments[METADATA_SEGMENT], segments[PAYLOAD_SEGMENT]
    start, metadata_size = segment_range(metadata, b"__gopclntab")
    slot_start, slot_size = segment_range(slot, b"__packed_go")
    end = slot_start + slot_size
    if start + metadata_size != slot_start or end > len(original):
        raise ValueError("expected adjacent metadata and payload segments")
    check_fixups(reference)

    compressed = lzma.compress(original[start:slot_start], preset=6 | lzma.PRESET_EXTREME)
    payload = struct.pack("<Q", len(compressed)) + compressed
    padded_size = (len(payload) + PAGE_SIZE - 1) & -PAGE_SIZE
    if padded_size > slot_size:
        raise ValueError("compressed metadata exceeds the reserved payload capacity")
    moved = end - start - padded_size

    def shift_offset(item, index, encoding="<I"):
        value, = struct.unpack_from(encoding, item, index)
        if value >= end:
            struct.pack_into(encoding, item, index, value - moved)
        elif value >= start:
            raise ValueError(f"unexpected file offset in replaced segments: {value}")

    # Preserve each segment's virtual address and command index. Only the
    # on-disk ranges move. The metadata segment becomes anonymous zero-fill.
    struct.pack_into("<QQ", metadata, 40, start, 0)
    struct.pack_into("<I", metadata, 72 + 48, 0)
    struct.pack_into("<I", metadata, 72 + 64, S_ZEROFILL)
    struct.pack_into("<QQii", slot, 40, start, padded_size, 1, 1)
    struct.pack_into("<QI", slot, 72 + 40, len(payload), start)

    for command, item in commands:
        if command == LC_SEGMENT_64:
            if item is not metadata and item is not slot:
                shift_offset(item, 40, "<Q")
                for index in sections(item):
                    shift_offset(item, index + 48)
                    shift_offset(item, index + 56)
        elif command in COMMAND_OFFSETS:
            for field in COMMAND_OFFSETS[command]:
                shift_offset(item, field)
        elif command not in UNCHANGED and command != 0x2A:  # LC_SOURCE_VERSION
            raise ValueError(f"unsupported Mach-O load command {command:#x}")

    with destination.open("wb") as output:
        output.write(MACH_HEADER.pack(*header))
        for _, item in commands:
            output.write(item)
        output.write(memoryview(original)[MACH_HEADER.size + header[5]:start])
        output.write(payload.ljust(padded_size, b"\0"))
        output.write(memoryview(original)[end:])
    destination.chmod(0o755)
    subprocess.run(["codesign", "--force", "--sign", "-", destination], check=True)
    subprocess.run(["codesign", "--verify", "--strict", destination], check=True)
    size = destination.stat().st_size
    if size >= SIZE_LIMIT:
        raise ValueError(f"packed executable is {size} bytes, at or above {SIZE_LIMIT}")
    return size


def build(destination, version_flags):
    destination.parent.mkdir(parents=True, exist_ok=True)
    darwin = platform.system() == "Darwin"
    # The temporary linker input has a predictable, delimiter-free path for
    # clang's -Wl arguments. The final output is staged beside its destination.
    with tempfile.TemporaryDirectory(prefix="otelcol-singlefile.", dir="/tmp") as tmp:
        temp = Path(tmp)
        reference = temp / "reference"
        tags = "singlefilebaseline"
        go_flags = []
        if darwin:
            placeholder = temp / "placeholder"
            with placeholder.open("wb") as stream:
                stream.truncate(PAYLOAD_CAPACITY)
            linker_flags = (
                "-Wl,-rename_section,__TEXT,__gopclntab,__GO_META,__gopclntab "
                f"-Wl,-sectcreate,__GO_PACK,__packed_go,{placeholder} -Wl,-no_fixup_chains"
            )
        else:
            script = temp / "metadata.ld"
            shutil.copyfile(Path(__file__).with_name("linux_metadata.ld"), script)
            linker_flags = f"-static -Wl,-T,{script}"
            # Keep the pure-Go baseline's DNS and user lookups. Snowflake's
            # optional native MiniCore requires extracting and loading a library.
            tags += " netgo osusergo minicore_disabled"
            go_flags = ["-buildvcs=false", "-gcflags=all=-dwarf=false"]
        *cflags, xz_library = xz_link_arguments()
        env = dict(os.environ, CGO_ENABLED="1", CGO_CFLAGS=shlex.join(cflags),
                   CGO_LDFLAGS=shlex.quote(str(xz_library)))
        subprocess.run([
            "go", "build", "-trimpath", "-tags", tags, *go_flags,
            "-ldflags", f"-s -w -linkmode=external {version_flags} -extldflags '{linker_flags}'",
            "-o", reference, "./cmd/otelcol-baseline",
        ], env=env, check=True)
        with tempfile.TemporaryDirectory(prefix=".singlefile-baseline-", dir=destination.parent) as staging:
            candidate = Path(staging) / destination.name
            size = (pack_executable if darwin else pack_elf)(reference, candidate)
            if size >= SIZE_LIMIT:
                raise ValueError(f"packed executable is {size} bytes, at or above {SIZE_LIMIT}")
            os.replace(candidate, destination)
    print(f"{destination} is {size} bytes ({size / 1024**2:.2f} MiB)")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("destination", type=Path)
    parser.add_argument("--version-flags", default="")
    args = parser.parse_args()
    if (platform.system(), platform.machine()) not in {("Darwin", "arm64"), ("Linux", "x86_64")}:
        parser.error("the single-file baseline requires native macOS arm64 or Linux amd64")
    try:
        build(args.destination, args.version_flags)
    except (OSError, ValueError, struct.error, subprocess.CalledProcessError) as error:
        parser.exit(1, f"could not build single-file baseline: {error}\n")


if __name__ == "__main__":
    main()
