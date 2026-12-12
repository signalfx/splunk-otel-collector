# Monitor input

The `splunkconf` provider maps each enabled `[monitor://<path>]` stanza to a log receiver. The receiver uses the OpenTelemetry file input and forwards through the Collector's Splunk HEC exporter.

```ini
[monitor:///var/log/example]
index = example
sourcetype = example_events
whitelist = \.log$

[blacklist:/var/log/example/private]
```

The receiver supports file paths, directory paths, and glob patterns. It uses a stanza's `whitelist` and `blacklist` expressions to filter file paths and preserves configured `host`, `source`, `sourcetype`, and `index`. It reads newline-delimited events without stripping space from their contents. Specify `CHARSET` in the sourcetype's `props.conf` stanza to use a supported encoding other than UTF-8.

An enabled global `[blacklist:<path>]` rule applies to every monitor stanza. Global rules use literal path prefixes. For example, the rule above excludes both `private.log` and files under `private/`. The path must be absolute after expanding `$SPLUNK_HOME` and `$SPLUNK_ETC`. Set `SPLUNK_HOME` when the location cannot be inferred from a configuration directory named `etc`. The provider uses its configured root for `SPLUNK_ETC`.

## Differences from Universal Forwarder

- The monitor receiver uses file globbing and line framing. It does not implement UF's full wildcard, archive, event-breaking, or fishbucket behavior. A directory input discovers its direct children. Use a suitable recursive glob for deeper paths.
- Global exclusions check the configured and resolved file paths before sending events. On Unix the receiver also excludes directly matching paths at discovery. On macOS, the receiver checks the filesystem’s case sensitivity at startup. When the filesystem does not report a case policy, the receiver excludes case variants. A file accessed through a link can be opened by the file reader before the resolved path check drops its events.
- The file input captures a resolved path on Unix when it opens the file. On Windows the receiver resolves the path before forwarding a batch because the upstream reader does not record the resolved Windows path. When resolution fails, including when a file disappears after rotation, the receiver drops the affected records and emits a debug log. Changes to a link or directory junction while a file remains open can affect the result.
- Global exclusions apply only to monitor inputs. A `batch://` stanza can still forward and delete a file that matches a global blacklist rule. Keep excluded files outside batch input paths.
- The receiver does not import UF's file checkpoint state. A Collector restart can reread records.

The [monitor parity fixtures](../../../../tests/parity/tests/monitor-lines) cover data collection through `splunkconf`. The [global blacklist case](../../../../tests/parity/tests/monitor-global-blacklist) checks that excluded records do not reach Splunk.
