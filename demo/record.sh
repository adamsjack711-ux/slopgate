#!/usr/bin/env bash
# Build slopgate and record a README demo GIF with vhs. Self-contained:
# uses an existence/freshness-only config (no pkgxray) and a scratch project, so
# it needs only network access to the public npm registry.
#
# Usage:  bash demo/record.sh [tape]   # tape defaults to "slopgate"
#   bash demo/record.sh        → demo/slopgate.tape → demo/slopgate.gif
#   bash demo/record.sh init   → demo/init.tape     → demo/init.gif
set -euo pipefail
cd "$(dirname "$0")/.."

tape="${1:-slopgate}"
[ -f "demo/${tape}.tape" ] || { echo "no such tape: demo/${tape}.tape"; exit 1; }

command -v vhs >/dev/null || { echo "vhs not found — install with: brew install vhs"; exit 1; }

echo "building slopgate…"
go build -trimpath -o slopgate ./cmd/slopgate

echo "recording demo/${tape}.gif…"
vhs "demo/${tape}.tape"

echo "done → demo/${tape}.gif"
