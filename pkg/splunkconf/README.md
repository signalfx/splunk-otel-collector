# splunkconf

`splunkconf` is an OpenTelemetry Collector [`confmap.Provider`](https://pkg.go.dev/go.opentelemetry.io/collector/confmap#Provider)
that reads the configuration files of a Splunk Universal Forwarder (UF) and
turns them into an in-memory Collector configuration: one `logs/<pipeline>`
pipeline made of receivers, processors and exporters.

```text
--config=splunkconf://<config-root>?pipeline=<name>
```

- `<config-root>` is the directory holding `system/` and `apps/*/`, for example
  `/opt/splunk/etc`. It is taken verbatim, so relative paths and Windows paths
  with drive letters work. The provider knows nothing about `$SPLUNK_HOME`;
  the caller resolves it.
- `pipeline` is optional (default `uf`) and names the emitted pipeline.
- Omitting the `--config` argument disables the whole pipeline.
- The provider is `Retrieve`-only and does not watch files. To reload, restart
  the Collector or use a supported configuration reload mechanism, such as SIGHUP
  or an OpAMP-pushed config.

## Build-time mapping

The provider does not know what any stanza means. The mapping from stanzas to
components is defined at build time by the Collector distribution, which passes
*mappers* to `NewFactory`. A mapper is the factory of a Collector component (a
receiver, exporter or processor) that additionally implements a mapping method,
such as `MapInputs`. That method receives the parsed `.conf` data and returns
the component's typed config. The component therefore decides how its own
stanzas translate into configuration, and `splunkconf` only reads the files and
assembles the results.

| Option | Mapper interface | Maps |
| --- | --- | --- |
| `WithInputMappers` | `InputMapper` / `InputMapperWithSettings` | `inputs.conf` stanzas to receivers |
| `WithOutputMappers` | `OutputMapper` | `outputs.conf` stanzas to exporters |
| `WithProcessorMappers` | `ProcessorMapper` | `props.conf`/`transforms.conf` to processors |

The distribution's list is in
[`internal/settings/settings.go`](../../internal/settings/settings.go)
(`splunkConfProviderFactory`), using the receivers and exporter from
[`pkg/splunkta`](../splunkta). Because registration goes through the same
interfaces, a component from another repository plugs in the same way.

## Package structure

```mermaid
flowchart LR
    subgraph pkg["pkg/splunkconf"]
        P["provider.go<br/>URI parsing, build, assembly"]
        R["read.go<br/>conf search path, app discovery"]
        M["mapper.go / mapping.go<br/>mapper interfaces, claiming, IDs"]
        S["input_settings.go<br/>shared settings for mappers"]
    end
    C["conf/<br/>parse and merge .conf files"]
    N["stanza/<br/>stanza name parsing"]
    X["Registered mappers<br/>(receivers, exporters, processors)"]

    P --> R --> C
    P --> M
    M --> N
    M --> C
    P --> S
    M -- "MapInputs / MapOutputs / MapProcessors" --> X
```

- **Provider** ([provider.go](provider.go)): parses the URI, orchestrates the
  steps below and returns a `confmap.Retrieved` containing the partial Collector
  configuration. It escapes `$` as `$$` in all
  emitted strings so the Collector's resolver does not read a literal `$` in a
  `.conf` value as a variable reference.
- **Reader** ([read.go](read.go)): builds the conf search path and loads files.
- **`conf`**: parses `inputs`, `outputs`, `props` and `transforms` `.conf` files,
  merges layers, and applies `[default]` / `[<scheme>]` globals to stanzas.
- **`stanza`**: splits names such as `monitor:///var/log` into kind and target
  and knows which kinds are built into splunkd.
- **Mapping layer** ([mapper.go](mapper.go), [mapping.go](mapping.go)): builds the
  tree the mappers see, calls them, and enforces the invariants described below.
- **Input settings** ([input_settings.go](input_settings.go)): for mappers that
  implement `InputMapperWithSettings`, supplies shared policy such as `[default]`
  stanzas, selected `server.conf` stanzas and `SPLUNK_BINDIP`.

## How a retrieve works

```mermaid
sequenceDiagram
    participant Core as Collector resolver
    participant P as provider
    participant FS as .conf files
    participant M as Mappers

    Core->>P: Retrieve(splunkconf://root?pipeline=uf)
    P->>FS: inputs.conf across the search path
    P->>P: merge layers, fold [default] globals
    P->>FS: props/transforms.conf per declaring app
    P->>M: MapInputs(Conf)
    M-->>P: typed receiver configs by stanza name
    P->>FS: outputs.conf
    P->>M: MapOutputs([]Output)
    M-->>P: typed exporter configs by stanza name
    P->>M: MapProcessors(Conf)
    M-->>P: typed processor configs
    P->>P: assign IDs, marshal, assemble configuration
    P-->>Core: receivers, processors, exporters, service.pipelines.logs/uf
```

1. **Search path.** Layers follow Splunk's precedence, lowest to highest:
   `system/default`, each enabled app's `default`, each app's `local`,
   `system/local`. An app is excluded when its `app.conf` says
   `[install] state` is anything but `enabled`.
2. **Inputs.** `inputs.conf` layers are merged first, then global stanzas are
   folded into the stanzas they configure, so a stanza's own value always wins.
   Disabled stanzas are dropped.
3. **Props and transforms.** They are resolved per declaring app (its own
   layers plus `system`, never a sibling app) and attached to each `Input`.
   A modular input also records the app whose `README/inputs.conf.spec`
   declares its scheme.
4. **Mapping.** Each mapper receives the whole tree and returns configs keyed by
   the raw stanza name it claims, ignoring the rest.
5. **Assembly.** Mapper configs are marshaled to generic maps. Receivers and
   exporters are sorted by ID; processors keep registration order because
   pipeline order is meaningful.

## Invariants kept by the provider

- **Stable IDs.** The provider, not the mapper, derives component IDs:
  `<type>/<slug>-<hash8>` from the stanza name. The same stanza gets the same
  ID across reloads, which partial reload depends on.
- **Single claim.** A stanza claimed by two mappers, or a duplicate ID, is an
  error. A stanza nobody claims is logged as skipped, not silently dropped.
- **Idle is valid.** With no supported input the pipeline reads from the `nop`
  receiver, so an idle forwarder still starts.
- **Outputs are required.** With no supported output stanza `Retrieve` fails.
- **Typed configs.** Mappers return a `component.Config`, which the provider
  marshals into the returned configuration map. The resolver later unmarshals it
  into the component factory's default config, so invalid or incompatible values fail
  during configuration loading. Each mapper should return the config type
  expected by its component factory. Stanza settings with no matching field are
  dropped unless the config has a `mapstructure:",remain"` map;
  `StanzaAttrs` collects them for that map.

## Example

Given `etc/system/local/inputs.conf` with `[monitor:///var/log/app.log]` and
`etc/system/local/outputs.conf` with a `[hecout]` stanza, the result is
equivalent to:

```yaml
receivers:
  splunk_ta_monitor/monitor-var-log-app-log-1a2b3c4d: {...}
exporters:
  splunk_ta_hec_out/hecout-5e6f7a8b: {...}
service:
  pipelines:
    logs/uf:
      receivers: [splunk_ta_monitor/monitor-var-log-app-log-1a2b3c4d]
      exporters: [splunk_ta_hec_out/hecout-5e6f7a8b]
```

## Development

Run `make` targets from this directory, which includes
[`../../Makefile.Common`](../../Makefile.Common). Layered configuration fixtures
are under [testdata](testdata).
