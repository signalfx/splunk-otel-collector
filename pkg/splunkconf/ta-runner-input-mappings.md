# Universal Forwarder input mappings for `enableTARunner`

The `splunkconf` provider reads a Splunk Universal Forwarder (UF) configuration directory and generates
an OpenTelemetry Collector logs pipeline. Enable the experimental `enableTARunner` feature gate and
launch the Collector with `--config=splunkconf:///path/to/etc`. The path is the directory containing
`system/` and `apps/`, including when the UF configuration directory is relocated. Use `?pipeline=<name>`
to emit `logs/<name>`. The default pipeline name is `uf`.

Configure `[hecout]` in `outputs.conf` with a destination URI and an HTTP Event Collector (HEC) token.
Other UF output types and per-input routing to them are outside this provider's output support. A
configuration with no supported inputs starts an idle pipeline. Review the provider's unclaimed-kind
warning for configured inputs that did not get a receiver. The warning reports stanza kinds without
logging targets or parameters.

## Input coverage

This inventory describes the Collector's input mappings and the corresponding UF inputs. A receiver's
availability does not imply support for every UF parameter or event format. Existing parity fixtures
exercise the configuration provider and receiver together. The parity suite pins UF 9.4.0 build
`6b4ebe426ca6`. Entries awaiting a native case describe the reference source and fixture needed to verify
them.

- **`[monitor://<path>]`**. Tailed file contents.
  [Monitor receiver](../splunkta/receiver/splunktamonitor).
  [Monitor cases](../../tests/parity/tests/monitor-lines) cover file selection, framing, encoding, and
  metadata. [App scoping](../../tests/parity/tests/app-scoped-input) and
  [defaults](../../tests/parity/tests/global-stanzas) have separate fixtures. Global path exclusions and
  restart behavior need additional tests.

- **`[batch://<path>]`**. Files read as a batch, with sinkhole deletion.
  [Batch receiver](../splunkta/receiver/splunktabatch).
  [Sinkhole parity](../../tests/parity/tests/batch-sinkhole) covers one supported move policy.

- **`[script://<command>]`**. Script or executable output.
  [Script receiver](../splunkta/receiver/splunktascript). Needs a UF-backed fixture with a script inside
  an app or a UF scripts directory. Bundled Windows WMI input uses its own helper and layered `wmi.conf`.

- **`[tcp:<port>]`, `[tcp://<port>]`, `[tcp://<sender>:<port>]`**. Raw TCP events.
  [TCP receiver](../splunkta/receiver/splunktatcp).
  [Port-only parity](../../tests/parity/tests/tcp-event) covers basic collection. The sender-qualified
  form still needs UF-compatible sender filtering and a separate bind setting.

- **`[tcp-ssl:<port>]`**. Raw TCP events over TLS. Needs a receiver mapping and a TLS client fixture. The
  input consumes `[SSL]` and applicable `server.conf` settings.

- **`[udp:<port>]`, `[udp://<port>]`, `[udp://<sender>:<port>]`**. Raw UDP datagrams.
  [UDP receiver](../splunkta/receiver/splunktaudp). [UDP event](../../tests/parity/tests/udp-event) and
  [datagram](../../tests/parity/tests/udp-datagrams) parity cover port-only inputs. The sender-qualified
  form still needs sender filtering and a separate bind setting.

- **`[splunktcp:<port>]`, `[splunktcp://<port>]`, `[splunktcp://<sender>:<port>]`**. Cooked
  Splunk-to-Splunk (S2S) events. Needs an S2S receiver and a separate UF sender fixture. The input
  consumes `[splunktcp]` and can use `[splunktcptoken://<name>]`.

- **`[splunktcp-ssl:<port>]`**. Cooked S2S events over TLS. Needs a receiver and a TLS-configured UF
  sender fixture. The input also consumes `[SSL]`.

- **`[fifo://<path>]`**. Named pipe contents on Unix. Needs a FIFO receiver and a fixture with successive
  writer connections.

- **`[fschange:<path>]`**. Filesystem change events. Needs a receiver and a fixture with file operations
  under included and excluded paths. The input can use named `[filter:…]` and global `[blacklist:…]`
  settings.

- **`[WinEventLog://<channel>]`**. Windows Event Log channel entries.
  [Windows Event Log receiver](../splunkta/receiver/splunktawineventlog). Needs a native Windows UF
  fixture for channel selection, event format, and checkpoints.

- **`[perfmon://<name>]`**. Windows performance counter samples. Needs a receiver and a native Windows
  counter fixture.

- **`[MonitorNoHandle://<path>]`**. Windows file monitoring designed to avoid holding files open. Needs a
  receiver and a native Windows fixture that writes, renames, and replaces the monitored file.

- **`[admon://<name>]`**. Active Directory object inventory and changes on Windows. Needs a receiver and
  a fixture with object updates in an isolated domain.

- **`[WinRegMon://<name>]`**. Windows Registry changes. Needs a receiver and a fixture with changes under
  an isolated registry key.

- **`[WinHostMon://<name>]`**. Windows host and system inventory. Needs a receiver and fixtures for the
  documented inventory types.

- **`[WinPrintMon://<name>]`**. Windows printer, spooler, or job changes. Needs a receiver and a native
  Windows spooler fixture.

- **`[WinNetMon://<name>]`**. Windows network activity events. Needs a receiver and a Windows connection
  fixture with process and endpoint metadata.

- **`[powershell://<name>]`, `[powershell2://<name>]`**. Windows PowerShell commands and scripts. Need
  receiver mappings and native fixtures for both schemes.

- **`[script://…splunk-wmi.path]` and `[WMI:<name>]` in `wmi.conf`**. Windows WMI query rows or event
  logs. Needs a receiver and native WMI query and event fixtures.

- **`[journald://<name>]`**. Linux systemd journal records. Needs a receiver mapping and a systemd or
  controlled journal fixture.

- **`[logd://<name>]`**. macOS unified log records. Needs a receiver and a native macOS fixture with an
  included and excluded message.

- **App-defined `[<scheme>://<name>]`**. Records produced by the app's modular input. Needs a general
  executor and a fixture with an app-defined scheme, defaults, and multiple stanzas. Bundled schemes
  require a fixture for the UF version and platform that ship them.

### Settings consumed by inputs

These stanzas govern other inputs or supply defaults.

- **`[default]` and unsectioned keys**. Defaults for built-in stanzas. Modular stanzas inherit `host` and
  `index` when their own stanza and scheme defaults omit them.

- **`[<scheme>]` for modular inputs, including `[WinEventLog]`, `[perfmon]`, `[powershell]`, and
  `[powershell2]`**. Scheme defaults. The provider merges them into the scheme's instances. A mapper can
  also request the merged scheme defaults before folding as needed.

- **`[tcp]`, `[udp]`, `[splunktcp]`, `[script]`**. Built-in settings read by the relevant input
  implementation.

- **`[SSL]`**. Shared TLS settings for listening inputs.

- **`[splunktcptoken://<name>]`**. Token configuration for S2S ingress.

- **`[blacklist:<path>]`**. Global path exclusion, distinct from a monitor stanza's `blacklist`
  parameter.

- **`[filter:<type>:<name>]`**. Named filters for filesystem change inputs.

The provider merges system and enabled app configuration before applying defaults. Input settings
supplied in the stanza take precedence over inherited defaults. See the
[parity test instructions](../../tests/parity/README.md) for the fixture layout and how to regenerate
verified results.

### Stanzas requiring a UF release check

- `[http]` and `[http://<name>]` configure HEC ingress on supported Splunk Enterprise roles. The UF
  source shares launcher code with those roles, so runtime activation needs verification for the UF
  releases under test. [HEC deployment documentation][hec-deployment].
- `[remote_queue:<name>]` and `[cloud_processor_smartbus_queue:<type>:<name>]` are shared configuration
  specifications for queue ingestion. Their processors are in the Enterprise input modules. Confirm with
  the target UF build before treating either as a UF input.

[hec-deployment]:
  https://help.splunk.com/en/splunk-enterprise/get-started/get-data-in/9.0/get-data-with-http-event-collector/scale-http-event-collector-with-distributed-deployments
