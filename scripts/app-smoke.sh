#!/usr/bin/env bash
# app-smoke: open the desktop app for a moment on macOS or Linux.
#
# Usage: scripts/app-smoke.sh <picture.png>
#
# Needs bin/ from `make build`, opencode 2.x on PATH and a screen (on Linux with
# a virtual one: xvfb-run, and ImageMagick's import). The app runs in a home
# folder of its own, without AWS. The script fails when the app doesn't stay
# open, when its window isn't there, or when something is left after it ends.
set -euo pipefail

picture="${1:?usage: scripts/app-smoke.sh <picture.png>}"
bin="$(cd "$(dirname "$0")/.." && pwd)/bin"
home=$(mktemp -d)
fail() { echo "app-smoke: $*" >&2; cat "$home/out" >&2 || true; exit 1; }

export HOME="$home" AWS_EC2_METADATA_DISABLED=true AWS_CONFIG_FILE="$home/none" AWS_SHARED_CREDENTIALS_FILE="$home/none"
unset XDG_DATA_HOME XDG_CONFIG_HOME XDG_STATE_HOME AWS_PROFILE

"$bin/vramless" app >"$home/out" 2>&1 &
app=$!
trap 'kill "$app" 2>/dev/null || true' EXIT
sleep 15
kill -0 "$app" 2>/dev/null || fail "the app ended by itself"

case "$(uname -s)" in
  Darwin)
    window="$home/Applications/Vramless.app/Contents/MacOS/Vramless"
    codesign --verify --strict "$home/Applications/Vramless.app" || fail "the bundle's signature is not valid"
    screencapture -x "$picture"
    ;;
  *)
    window="$bin/vramless-window"
    [[ -f "$home/.local/share/applications/vramless.desktop" ]] || fail "Vramless is not in the applications menu"
    import -window root "$picture"
    ;;
esac
pgrep -f "$window" >/dev/null || fail "the window's program is not running"

# ended <process>: wait until it and all that belongs to the app are gone.
ended() {
  for _ in $(seq 20); do kill -0 "$1" 2>/dev/null || break; sleep 0.5; done
  if kill -0 "$1" 2>/dev/null; then fail "the app didn't end"; fi
  sleep 1
  if pgrep -f "$window" >/dev/null; then fail "the window stayed open after the app"; fi
  if pgrep -f "opencode serve --stdio" >/dev/null; then fail "opencode is still running after the app"; fi
}
kill -INT "$app"
ended "$app"

# On a Mac, once more as the Dock opens it: the window starts the app.
if [[ $(uname -s) == Darwin ]]; then
  open --env HOME="$home" "$home/Applications/Vramless.app"
  sleep 15
  app=$(pgrep -f "vramless app --background --window-pipe") || fail "Vramless.app didn't start the app: $(cat "$home/.vramless/app.log")"
  pgrep -f "opencode serve --stdio" >/dev/null || fail "Vramless.app didn't start opencode: $(cat "$home/.vramless/app.log")"
  screencapture -x "${picture%.png}-dock.png"
  pkill -f "$window" # as the person closes it
  ended "$app"
fi
echo "app-smoke: OK"
