#!/usr/bin/env bash
# Builds the static site into web/out (or $1): the page, the validator's
# code compiled to WebAssembly, and Go's loader for it. Serve the folder from
# any static host; nothing else is needed.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
out="${1:-$root/web/out}"
rm -rf "$out" && mkdir -p "$out"
cp -r "$root/web/site/." "$out/"
(cd "$root" && GOOS=js GOARCH=wasm go build -trimpath -ldflags="-s -w" -o "$out/qualm.wasm" ./web/wasm)
cp "$(go env GOROOT)/lib/wasm/wasm_exec.js" "$out/"
echo "Built $out"
