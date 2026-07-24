#!/usr/bin/env bash
# Reproducible demo setup, sourced by demo/phantompkg.tape's hidden section.
# Must be SOURCED (not executed) so the exports and cd land in the demo shell.
#
# - existence/freshness-only config (skipPkgxray) so the demo needs no pkgxray
# - a scratch project whose package.json hides a hallucinated dependency
export PATH="$PWD:$PATH"

export PHANTOMPKG_CONFIG="$(mktemp)"
printf '{"skipPkgxray":true,"policy":"balanced"}' > "$PHANTOMPKG_CONFIG"

_demo_dir="$(mktemp -d)"
printf '{"dependencies":{"express":"^4"},"devDependencies":{"ai-code-reviewer-toolkit":"^1"}}' \
  > "$_demo_dir/package.json"
cd "$_demo_dir"
