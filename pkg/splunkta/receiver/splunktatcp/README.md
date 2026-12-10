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
data. A host in the stanza matches a
remote address. DNS names in the stanza are resolved when the receiver is built.
Stanzas on the same port use one socket. The first matching sender-specific
stanza supplies metadata and parsing, with the first port-only stanza as
fallback. The port's last stanza in name order sets the listener's
`acceptFrom`, falling back to `[splunktcp]` and then `*`.

Supported `acceptFrom` rules contain IP addresses, CIDR blocks, and `*`.
The first matching rule decides whether to accept a sender, and `!` marks a
deny rule. An unmatched peer is rejected before reading data. An empty
`acceptFrom` denies all connections. Hostname and hostname wildcard rules
produce a configuration error.

`connection_host` defaults to `dns`, with the peer's IP used if a DNS lookup
fails. Set it to `ip` for the numeric peer address or `none` to use the
configured host. The input uses `tcp:<port>` for source and `tcp-raw` for
sourcetype when those fields are unset. The receiver applies the existing
Collector props and transforms support for the selected stanza.

The receiver uses the Collector's bounded TCP record reader. UF's persistent
queue and required raw stream header produce configuration errors when
requested. Queue sizing and UF's end-of-event idle timer are omitted. An
explicit IPv6 `SPLUNK_BINDIP` selects a local IPv6 address. Wildcard IPv6
modes without an explicit local address produce a configuration error.
Cooked Splunk-to-Splunk stanzas have a separate wire protocol.

See the [sender-filter parity case](../../../../tests/parity/tests/tcp-sender-filter).

## TLS input

Use `[tcp-ssl:<port>]` to receive the same raw records over TLS. Port settings
override `[SSL]` in `inputs.conf`.

```ini
[SSL]
serverCert = $SPLUNK_HOME/etc/auth/input-server.pem
requireClientCert = true
sslRootCAPath = $SPLUNK_HOME/etc/auth/input-client-ca.pem
sslVersions = tls1.2, tls1.3

[tcp-ssl:1515]
connection_host = ip
index = network
```

Supply a PEM certificate and unencrypted key in `serverCert`, or set
`privKeyPath` for a separate key file. Paths can use `$SPLUNK_HOME` relative
to the translated installation or `$SPLUNK_ETC` for the configuration root.
When `requireClientCert` is enabled, the client CA must be supplied through
the port or `[SSL]` settings, or through
`server.conf [sslConfig]/sslRootCAPath` as a fallback.

The receiver uses TLS 1.2 and 1.3 and recognizes the supported version names
and exclusions. It supports the ECDHE AES-GCM ciphers and P-256, P-384, and
P-521 curves from UF's packaged configuration. UF's CBC entries are omitted,
and an unsupported cipher expression produces an error. Encrypted keys,
certificate name constraints, custom Diffie-Hellman parameters, TLS
compression, and custom TLS 1.3 cipher lists produce configuration errors.
If the TLS 1.2 and TLS 1.3 group lists differ, the receiver uses their common
supported groups. The Collector uses its own TLS
shutdown behavior and omits UF's handshake timer and certificate logging.
A port cannot mix plaintext and TLS stanzas or conflicting TLS policies.

See the [TLS parity case](../../../../tests/parity/tests/tcp-ssl-event).
