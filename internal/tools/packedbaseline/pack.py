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

"""Build a macOS arm64 loader containing a baseline with XZ-compressed Go metadata."""

import argparse
import lzma
import mmap
import os
from pathlib import Path
import platform
import shlex
import struct
import subprocess
import tempfile

MACH_HEADER = struct.Struct("<8I")
LOAD_COMMAND = struct.Struct("<II")
MACHO_MAGIC_64 = 0xFEEDFACF
CPU_TYPE_ARM64 = 0x0100000C
MH_EXECUTE = 2
LC_SEGMENT_64 = 0x19
SIZE_LIMIT = 200 * 1024 * 1024


def go_metadata_range(image):
    if len(image) < MACH_HEADER.size:
        raise ValueError("truncated Mach-O header")
    magic, cpu, _, file_type, count, command_size, _, _ = MACH_HEADER.unpack_from(image)
    if (magic, cpu, file_type) != (MACHO_MAGIC_64, CPU_TYPE_ARM64, MH_EXECUTE):
        raise ValueError("expected a thin macOS arm64 Mach-O executable")
    position = MACH_HEADER.size
    commands_end = position + command_size
    if commands_end > len(image):
        raise ValueError("truncated Mach-O load commands")

    for _ in range(count):
        if position + LOAD_COMMAND.size > commands_end:
            raise ValueError("truncated Mach-O load command")
        command, length = LOAD_COMMAND.unpack_from(image, position)
        end = position + length
        if length < LOAD_COMMAND.size or end > commands_end:
            raise ValueError("invalid Mach-O load command size")
        if command == LC_SEGMENT_64:
            segment_size = 72
            section_size = 80
            if length < segment_size:
                raise ValueError("truncated Mach-O segment")
            section_count, = struct.unpack_from("<I", image, position + 64)
            if segment_size + section_count * section_size > length:
                raise ValueError("truncated Mach-O section table")
            for index in range(section_count):
                section = position + segment_size + index * section_size
                name = image[section:section + 16].rstrip(b"\0")
                if name == b"__gopclntab":
                    size, offset = struct.unpack_from("<QI", image, section + 40)
                    if not size or offset < commands_end or offset + size > len(image):
                        raise ValueError("invalid Go metadata section bounds")
                    return offset, offset + size
        position = end

    raise ValueError("Go metadata section __gopclntab is missing")


def xz_link_arguments():
    libdir = subprocess.check_output(
        ["pkg-config", "--variable=libdir", "liblzma"], text=True
    ).strip()
    cflags = shlex.split(subprocess.check_output(
        ["pkg-config", "--cflags", "liblzma"], text=True
    ))
    return [*cflags, Path(libdir) / "liblzma.a"]


def build_loader(original, destination):
    with original.open("rb") as stream, mmap.mmap(
        stream.fileno(), 0, access=mmap.ACCESS_READ
    ) as image:
        start, end = go_metadata_range(image)
        payload = {
            "__baseline_head": image[:start],
            "__baseline_xz": lzma.compress(image[start:end], preset=6 | lzma.PRESET_EXTREME),
            "__baseline_tail": image[end:],
            "__baseline_size": struct.pack("<Q", end - start),
        }

    with tempfile.TemporaryDirectory(prefix=".packed-baseline-", dir=destination.parent) as temp:
        temp = Path(temp)
        candidate = temp / "loader"
        command = [
            "cc", "-arch", "arm64", "-Os", "-Wall", "-Wextra", "-Werror",
            "-Wl,-dead_strip", "-Wl,-adhoc_codesign",
            Path(__file__).with_name("loader.c"), *xz_link_arguments(), "-o", candidate,
        ]
        for name, data in payload.items():
            path = temp / name
            path.write_bytes(data)
            for argument in ("-sectcreate", "__DATA_CONST", name, path):
                command.extend(("-Xlinker", argument))
        subprocess.run(command, check=True)
        size = candidate.stat().st_size
        if size >= SIZE_LIMIT:
            raise ValueError(f"packed baseline is {size} bytes, at or above {SIZE_LIMIT} bytes")
        os.replace(candidate, destination)
    print(f"{destination} is {size} bytes ({size / 1024**2:.2f} MiB)")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("original", type=Path)
    parser.add_argument("destination", type=Path)
    args = parser.parse_args()
    if platform.system() != "Darwin" or platform.machine() != "arm64":
        parser.error("packing requires macOS arm64")
    if args.original.resolve() == args.destination.resolve():
        parser.error("original and destination must be different files")
    try:
        build_loader(args.original, args.destination)
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        parser.exit(1, f"could not pack baseline: {error}\n")


if __name__ == "__main__":
    main()
