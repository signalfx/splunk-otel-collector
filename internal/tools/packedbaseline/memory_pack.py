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

"""Pack the baseline's Go metadata into a dylib that restores it before Go starts."""

import argparse
import ctypes
import lzma
import os
from pathlib import Path
import platform
import struct
import subprocess
import tempfile

from pack import LC_SEGMENT_64, LOAD_COMMAND, MACH_HEADER, SIZE_LIMIT
from pack import go_metadata_range, xz_link_arguments

PAGE_SIZE = 16384
EXECUTABLE = "otelcol"
LIBRARY = "libotelcol_metadata.dylib"
LC_LOAD_DYLIB = 0xC
LC_UUID = 0x1B
S_ZEROFILL = 1
RENAME_SWAP = 0x2

# The Go internal linker's current Mach-O commands. Fail closed on another
# layout, especially chained fixups, rather than guessing which fields to move.
FILE_OFFSETS = {
    0x80000022: (8, 16, 24, 32, 40),  # LC_DYLD_INFO_ONLY
    0x2: (8, 16),                    # LC_SYMTAB
    0xB: (32, 40, 48, 56, 64, 72),   # LC_DYSYMTAB
    0x1D: (8,),                     # LC_CODE_SIGNATURE
}
UNCHANGED = {
    LC_LOAD_DYLIB,
    LC_UUID,
    0xE,         # LC_LOAD_DYLINKER
    0x32,        # LC_BUILD_VERSION
    0x80000028,  # LC_MAIN
}


def load_commands(image, header):
    position = MACH_HEADER.size
    end = position + header[5]
    commands = []
    for _ in range(header[4]):
        if position + LOAD_COMMAND.size > end:
            raise ValueError("truncated Mach-O load command")
        command, length = LOAD_COMMAND.unpack_from(image, position)
        if length < LOAD_COMMAND.size or position + length > end:
            raise ValueError("invalid Mach-O load command size")
        commands.append((command, bytearray(image[position:position + length])))
        position += length
    if position != end:
        raise ValueError("invalid Mach-O load command count")
    return commands


def sections(segment):
    if len(segment) < 72:
        raise ValueError("truncated Mach-O segment")
    count, = struct.unpack_from("<I", segment, 64)
    if len(segment) != 72 + count * 80:
        raise ValueError("invalid Mach-O section count")
    return range(72, len(segment), 80)


def name_at(item, offset):
    return item[offset:offset + 16].rstrip(b"\0")


def rewrite_executable(original, destination):
    metadata_start, metadata_end = go_metadata_range(original)
    header = list(MACH_HEADER.unpack_from(original))
    commands = load_commands(original, header)
    text_segments = [item for cmd, item in commands if cmd == LC_SEGMENT_64
                     and name_at(item, 8) == b"__TEXT"]
    uuids = [item[8:] for cmd, item in commands if cmd == LC_UUID]
    if len(text_segments) != 1 or len(uuids) != 1 or len(uuids[0]) != 16:
        raise ValueError("expected one __TEXT segment and an executable UUID")

    text = text_segments[0]
    offsets = sections(text)
    if not offsets or name_at(text, offsets[-1]) != b"__gopclntab":
        raise ValueError("expected Go metadata at the end of __TEXT")
    section = offsets[-1]
    address, vm_size, file_offset, end = struct.unpack_from("<4Q", text, 24)
    cut = (metadata_start + PAGE_SIZE - 1) & -PAGE_SIZE
    if (file_offset != 0 or end != vm_size or end % PAGE_SIZE or end > len(original)
            or not 0 <= end - metadata_end < PAGE_SIZE or cut >= metadata_end):
        raise ValueError("expected a page-aligned __TEXT with trailing Go metadata")

    # Keep the initial partial metadata page file-backed. The remainder of
    # the original virtual range stays in place and becomes zero-filled.
    removed = end - cut
    first_section_offset = min(struct.unpack_from("<I", text, i + 48)[0] for i in offsets)
    struct.pack_into("<Q", text, 48, cut)
    struct.pack_into("<QQIIIII", text, section + 32, address + cut, removed,
                     0, 14, 0, 0, S_ZEROFILL)

    def shift_offset(item, field, encoding="<I"):
        value, = struct.unpack_from(encoding, item, field)
        if value:
            if not end <= value <= len(original):
                raise ValueError(f"unexpected file offset in removed __TEXT tail: {value}")
            struct.pack_into(encoding, item, field, value - removed)

    for command, item in commands:
        if command == LC_SEGMENT_64:
            if item is not text:
                shift_offset(item, 40, "<Q")
                for index in sections(item):
                    shift_offset(item, index + 48)
                    shift_offset(item, index + 56)
        elif command in FILE_OFFSETS:
            for field in FILE_OFFSETS[command]:
                shift_offset(item, field)
        elif command not in UNCHANGED:
            raise ValueError(f"unsupported Mach-O load command {command:#x}")

    # Appending keeps the ordinals of the original dylib dependencies stable.
    install_name = f"@executable_path/{LIBRARY}".encode() + b"\0"
    command_size = (24 + len(install_name) + 7) & -8
    dependency = (struct.pack("<6I", LC_LOAD_DYLIB, command_size, 24, 0, 0, 0)
                  + install_name.ljust(command_size - 24, b"\0"))
    headers = b"".join(item for _, item in commands) + dependency
    old_end = MACH_HEADER.size + header[5]
    new_end = MACH_HEADER.size + len(headers)
    if new_end > first_section_offset or any(original[old_end:new_end]):
        raise ValueError("insufficient Mach-O header padding for initializer library")

    header[4] += 1
    header[5] = len(headers)
    with destination.open("wb") as output:
        output.write(MACH_HEADER.pack(*header))
        output.write(headers)
        output.write(memoryview(original)[new_end:cut])
        output.write(memoryview(original)[end:])
    destination.chmod(0o755)
    return original[cut:end], uuids[0]


def publish(candidate, destination):
    if destination.is_symlink():
        raise ValueError("destination must be a directory, not a symbolic link")
    if not destination.exists():
        candidate.rename(destination)
        return
    if not destination.is_dir() or {p.name for p in destination.iterdir()} != {EXECUTABLE, LIBRARY}:
        raise ValueError("refusing to replace an unrelated destination")
    # An atomic swap keeps each executable next to its matching library.
    rename = ctypes.CDLL(None, use_errno=True).renamex_np
    rename.argtypes = (ctypes.c_char_p, ctypes.c_char_p, ctypes.c_uint)
    if rename(os.fsencode(candidate), os.fsencode(destination), RENAME_SWAP):
        error = ctypes.get_errno()
        raise OSError(error, os.strerror(error), destination)


def build(original, destination):
    with tempfile.TemporaryDirectory(prefix=".memory-baseline-", dir=destination.parent) as tmp:
        temp = Path(tmp)
        bundle = temp / "bundle"
        bundle.mkdir()
        executable = bundle / EXECUTABLE
        library = bundle / LIBRARY
        metadata, uuid = rewrite_executable(original.read_bytes(), executable)
        payloads = {
            "__packed_go": lzma.compress(metadata, preset=6 | lzma.PRESET_EXTREME),
            "__go_image_uuid": uuid,
        }
        command = [
            "cc", "-dynamiclib", "-arch", "arm64", "-Os", "-Wall", "-Wextra", "-Werror",
            "-Wl,-dead_strip", "-Wl,-adhoc_codesign", f"-Wl,-install_name,@executable_path/{LIBRARY}",
            Path(__file__).with_name("restore.c"), *xz_link_arguments(), "-o", library,
        ]
        for name, data in payloads.items():
            path = temp / name
            path.write_bytes(data)
            for argument in ("-sectcreate", "__DATA_CONST", name, path):
                command.extend(("-Xlinker", argument))
        subprocess.run(command, check=True)
        subprocess.run(["codesign", "--force", "--sign", "-", executable], check=True)
        subprocess.run(["codesign", "--verify", "--strict", executable, library], check=True)
        size = executable.stat().st_size + library.stat().st_size
        if size >= SIZE_LIMIT:
            raise ValueError(f"executable and library total {size} bytes, at or above {SIZE_LIMIT}")
        publish(bundle, destination)
    print(f"{destination}: executable and library total {size} bytes ({size / 1024**2:.2f} MiB)")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("original", type=Path)
    parser.add_argument("destination", type=Path)
    args = parser.parse_args()
    if (platform.system(), platform.machine()) != ("Darwin", "arm64"):
        parser.error("the in-memory baseline requires macOS arm64")
    if args.destination.resolve() in args.original.resolve().parents:
        parser.error("original executable must be outside the destination directory")
    try:
        build(args.original, args.destination)
    except (OSError, ValueError, struct.error, subprocess.CalledProcessError) as error:
        parser.exit(1, f"could not pack in-memory baseline: {error}\n")


if __name__ == "__main__":
    main()
