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
The standard Splunk server certificate path (`$SPLUNK_HOME/etc/auth/server.pem`)
requires `requireClientCert = true`. This preserves the client authentication
required by UF's documented stock certificate policy. Use a custom certificate
at a separate path for server-only TLS.

The receiver uses TLS 1.2 and 1.3 and recognizes the supported version names
and exclusions. It supports the ECDHE AES-GCM ciphers and P-256, P-384, and
P-521 curves from UF's packaged configuration. UF's CBC entries are omitted,
and an unsupported cipher expression produces an error. Encrypted keys,
certificate name constraints, custom Diffie-Hellman parameters, TLS
compression, and custom TLS 1.3 cipher lists produce configuration errors.
If the TLS 1.2 and TLS 1.3 group lists differ, the receiver uses their common
supported groups. The Collector uses its own TLS shutdown behavior and omits
UF's certificate logging.

UF closes stalled TLS handshakes after 60 seconds by default. In this receiver
a stalled handshake can hold an open socket and a read buffer until the client
disconnects or the receiver shuts down. Each TLS port allows up to 128 active
connections, including connections that are still handshaking. A configured
`sslServerHandshakeTimeout` triggers a startup warning.
A port cannot mix plaintext and TLS stanzas or conflicting TLS policies.

See the [TLS parity case](../../../../tests/parity/tests/tcp-ssl-event).
