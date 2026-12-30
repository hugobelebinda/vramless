#!/usr/bin/env bash
# check-mac-app: install Vramless.app from its disk image as Homebrew does, open it
# as the person does, and remove it. For CI: it changes this Mac's Applications.
#
# Usage: scripts/check-mac-app.sh <Vramless-macOS.dmg> <picture.png>
set -euo pipefail

# VERSION is the version in the disk image.
dmg=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
picture=$2
cd "$(dirname "$0")/.."
fail() { echo "check-mac-app: $*" >&2; cat "$HOME/.vramless/app.log" >&2 || true; exit 1; }
[[ -e /Applications/Vramless.app ]] && fail "Vramless is installed on this Mac already"

work=$(mktemp -d)
{
  echo "$(shasum -a 256 "$dmg" | cut -d' ' -f1)  Vramless-macOS.dmg"
  zero=$(printf '%064d' 0)
  echo "$zero  vramless_0.0.1_linux_arm64.tar.gz"
  echo "$zero  vramless_0.0.1_linux_amd64.tar.gz"
} >"$work/checksums.txt"
export HOMEBREW_NO_AUTO_UPDATE=1
brew tap-new --no-git vramless/check >/dev/null
tap=$(brew --repository vramless/check)
mkdir -p "$tap/Casks"
packaging/macos/cask.sh v0.0.1 "$work/checksums.txt" "file://$(dirname "$dmg")" >"$tap/Casks/vramless.rb"
brew style "$tap/Casks/vramless.rb" || fail "Homebrew doesn't like the cask"
brew install --cask vramless/check/vramless

app=/Applications/Vramless.app
codesign --verify --deep --strict "$app" || fail "the signature is not valid"
xattr -r "$app" | grep -q com.apple.quarantine && fail "the app is still in quarantine"
for program in "$app/Contents/MacOS/Vramless" "$app/Contents/Resources/bin/vramless"; do
  [[ $(lipo -archs "$program") == "x86_64 arm64" || $(lipo -archs "$program") == "arm64 x86_64" ]] || fail "$program isn't for both kinds of Mac"
done
file "$app/Contents/Resources/bin/linux-amd64/vramless-agent" | grep -q "ELF 64-bit.*x86-64" || fail "the agent isn't there"
vramless version || fail "vramless isn't on the PATH"

open "$app"
sleep 12
cli=$(pgrep -f "Resources/bin/vramless app --background --window-pipe") || fail "the app didn't start"
[[ -e "$HOME/Applications/Vramless.app" ]] && fail "it made a second Vramless.app"
screencapture -x "$picture"
# The app updates itself while it is open, and opens again once it is closed.
window=$(pgrep -f "$app/Contents/MacOS/Vramless") || fail "the window isn't there"
go test ./internal/upgrade -run 'TestRealInstaller$' -count=1 -v -args -installer="$dmg" \
  -cli="$app/Contents/Resources/bin/vramless" -tag="$VERSION" -pids="$window $cli" || fail "the app didn't update itself"
codesign --verify --deep --strict "$app" || fail "the signature is not valid after an update"
kill "$window" "$cli" 2>/dev/null || true
sleep 12
again=$(pgrep -f "Resources/bin/vramless app --background --window-pipe") || fail "the new version didn't open"
[[ $again != "$cli" ]] || fail "the old version is still there"
cli=$again
pkill -f "$app/Contents/MacOS/Vramless" # as the person closes it
for _ in $(seq 20); do kill -0 "$cli" 2>/dev/null || break; sleep 0.5; done
kill -0 "$cli" 2>/dev/null && fail "the app didn't end with its window"

brew uninstall --cask vramless/check/vramless
[[ -e $app ]] && fail "the app is still there"
brew untap vramless/check >/dev/null
echo "check-mac-app: OK"
