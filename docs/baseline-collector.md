# Baseline collector size checks

The baseline collector links the shared [upstream component set](../baseline/components.go)
and a small command with file, environment and inline YAML config providers.
It is a diagnostic build for tracking executable size.

## Build and test locally

From the repository root in Bash, build the full and baseline collectors:

```bash
export GOTOOLCHAIN=go$(awk '$1 == "go" { print $2; exit }' go.mod)
make install-tools
make otelcol

os=$(go env GOOS)
arch=$(go env GOARCH)
ext=
if [[ "$os" == windows ]]; then ext=.exe; fi
full="./bin/otelcol_${os}_${arch}${ext}"
baseline="./bin/otelcol_baseline_${os}_${arch}${ext}"
full_checksum=$(cksum < "$full")
make otelcol BASELINE=true
test "$full_checksum" = "$(cksum < "$full")"

"$full" --version
"$baseline" --version
"$baseline" components
wc -c "$full" "$baseline"
```

The full build also creates the usual `bin/otelcol` link. The checksum check
confirms the baseline build preserved the full binary. The baseline build
writes only the platform-specific `bin/otelcol_baseline_*` executable. For a
cross-build, set `GOOS` and `GOARCH`, for example
`GOOS=windows GOARCH=amd64 make otelcol BASELINE=true`.

Validate both binaries with a local OTLP pipeline:

```bash
config=$(mktemp)
cat > "$config" <<'YAML'
receivers:
  otlp:
    protocols:
      http:
        endpoint: 127.0.0.1:4318
exporters:
  debug:
service:
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [debug]
YAML

"$baseline" validate --config="$config"
"$full" validate --config="$config"
```

Both commands should exit successfully. Check that the baseline collector
rejects a Splunk-specific exporter as an unknown type:

```bash
sed 's/debug/splunk_modinput/g' "$config" > "$config.splunk"
"$baseline" validate --config="$config.splunk"
rm "$config" "$config.splunk"
```

## Packed baseline prototype on macOS arm64

Build and verify the startup loader with the macOS Command Line Tools, Python 3,
`pkg-config`, and XZ's static `liblzma.a` available:

```bash
make test-otelcol-packed-baseline
./bin/otelcol_baseline_packed_darwin_arm64 --version
```

`make otelcol-packed-baseline` produces the packed executable and its reference,
`bin/otelcol_baseline_stripped_darwin_arm64`. The packer enforces a strict
200 MiB limit on the signed loader. It compresses only the stripped Mach-O's
`__gopclntab` section and embeds the other bytes as-is.

The loader restores the original signed Mach-O in a private directory under
`TMPDIR` (or `/tmp`). It starts the collector as a child, forwards
`SIGHUP`, `SIGINT`, `SIGQUIT`, and `SIGTERM` sent to the loader, and
removes the restored file after the child exits. Running the prototype
requires temporary disk space for the full stripped collector.

The smoke test checks the packed size and signature, compares the component
inventories and restored executable bytes, and checks that signaling the
loader produces named Go stack frames with source lines. The prototype is
local to macOS arm64.

## In-memory baseline prototype on macOS arm64

With the same build tools, run:

```bash
make test-otelcol-memory-baseline
./bin/otelcol_baseline_memory_darwin_arm64/otelcol --version
```

Keep `otelcol` and `libotelcol_metadata.dylib` together in the output
directory. The size limit applies to the two signed files combined.
macOS loads the companion library before the Go entry point. Its initializer
restores the compressed, page-aligned tail of the Go metadata into anonymous
memory at its original addresses, then makes those pages read-only.
Starting the collector requires no unpacked executable on temporary disk.
The restored metadata takes about 104 MiB of runtime memory.

The smoke test compares the component inventories and checks named stack
frames and source lines on `SIGQUIT`. It runs the collector with a nonexistent
`TMPDIR` and checks that the collector runs directly, without a child process.

## Single-file in-memory baseline

Build and verify on macOS arm64 or Linux amd64:

```bash
make test-otelcol-singlefile-baseline
```

On macOS arm64, use the same macOS build tools as above. The signed
`bin/otelcol_baseline_singlefile_darwin_arm64` depends only on macOS system
libraries.

On Linux amd64, install Python 3 with XZ support, GNU GCC and binutils, and
`pkg-config` and the static liblzma development library. On Debian, the
packages are `python3 build-essential binutils pkg-config liblzma-dev`.
The target builds the statically linked `bin/otelcol_baseline_singlefile_linux_amd64`.
The Snowflake receiver uses its Go driver with the optional shared-library
MiniCore disabled, consistent with the static build.

Both targets link the XZ decoder into the collector. At startup, an
initializer restores the compressed Go metadata to its original virtual
addresses in zero-filled memory and protects those pages as read-only.
The Linux build also compresses Go's read-only data to meet the size limit.
The initializer populates all of those pages at launch.

The smoke test runs a copy of the executable from an empty directory with a
nonexistent `TMPDIR`, checks the 200 MiB cap and component inventory, and
verifies named Go stack frames with source lines after `SIGQUIT`. Linux also
checks that the executable has no ELF interpreter or shared-library
dependencies and that the running collector maps the standalone executable.

## Reproduce the CI comparison

The `otelcol-baseline` workflow uploads a baseline executable and its byte
count for each collector cross-compile target. Executables are retained
for seven days. The workflow logs the byte count, Go build and module
information, and section sizes where supported. PR checks compare sizes
with the latest successful push run on `main`. When no size artifact is
available for a platform, the workflow records the PR size and logs that
the comparison was skipped.

Download the matching `otelcol_baseline_<os>_<arch>-size` artifact from
the workflow on `main` and extract its `baseline-size.txt`. Run the same
comparison with your newly built baseline binary:

```bash
bash .github/workflows/scripts/compare-baseline-size.sh \
  "$(cat baseline-size.txt)" "$(wc -c < "$baseline" | tr -d '[:space:]')" 1048576
```

The check allows changes up to 1 MiB in either direction. To exercise the
pass and fail paths without downloading an artifact, run the script with
`100 110 10` (exit 0), `100 111 10` (exit 1), and `100 89 10` (exit 1).
