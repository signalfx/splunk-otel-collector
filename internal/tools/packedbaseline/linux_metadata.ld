/* Copyright Splunk, Inc.
 * SPDX-License-Identifier: Apache-2.0
 */

/* Append restoration after the regular constructors, including liblzma's. */
SECTIONS {
    .otelcol_init : {
        KEEP(*(.otelcol_init))
        HIDDEN(__init_array_end = .);
    }
    ASSERT(ADDR(.otelcol_init) == ADDR(.init_array) + SIZEOF(.init_array),
           "metadata initializer must immediately follow .init_array")
    ASSERT(SIZEOF(.otelcol_init) == 8, "expected one metadata initializer")
}
INSERT AFTER .init_array;

/* Reserve contiguous pages at the end of the writable segment. Keep native
 * read-only data available during restoration and compress Go's separately. */
SECTIONS {
    .otelcol_packed ALIGN(4096) : {
        __otelcol_packed_begin = .;
        BYTE(0)
        . += 64M - 1;
        __otelcol_packed_end = .;
    }
    .otelcol_metadata ALIGN(4096) : {
        __otelcol_metadata_begin = .;
        KEEP(*(.gopclntab))
        *go.o(.rodata)
        . = ALIGN(4096);
        __otelcol_metadata_end = .;
    }
}
INSERT BEFORE .bss;
