#!/usr/bin/env bash
# Copyright Splunk, Inc.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
shopt -s nullglob

original=$1
packed=$2
layout=${3:-}
system=$(uname -s)
scratch=$(mktemp -d)
loader_pid=""
cleanup() {
    if [[ -n "$loader_pid" ]]; then
        kill -TERM "$loader_pid" 2>/dev/null || true
        wait "$loader_pid" 2>/dev/null || true
    fi
    rm -r "$scratch"
}
trap cleanup EXIT
export TMPDIR="$scratch"
if [[ -n "$layout" ]]; then
    # A file-extracting loader cannot start with this TMPDIR.
    export TMPDIR="$scratch/missing"
fi
ulimit -c 0

if [[ "$layout" == --single-file ]]; then
    mkdir "$scratch/standalone"
    cp "$packed" "$scratch/standalone/otelcol"
    packed="$scratch/standalone/otelcol"
    if [[ "$system" == Linux ]]; then
        readelf -lW "$packed" | awk '$1 == "INTERP" { print; bad = 1 } END { exit bad }'
        readelf -dW "$packed" | awk '/\(NEEDED\)/ { print; bad = 1 } END { exit bad }'
        echo "Standalone Linux executable has no ELF interpreter or shared-library dependency."
    else
        otool -L "$packed" | awk '
            NR > 1 && $1 !~ /^\/(usr\/lib\/|System\/Library\/)/ { print; bad = 1 }
            END { exit bad }
        '
        echo "Standalone executable uses only macOS system libraries."
    fi
fi
size=$(wc -c < "$packed")
if [[ -n "$layout" && "$layout" != --single-file ]]; then
    size=$((size + $(wc -c < "$layout")))
    codesign --verify --strict "$layout"
fi
if (( size >= 200 * 1024 * 1024 )); then
    echo "Packed baseline exceeds the 200 MiB limit" >&2
    exit 1
fi
if [[ "$system" == Darwin ]]; then
    codesign --verify --strict "$packed"
fi

"$original" components > "$scratch/original-components.yaml"
"$packed" components > "$scratch/packed-components.yaml"
cmp "$scratch/original-components.yaml" "$scratch/packed-components.yaml"
echo "Component inventories match."

cat > "$scratch/config.yaml" <<'YAML'
receivers:
  otlp:
    protocols:
      http:
        endpoint: 127.0.0.1:0
exporters:
  debug:
service:
  telemetry:
    metrics:
      level: none
  pipelines:
    traces:
      receivers: [otlp]
      exporters: [debug]
YAML

GOTRACEBACK=all "$packed" --config="$scratch/config.yaml" > "$scratch/collector.log" 2>&1 &
loader_pid=$!
for ((attempt=0; attempt<120; attempt++)); do
    if grep -q 'Everything is ready' "$scratch/collector.log" || ! kill -0 "$loader_pid"; then
        break
    fi
    sleep 0.25
done
if ! grep -q 'Everything is ready' "$scratch/collector.log"; then
    cat "$scratch/collector.log" >&2
    exit 1
fi

if [[ -n "$layout" ]]; then
    if pgrep -P "$loader_pid"; then
        echo "In-memory baseline unexpectedly created a child process" >&2
        exit 1
    fi
    if [[ "$system" == Linux ]] && ! grep -Fq -- " $packed" "/proc/$loader_pid/maps"; then
        echo "Linux baseline is missing the standalone executable mapping" >&2
        exit 1
    fi
else
    restored=( "$scratch"/otelcol-packed.*/otelcol )
    if [[ ${#restored[@]} -ne 1 ]]; then
        echo "Expected one restored executable" >&2
        exit 1
    fi
    cmp "$original" "${restored[0]}"
    codesign --verify --strict "${restored[0]}"
    echo "Restored Mach-O is byte-for-byte identical."
fi

kill -QUIT "$loader_pid"
status=0
wait "$loader_pid" || status=$?
loader_pid=""
if [[ $status -ne 2 ]]; then
    echo "Expected the Go trace exit status (2), got $status" >&2
    cat "$scratch/collector.log" >&2
    exit 1
fi
grep -m1 '^SIGQUIT:' "$scratch/collector.log"
grep -A1 -m1 '^main\.main()' "$scratch/collector.log"
grep -Eq 'cmd/otelcol-baseline/main\.go:[0-9]+' "$scratch/collector.log"
directories=( "$scratch"/otelcol-packed.* )
if [[ ${#directories[@]} -ne 0 ]]; then
    echo "Loader did not clean up its temporary directory" >&2
    exit 1
fi
if [[ -n "$layout" && -e "$TMPDIR" ]]; then
    echo "In-memory baseline unexpectedly used TMPDIR" >&2
    exit 1
fi
echo "Collector starts and preserves named Go frames and source lines."
