#!/usr/bin/env bash
# Build phantompkg and record the README demo GIF with vhs. Self-contained:
# uses an existence/freshness-only config (no pkgxray) and a scratch project, so
# it needs only network access to the public npm registry.
set -euo pipefail
cd "$(dirname "$0")/.."

command -v vhs >/dev/null || { echo "vhs not found — install with: brew install vhs"; exit 1; }

echo "building phantompkg…"
go build -trimpath -o phantompkg ./cmd/phantompkg

echo "recording demo/phantompkg.gif…"
vhs demo/phantompkg.tape

echo "done → demo/phantompkg.gif"
