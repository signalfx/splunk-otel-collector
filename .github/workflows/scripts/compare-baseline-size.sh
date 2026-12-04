#!/usr/bin/env bash

set -euo pipefail

if [[ $# -ne 3 ]]; then
  echo "Usage: $0 MAIN_BYTES CURRENT_BYTES MAX_DELTA_BYTES" >&2
  exit 2
fi

for bytes in "$@"; do
  # Require decimal values that fit safely in Bash's signed arithmetic.
  if [[ ! "$bytes" =~ ^(0|[1-9][0-9]{0,11})$ ]]; then
    echo "Invalid byte count: $bytes" >&2
    exit 2
  fi
done

main_bytes=$1
current_bytes=$2
max_delta_bytes=$3
delta=$((current_bytes - main_bytes))
echo "Main: $main_bytes bytes, current: $current_bytes bytes, delta: $delta bytes."
if (( delta > max_delta_bytes || delta < -max_delta_bytes )); then
  echo "Absolute size change exceeds $max_delta_bytes bytes." >&2
  exit 1
fi
