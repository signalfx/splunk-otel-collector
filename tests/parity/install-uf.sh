#!/bin/sh
#
# Copyright Splunk, Inc.
# SPDX-License-Identifier: Apache-2.0

set -eu

uf_version=$1
uf_build_hash=$2
uf_root=$3
uf_dir=$4
uf_password=$6

if [ -x "$uf_dir/bin/splunk" ]; then
    exit 0
fi

case "$(uname -s)/$(uname -m)" in
    Linux/x86_64) dir=linux; file=linux-amd64.tgz ;;
    Linux/aarch64) dir=linux; file=linux-arm64.tgz ;;
    Darwin/*) dir=osx; file=darwin-universal2.tgz ;;
    *)
        echo "no pinned UF tarball for $(uname -s)/$(uname -m); set PARITY_UF_DIR to an existing install" >&2
        exit 1
        ;;
esac

# Pinned digests come from Splunk's matching .tgz.sha512 files.
case "$uf_version-$uf_build_hash-$file" in
    9.4.0-6b4ebe426ca6-linux-amd64.tgz)
        sha512=843b32a06acee972287026f0d02e58f620ba2661657f691698abb157e7f5c2abfabf59ff2197a247d7dff53761c805818f516a67abe8173bc41aefc3bcc61686
        ;;
    9.4.0-6b4ebe426ca6-linux-arm64.tgz)
        sha512=a8e2418fddc076f0781572f1984c69812cfe5c1f03c1e423b08a0c201e30ea3ec6c6b6978a4294d866dee02e0dfb7af346440b44ad524b7df32f3440ee62de01
        ;;
    9.4.0-6b4ebe426ca6-darwin-universal2.tgz)
        sha512=4c5d29b5123331d3da16ee8d5a535ae52463d76f382110c352d5c8e16fbd72fa7e8327bd8b09df8eaac397e930d9655dfda89a2e962ed9197dc96eaf62a90d24
        ;;
    *) sha512=$5 ;;
esac
if [ -z "$sha512" ]; then
    echo "Set SPLUNK_UF_SHA512 to the published digest for this UF archive" >&2
    exit 1
fi

mkdir -p "$uf_root"
lock="$uf_dir.lock"
if ! mkdir "$lock"; then
    echo "Cannot acquire UF install lock: $lock" >&2
    echo "If no other install-uf is running, remove the stale lock directory and retry." >&2
    exit 1
fi

stage=
trap 'if [ -n "$stage" ]; then rm -rf "$stage"; fi; rmdir "$lock"' EXIT
trap 'exit 1' HUP INT TERM
if [ -x "$uf_dir/bin/splunk" ]; then
    exit 0
fi
if [ -e "$uf_dir" ]; then
    echo "Incomplete UF installation at $uf_dir" >&2
    exit 1
fi

stage=$(mktemp -d "$uf_root/install-uf.XXXXXX")
url="https://download.splunk.com/products/universalforwarder/releases/$uf_version/$dir/splunkforwarder-$uf_version-$uf_build_hash-$file"
echo "Downloading $url"
curl -fsSL -o "$stage/uf.tgz" "$url"
if command -v sha512sum >/dev/null 2>&1; then
    (cd "$stage" && printf '%s  uf.tgz\n' "$sha512" | sha512sum -c -)
else
    (cd "$stage" && printf '%s  uf.tgz\n' "$sha512" | shasum -a 512 -c -)
fi

tar -xzf "$stage/uf.tgz" -C "$stage"
test -x "$stage/splunkforwarder/bin/splunk"
mkdir -p "$stage/splunkforwarder/etc/system/local"
(umask 077; printf '[user_info]\nUSERNAME = admin\nPASSWORD = %s\n' "$uf_password" \
    > "$stage/splunkforwarder/etc/system/local/user-seed.conf")
mv "$stage/splunkforwarder" "$uf_dir"
