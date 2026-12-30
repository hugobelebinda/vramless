#!/usr/bin/env bash
# host-smoke: `vramless host --install` and `--uninstall` with the system's own
# launchd, systemd or Task Scheduler. For CI: it uses this account's home.
#
# Usage: scripts/host-smoke.sh <vramless>
set -euo pipefail

vramless="$(cd "$(dirname "${1:?usage: scripts/host-smoke.sh <vramless>}")" && pwd)/$(basename "$1")"
dir="$HOME/.vramless"
[[ -n "${CI:-}" ]] || { echo "host-smoke: only for CI: it changes this account's sign-in" >&2; exit 1; }
[[ ! -e "$dir/host.json" ]] || { echo "host-smoke: this computer has paired computers" >&2; exit 1; }
fail() { echo "host-smoke: $*" >&2; cat "$dir/host.log" >&2 || true; exit 1; }
# server: the process id of the server that runs.
server() { grep -o '"pid":[0-9]*' "$dir/running.json" 2>/dev/null | cut -d: -f2; }
# until <seconds> <command>...
until_() { local n=$1; shift; for _ in $(seq "$((n * 2))"); do "$@" && return 0; sleep 0.5; done; return 1; }

case "$(uname -s)" in
  Darwin)
    file="$HOME/Library/LaunchAgents/com.vramless.host.plist"
    alive() { kill -0 "$1" 2>/dev/null; }
    end() { kill -9 "$1"; }
    sign_in() { launchctl kickstart "gui/$(id -u)/com.vramless.host"; }
    listed() { launchctl print "gui/$(id -u)/com.vramless.host" >/dev/null 2>&1; }
    ;;
  Linux)
    file="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user/vramless-host.service"
    alive() { kill -0 "$1" 2>/dev/null; }
    end() { kill -9 "$1"; }
    sign_in() { systemctl --user start vramless-host.service; }
    listed() { systemctl --user is-enabled vramless-host.service >/dev/null 2>&1; }
    ;;
  *)
    file="$dir/host-task.xml"
    alive() { tasklist //FI "PID eq $1" //NH | grep -q vramless; }
    end() { taskkill //F //PID "$1"; }
    sign_in() { schtasks //Run //TN 'Vramless\host'; }
    listed() { schtasks //Query //TN 'Vramless\host' >/dev/null 2>&1; }
    ;;
esac

"$vramless" host --install | tee host.out || fail "--install failed"
grep -Eq 'Address +[0-9]' host.out || fail "it says no address"
grep -Eq 'Code +[0-9A-Z]{4}(-[0-9A-Z]{4}){3}$' host.out || fail "it says no code"
[[ -f "$file" ]] || fail "$file isn't there"
listed || fail "the system doesn't know the service"
first="$(server)" || fail "no server says where it is"
alive "$first" || fail "the server $first doesn't run"
"$vramless" host --code | grep -q Code || fail "--code"

# The next sign-in: nothing runs, and the system starts it.
end "$first"
sleep 2 # a moment for the system to notice
sign_in || true # systemd and launchd may have started it again already
again() { local now; now="$(server)"; [[ -n "$now" && "$now" != "$first" ]] && alive "$now"; }
until_ 40 again || fail "it didn't start again"
second="$(server)"

"$vramless" host --uninstall || fail "--uninstall failed"
gone() { ! alive "$second"; }
until_ 20 gone || fail "the server still runs"
[[ ! -f "$file" ]] || fail "$file is still there"
! listed || fail "the system still knows the service"
! "$vramless" host --code 2>/dev/null || fail "it still gives codes"
rm -f host.out
echo "host-smoke: installed, started again, and removed"
