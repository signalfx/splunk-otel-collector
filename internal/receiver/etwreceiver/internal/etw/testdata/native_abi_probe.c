// Copyright Splunk, Inc.
// Copyright The OpenTelemetry Authors
// SPDX-License-Identifier: Apache-2.0

#include <stddef.h>
#include <stdio.h>
#include <windows.h>
#include <evntrace.h>
#include <evntcons.h>

#define PRINT_SIZE(type) printf(#type " %zu\n", sizeof(type))
#define PRINT_OFFSET(type, field) \
    printf(#type "." #field " %zu\n", offsetof(type, field))

int main(void) {
    PRINT_SIZE(WNODE_HEADER);
    PRINT_SIZE(EVENT_TRACE_PROPERTIES);
    PRINT_OFFSET(EVENT_TRACE_PROPERTIES, LogFileMode);
    PRINT_OFFSET(EVENT_TRACE_PROPERTIES, LoggerNameOffset);
    PRINT_SIZE(EVENT_TRACE_LOGFILEW);
    PRINT_OFFSET(EVENT_TRACE_LOGFILEW, ProcessTraceMode);
    PRINT_OFFSET(EVENT_TRACE_LOGFILEW, EventRecordCallback);
    PRINT_OFFSET(EVENT_TRACE_LOGFILEW, Context);
    PRINT_SIZE(EVENT_RECORD);
    PRINT_OFFSET(EVENT_RECORD, ExtendedData);
    PRINT_OFFSET(EVENT_RECORD, UserContext);
    PRINT_SIZE(EVENT_HEADER);
    PRINT_OFFSET(EVENT_HEADER, EventDescriptor);
    PRINT_SIZE(EVENT_HEADER_EXTENDED_DATA_ITEM);
    PRINT_OFFSET(EVENT_HEADER_EXTENDED_DATA_ITEM, DataPtr);
    PRINT_SIZE(ENABLE_TRACE_PARAMETERS);
    PRINT_OFFSET(ENABLE_TRACE_PARAMETERS, EnableFilterDesc);
    PRINT_SIZE(EVENT_FILTER_DESCRIPTOR);
    return 0;
}
