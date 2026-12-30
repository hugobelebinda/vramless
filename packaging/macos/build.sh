#!/usr/bin/env bash
# build.sh: Vramless.app for Apple silicon and Intel, in a disk image. Runs on a Mac.
#
# Usage: packaging/macos/build.sh <version, as v0.6.0> <out dir>
#
# The bundle is whole: the window (Contents/MacOS/Vramless), the CLI
# (Contents/Resources/bin/vramless) and the agent beside it.
#
# Without a certificate it is signed ad hoc, and macOS asks the person to allow it
# in System Settings once (docs/install.md; Homebrew does that by itself). With
# these it is signed and notarized, and opens like any other app:
#   MACOS_SIGN_IDENTITY    a "Developer ID Application" certificate in the keychain
#   MACOS_NOTARY_PROFILE   a notarytool profile in the keychain
set -euo pipefail

version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
number=$(sed -E 's/^v?([0-9]+\.[0-9]+\.[0-9]+).*/\1/' <<<"$version")
[[ $number =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "build.sh: $version isn't a version" >&2; exit 1; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
for arch in arm64 amd64; do
  "$root/packaging/build.sh" darwin "$arch" "$version" "$work/$arch"
done

app="$work/image/Vramless.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/bin/linux-amd64"
lipo -create -output "$app/Contents/MacOS/Vramless" "$work/arm64/vramless-window" "$work/amd64/vramless-window"
lipo -create -output "$app/Contents/Resources/bin/vramless" "$work/arm64/vramless" "$work/amd64/vramless"
cp "$work/arm64/linux-amd64/vramless-agent" "$app/Contents/Resources/bin/linux-amd64/"
cp "$root/LICENSE" "$app/Contents/Resources/"
cp "$root/internal/notify/macos/Vramless.app/Contents/Resources/Vramless.icns" "$app/Contents/Resources/"
cp "$root/internal/app/window/Info.plist" "$app/Contents/"
plutil -replace CFBundleShortVersionString -string "$number" "$app/Contents/Info.plist"
plutil -replace CFBundleVersion -string "$number" "$app/Contents/Info.plist"

# The programs inside first, then the bundle that seals them.
sign() {
  if [[ -n ${MACOS_SIGN_IDENTITY:-} ]]; then
    codesign --force --timestamp --options runtime --sign "$MACOS_SIGN_IDENTITY" "$@"
  else
    codesign --force --sign - "$@"
  fi
}
sign --identifier com.vramless.cli "$app/Contents/Resources/bin/vramless"
sign --identifier com.vramless.app "$app"
codesign --verify --deep --strict "$app"

ln -s /Applications "$work/image/Applications" # drag one onto the other
dmg="$out/Vramless-macOS.dmg"
rm -f "$dmg"
# hdiutil sometimes finds the volume busy on a machine that was just started.
for try in 1 2 3; do
  hdiutil create -quiet -volname Vramless -srcfolder "$work/image" -fs HFS+ -format UDZO "$dmg" && break
  [[ $try == 3 ]] && { echo "build.sh: hdiutil didn't make the disk image" >&2; exit 1; }
  sleep 3
done
if [[ -n ${MACOS_SIGN_IDENTITY:-} ]]; then sign "$dmg"; fi
if [[ -n ${MACOS_NOTARY_PROFILE:-} ]]; then
  xcrun notarytool submit "$dmg" --keychain-profile "$MACOS_NOTARY_PROFILE" --wait
  xcrun stapler staple "$dmg"
fi
ls -l "$dmg"
