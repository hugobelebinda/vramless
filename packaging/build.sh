#!/usr/bin/env bash
# build.sh: the programs an installer holds, built as GoReleaser builds them.
#
# Usage: packaging/build.sh <goos> <goarch> <version> <dir>
#
# It leaves in <dir>: vramless, its window (vramless-window) or, on Windows, its
# launcher (vramless-app.exe), linux-amd64/vramless-agent and LICENSE.
set -euo pipefail

goos=$1 goarch=$2 version=$3
mkdir -p "$4"
dir=$(cd "$4" && pwd)
cd "$(dirname "$0")/.."

flags="-s -w -X github.com/momoElbn/vramless/internal/version.Version=$version"
build() { # <goos> <goarch> <command> <file> [more linker flags]
  CGO_ENABLED=0 GOOS=$1 GOARCH=$2 go build -trimpath -ldflags "$flags ${5:-}" -o "$dir/$4" "./cmd/$3"
}
if [[ $goos == windows ]]; then
  build windows "$goarch" vramless vramless.exe
  build windows "$goarch" vramless-app vramless-app.exe -H=windowsgui
else
  build "$goos" "$goarch" vramless vramless
  build "$goos" "$goarch" vramless-window vramless-window
fi
build linux amd64 vramless-agent linux-amd64/vramless-agent
cp LICENSE "$dir/"
