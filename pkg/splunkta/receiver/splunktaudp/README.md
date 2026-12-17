# UDP input compatibility

The `splunkconf` provider maps `[udp:<port>]`, `[udp://<port>]`, and
`[udp://<sender-ip>:<port>]` to `splunk_ta_udp`. The receiver reads UDP
with the OpenTelemetry Collector stanza UDP operator.

```ini
[udp://1514]
acceptFrom = 192.0.2.0/24
connection_host = ip
sourcetype = my_udp
index = main
```

Configure `[hecout]` in `outputs.conf` to send the resulting records to
Splunk. The host in a sender-qualified stanza selects a remote IP. Set
`SPLUNK_BINDIP` in `splunk-launch.conf` or the process environment to
select a local address. The receiver binds to `0.0.0.0` by default.
Sender addresses must be specific IPs in the same address family as
the local bind. Enclose IPv6 sender addresses in brackets and set
`SPLUNK_BINDIP` to a specific IPv6 address.

The receiver evaluates `acceptFrom` in order using the datagram's source
IP. It supports IP addresses, CIDR prefixes, and `*`, with `!` to deny
a matching rule. An explicit list denies senders that match no rule.
An empty list denies all senders. If a stanza specifies both a sender
and an access list, the sender must satisfy both. Unrecognized address
rules and hostname sender selectors cause a configuration error.

`connection_host = ip` uses the sender IP and is the default. With
`dns`, the receiver looks up each permitted sender using reverse DNS.
It limits each lookup to 500 milliseconds, falls back to the IP when
a name is unavailable, and caches results for up to five minutes.
With `none`, it keeps the configured host. Applicable `props.conf` and `transforms.conf`
operators still run after sender selection. The default source and
sourcetype are `udp:<port>`.

## Differences from the Universal Forwarder

- One stanza per port is supported. The UF runtime can select metadata
  from multiple sender-specific stanzas on the same port.
- The receiver supports explicit local IPs. A `listenOnIPv6` setting
  other than the IPv4 default requires an explicit bind IP. Wildcard socket
  behavior follows the host OS and the upstream UDP operator. The
  receiver drops IPv6 datagrams from an IPv4-only bind, including when
  the host opens a dual-stack wildcard socket.
- UF DNS names and patterns in `acceptFrom` and DNS stanza senders are
  outside the supported address filters.
- Record boundaries and whitespace trimming follow the upstream UDP
  operator. UF syslog priority stripping and timestamp appending, input
  queue sizing, persistent queues, and custom socket buffer sizing are
  outside this receiver's supported options. The receiver drops excluded
  records before applying props and transforms or exporting to HEC.

The [UDP sender case](../../../../tests/parity/tests/udp-sender-filter)
runs with a sender-qualified stanza and verifies that only the permitted
payload is indexed. The [UDP event](../../../../tests/parity/tests/udp-event)
and [UDP datagrams](../../../../tests/parity/tests/udp-datagrams) cases
cover port-only stanzas.
