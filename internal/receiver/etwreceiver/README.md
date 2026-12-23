# Event Tracing for Windows Receiver

| Status | |
| --- | --- |
| Logs | Development |
| Distribution | Splunk Distribution of the OpenTelemetry Collector on Windows amd64 and arm64 |

The `etw` receiver streams live Event Tracing for Windows (ETW) events into a logs pipeline. Add the receiver and reference it from a logs pipeline to enable it. The Collector account needs permission to open the session and enable each provider.

```yaml
receivers:
  etw/process:
    session_name: OtelCollectorETW-Process
    session:
      on_conflict: fail
    providers:
      - name: Microsoft-Windows-Kernel-Process
        kind: manifest
        level: information
        event_ids: [1, 2]

exporters:
  debug:
    verbosity: detailed

service:
  pipelines:
    logs:
      receivers: [etw/process]
      exporters: [debug]
```

The example subscribes to a manifest provider through a standard ETW logger. Provider permissions and event availability depend on the Windows host.

## Session and batching settings

| Setting | Behavior |
| --- | --- |
| `session_name` | Defaults to `OtelCollectorETW` for the unnamed `etw` receiver in standard mode. Required for named receivers and attach mode. Windows treats names as case-insensitive. |
| `session.mode` | `standard` (default) owns the real-time session. `attach` opens an existing real-time session read-only and accepts neither `providers` nor `session.on_conflict`. |
| `session.on_conflict` | `replace` (default) attempts to stop an existing same-name logger and retries startup once. Use `fail` to leave the existing logger running. |
| `batching.max_size` | Maximum records per batch. Defaults to `512`. |
| `batching.max_duration` | Maximum time to accumulate a partial batch. Defaults to `100ms`. |

Two instances in the same Collector process share a case-insensitively named session when their resolved settings match. A settings mismatch fails startup. Across processes, replacement can interrupt the prior logger and discard buffered events. Use distinct session names for independent Collectors and choose `fail` when another tool may own the name.

If Windows or another controller ends a session unexpectedly, the affected receivers report a permanent component error. Restart the affected Collector after resolving the session conflict or restoring the external logger.

To consume an externally configured session, use the following receiver block and include `etw/existing` in a logs pipeline.

```yaml
receivers:
  etw/existing:
    session_name: MyExternalRealTimeLogger
    session:
      mode: attach
```

## Provider settings

List one or more providers in standard mode.

| Setting | Behavior |
| --- | --- |
| `name` or `guid` | Specify exactly one. A GUID uses the canonical hyphenated form. |
| `kind` | With `name`, choose `manifest` for strict Windows registered-name lookup or `tracelogging` to derive the GUID from the name. If omitted, the receiver tries registered-name lookup first and can fall back to TraceLogging. Explicit GUIDs also work with FIPS-only builds, which disallow the SHA-1 calculation used for TraceLogging names. |
| `level` | Native level threshold. Values are `critical`, `error`, `warning`, `information` (default), or `verbose`. |
| `keywords` | Native 64-bit match-any keyword mask (default `0`). A quoted hexadecimal string can express a full-width mask. |
| `event_ids` | Native inclusion filter for a registered manifest provider selected by name. Accepts up to 64 distinct unsigned 16-bit IDs. |
| `enable_in_containers` | Requests events and container IDs from eligible Windows process-isolated containers. Defaults to `false`. |

## Output and limitations

The receiver emits ETW timestamps, source severity and event name, along with `etw.*` header attributes and the payload fields Windows can decode. If the provider schema is unavailable, the record can still contain header attributes and a fallback event name of `etw.<id>`. Eligible container records carry `etw.container.id`.

- This development version supports standard and attach sessions. Classic kernel flags, system logger configuration, native payload predicates, additional scope filters, stack capture, and ETL files are outside the current configuration surface.
- For host collection from containers, provider opt-in and Windows process isolation are required. Hyper-V-isolated containers use their own Windows kernel.
- The receiver uses bounded in-memory queues. ETW and the receiver can drop records under load, and real-time sessions offer no replay.

Run the [host smoke harness](scripts/test-etw.ps1) with PowerShell 7 on a Windows test host using an administrator or Performance Log Users account.

```powershell
pwsh -File internal/receiver/etwreceiver/scripts/test-etw.ps1 -Case host -CollectorExe ./bin/otelcol_windows_amd64.exe
```

On a Windows Docker host with a compatible process-isolated image, use `-Case containers-tracelogging` for container attribution or `-Case containers` to include the DNS Client event-ID filter.
