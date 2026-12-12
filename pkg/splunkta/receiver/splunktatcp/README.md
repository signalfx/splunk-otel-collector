# Raw TCP input

`splunkconf` maps `[tcp:<port>]`, `[tcp://<port>]`, and
`[tcp://<sender>:<port>]` to a raw TCP log receiver. IPv6 sender addresses
use brackets. Raw TCP uses the Collector's TCP input and emits newline-delimited
records. Send the output to Splunk through `[hecout]`.

```ini
[tcp://192.0.2.27:1514]
connection_host = none
host = edge-sender
index = network
source = edge
acceptFrom = 192.0.2.0/24
```

The receiver binds to `SPLUNK_BINDIP` from `splunk-launch.conf` or the
environment, defaulting to all IPv4 interfaces. The Collector may open a
dual-stack wildcard socket. An IPv4 input rejects IPv6 peers before reading
data. A sender selector must be a specific IP address in the listener's address
family. Use a port-only stanza to listen for any sender allowed by `acceptFrom`.
The Collector rejects hostname selectors, which UF can resolve using forward DNS.
Stanzas on the same port use one socket. The first matching sender-specific
stanza supplies metadata and parsing, with the first port-only stanza as
fallback.

A stanza's explicit `acceptFrom` applies to every sender on the shared port,
including senders configured by stanzas that omit it. Conflicting explicit
rules cause a configuration error. If no stanza sets `acceptFrom`, the port
inherits it from `[splunktcp]` or uses `*`. UF appends each stanza's effective
ACL in stanza-name order, which can allow an earlier rule to take precedence
over a later restriction.

Supported `acceptFrom` rules contain IP addresses, CIDR blocks, and `*`.
The first matching rule decides whether to accept a sender, and `!` marks a
deny rule. An unmatched peer is rejected before reading data. An empty
`acceptFrom` denies all connections. Hostname and hostname wildcard rules
produce a configuration error.

`connection_host` defaults to `dns`. Accepted connections resolve the peer
name on demand, with a 500 ms lookup timeout. The receiver caches names and IP
fallbacks for up to five minutes. Set it to `ip` for the numeric peer address
or `none` to use the configured host. The input uses `tcp:<port>` for source
and `tcp-raw` for sourcetype when those fields are unset. The receiver applies the existing
Collector props and transforms support for the selected stanza.

The receiver uses the Collector's bounded TCP record reader. UF's persistent
queue and required raw stream header produce configuration errors when
requested. Queue sizing and UF's end-of-event idle timer are omitted. An
explicit IPv6 `SPLUNK_BINDIP` selects a local IPv6 address. Wildcard IPv6
modes without an explicit local address produce a configuration error.
TLS and cooked Splunk-to-Splunk stanzas use separate input behavior.

See the [sender-filter parity case](../../../../tests/parity/tests/tcp-sender-filter).
