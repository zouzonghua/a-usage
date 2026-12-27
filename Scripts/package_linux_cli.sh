#!/usr/bin/env bash
set -euo pipefail

asset="a-usage-linux"
legacy_asset="codex-usage-linux"
version="${RELEASE_TAG:-dev}"
if [[ "$version" != dev && ! "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-beta\.[0-9]+)?$ ]]; then
    echo "Invalid release tag: $version" >&2
    exit 1
fi
mkdir -p dist
staging="$(mktemp -d "$PWD/dist/.linux-cli.XXXXXXXX")"
trap 'rm -rf "$staging"' EXIT
(
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w -X github.com/zouzonghua/a-usage/internal/core.version=$version" -o "$staging/$asset" ./cmd/au
)
format="$(file -b "$staging/$asset")"
printf '%s\n' "$format"
[[ "$format" == ELF\ 64-bit* && "$format" == *x86-64* && "$format" == *statically\ linked* ]]
printf 'Linux CLI size: %d bytes\n' "$(wc -c < "$staging/$asset")"
(
    cd "$staging"
    sha256sum "$asset" > "$asset.sha256"
    sha256sum -c "$asset.sha256"
    # Old installed cu versions require the historical download name.
    cp "$asset" "$legacy_asset"
    sha256sum "$legacy_asset" > "$legacy_asset.sha256"
    sha256sum -c "$legacy_asset.sha256"
)
mv "$staging/$asset" "$staging/$asset.sha256" "$staging/$legacy_asset" "$staging/$legacy_asset.sha256" dist/
