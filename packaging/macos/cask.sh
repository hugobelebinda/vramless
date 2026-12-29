#!/usr/bin/env bash
# cask.sh: the Homebrew cask of a release, on standard output.
#
# Usage: packaging/macos/cask.sh <version, as v0.6.0> <checksums.txt> [<url of the release's files>]
#
# On a Mac it puts Vramless.app in Applications and `vramless` on the PATH. On
# Linux it takes the archive, as before.
set -euo pipefail

version=${1#v}
sums=$2
files=${3:-https://github.com/momoElbn/vramless/releases/download/v$version}
sum() {
  local s
  s=$(awk -v f="$1" '$2 == f { print $1 }' "$sums")
  [[ $s =~ ^[0-9a-f]{64}$ ]] || { echo "cask.sh: $sums has no checksum for $1" >&2; exit 1; }
  echo "$s"
}
dmg=$(sum Vramless-macOS.dmg)
arm=$(sum "vramless_${version}_linux_arm64.tar.gz")
intel=$(sum "vramless_${version}_linux_amd64.tar.gz")

cat <<CASK
# Written by packaging/macos/cask.sh in momoElbn/vramless. Don't edit it here.
cask "vramless" do
  version "$version"

  on_macos do
    sha256 "$dmg"

    url "$files/Vramless-macOS.dmg"

    app "Vramless.app"
    binary "#{appdir}/Vramless.app/Contents/Resources/bin/vramless"

    # The app may not be notarized: without this macOS then refuses to open it.
    postflight_steps do
      run "/usr/bin/xattr", args: ["-dr", "com.apple.quarantine", "{{appdir}}/Vramless.app"]
    end
  end
  on_linux do
    on_arm do
      sha256 "$arm"
      url "$files/vramless_#{version}_linux_arm64.tar.gz"
    end
    on_intel do
      sha256 "$intel"
      url "$files/vramless_#{version}_linux_amd64.tar.gz"
    end

    binary "vramless"
  end

  name "Vramless"
  desc "Coding agents on a scale-to-zero GPU in your own AWS account"
  homepage "https://vramless.com/"

  livecheck do
    skip "Written on release."
  end

  zap :not_required
end
CASK
