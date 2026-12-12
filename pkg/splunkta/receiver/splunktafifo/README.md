# Universal Forwarder FIFO input

With the `enableTARunner` feature gate enabled, the `splunkconf` provider
accepts `fifo://` stanzas in `inputs.conf` on Linux. Give the collector
service account ownership and read/write access to the pipe.

```sh
mkfifo -m 600 /var/run/myapp/feed.pipe
```

```ini
[fifo:///var/run/myapp/feed.pipe]
index = main
sourcetype = myapp:feed
```

The receiver takes an absolute path. It uses the path as the event source unless
the stanza sets `source`. It honors `host`, `index`, and `sourcetype` when set,
including values inherited from `[default]`. When no host or sourcetype is
configured, the receiver leaves those fields unset for downstream defaults.
Configure delivery in `outputs.conf`.

```ini
[hecout]
uri = https://splunk.example.com:8088
httpEventCollectorToken = REPLACE_WITH_HEC_TOKEN
sslVerifyServerCert = true
```

## Differences from Universal Forwarder

- UF ships with its FIFO pipeline disabled. Its native receiver requires
  `disabled = false` under `[pipeline:fifo]` in `default-mode.conf`. The
  collector reads enabled FIFO stanzas directly from `inputs.conf`.
- Collection uses the OpenTelemetry named-pipe reader on Linux. UF supports
  additional Unix platforms. If the pipe is missing at startup, the receiver
  logs a warning and retries once a second while the collector runs. A
  symlink or another file type at the configured path causes startup to fail.
  If such a path appears during a retry, the receiver logs an error and
  stops waiting. The receiver preserves ordinary permission bits and uses
  Linux procfs to open the validated pipe.
- Write UTF-8 text and terminate each record with a newline. The reader keeps
  the pipe open across writer disconnects. An unterminated fragment can
  continue into the next write, and the reader skips empty lines. Keep each
  record and its newline within the reader's 1 MiB buffer. An oversized line
  logs a scanner error, drops the bytes already buffered, and can emit the
  rest of the line as a separate event after a two-second retry. Outgoing
  records use the observation time.
- The receiver ignores the UF `queueSize` parameter and rejects a nonzero
  `persistentQueueSize`. It does not apply FIFO event breaking and other
  parsing rules from `props.conf` or `transforms.conf`.
- The [FIFO parity case](../../../../tests/parity/tests/fifo-events) compares
  complete lines from two writers and the configured metadata with a UF
  9.4.0 capture from macOS. Replay runs on Linux.
