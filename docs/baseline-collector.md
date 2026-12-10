# Baseline collector size checks

The baseline collector links the shared [upstream component set](../baseline/components.go)
and a build-tagged entry point in the existing `cmd/otelcol` package with file, environment and inline YAML config providers.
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
