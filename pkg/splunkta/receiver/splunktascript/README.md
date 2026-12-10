# Scripted input compatibility

Use `[script://./bin/sample.sh]` in an app's `inputs.conf` to run an
executable relative to the app directory. Absolute executable paths are
also supported by the receiver.

```ini
[script://./bin/sample.sh]
interval = -1
source = sample
sourcetype = sample
index = main
```

Enable the experimental `enableTARunner` feature gate and use an
`[hecout]` stanza in `outputs.conf` to forward the output. The configured
executable runs with the Collector service account's permissions. The
receiver uses each complete stdout line as a log record. Configure
`source`, `host`, `sourcetype`, and `index` in the stanza as needed.

A positive numeric `interval` starts the executable at startup and waits
that many seconds after each run. The default is 60 seconds. An interval
of `-1` runs once at startup and `0` restarts the executable after each run.
A failed run waits at least one second before retrying.

## Differences from the Universal Forwarder

The receiver takes an executable path. Command-line arguments, `.path`
pointers, Splunk environment variable expansion in paths, cron,
interpreter selection, and Splunk session tokens via `passAuth` are
outside the supported options. Stderr is excluded from collection.
The receiver reports an error for a stdout line that exceeds 1 MiB and
stops the current execution. Shutdown cancels the running executable and
closes the receiver's pipe.

The [script startup fixture](../../../../tests/parity/tests/script-stdout)
checks app-relative resolution, one startup record, and configured event
metadata through `splunkconf`.
