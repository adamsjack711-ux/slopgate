#!/usr/bin/env bash
# Stage the npm package: cross-compile the phantompkg binary into
# dist/<node-platform>-<node-arch>/ for every supported target, then pull in the
# README (with an absolute GIF URL so it renders on npmjs.com) and the LICENSE.
#
# phantompkg is pure Go (CGO disabled), so all targets cross-compile cleanly
# from any host. Dist directories are named by NODE's platform/arch strings
# (amd64 -> x64) so lib/launch.js can resolve `${process.platform}-${process.arch}`.
set -euo pipefail
cd "$(dirname "$0")"

VERSION=$(node -p "require('./package.json').version")

# go/goarch : node-arch  (Go amd64 is Node "x64")
targets=(
  "darwin arm64 arm64"
  "darwin amd64 x64"
  "linux  amd64 x64"
  "linux  arm64 arm64"
)

rm -rf dist
for t in "${targets[@]}"; do
  read -r goos goarch nodearch <<<"$t"
  out="dist/${goos}-${nodearch}"
  echo "building phantompkg $VERSION for ${goos}/${goarch} -> ${out}"
  mkdir -p "$out"
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" \
    -o "$out/phantompkg" ../cmd/phantompkg
done

cp ../LICENSE .

# npm renders README.md from a flat package, so rewrite the relative GIF path to
# an absolute raw.githubusercontent URL.
sed 's#demo/phantompkg.gif#https://raw.githubusercontent.com/adamsjack711-ux/phantompkg/main/demo/phantompkg.gif#g' \
  ../README.md > README.md

echo "staged npm/ (dist/{darwin,linux}-{arm64,x64}/phantompkg, README.md, LICENSE)"
