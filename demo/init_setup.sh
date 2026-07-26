#!/usr/bin/env bash
# Reproducible setup for demo/init.tape's hidden section. Must be SOURCED so the
# exports and cd land in the demo shell.
#
# - a THROWAWAY $HOME so `slopgate init` writes to a scratch ~/.claude, never the
#   real one
# - existence/freshness-only config (skipPkgxray) so the demo needs no pkgxray
# - a scratch project whose package.json hides a hallucinated dependency
export PATH="$PWD:$PATH"

export HOME="$(mktemp -d)"                       # scratch home; real settings untouched
export SLOPGATE_CONFIG="$(mktemp)"
printf '{"skipPkgxray":true,"policy":"balanced"}' > "$SLOPGATE_CONFIG"

_demo_dir="$(mktemp -d)"
printf '{"dependencies":{"express":"^4"},"devDependencies":{"ai-code-reviewer-toolkit":"^1"}}' \
  > "$_demo_dir/package.json"
cd "$_demo_dir"
