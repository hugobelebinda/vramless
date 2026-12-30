#!/usr/bin/env bash
# publish.sh: point a package manager at a release that is out.
#
# Usage: GH_TOKEN=... packaging/publish.sh homebrew|winget <version, as v0.6.0> <checksums.txt>
#
#   homebrew   writes Casks/vramless.rb in momoElbn/homebrew-tap
#   winget     opens a pull request in microsoft/winget-pkgs from the person's fork;
#              Microsoft's checks and a moderator decide when it merges
set -euo pipefail

where=$1 version=$2 sums=$3
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

put() { # <repo> <branch> <path> <file> <message>
  local sha
  sha=$(gh api "repos/$1/contents/$3?ref=$2" --jq .sha 2>/dev/null) || sha=""
  gh api -X PUT "repos/$1/contents/$3" -f branch="$2" -f message="$5" -f content="$(base64 <"$4" | tr -d '\n')" ${sha:+-f sha="$sha"} --silent
}

case $where in
  homebrew)
    "$here/macos/cask.sh" "$version" "$sums" >"$work/vramless.rb"
    put momoElbn/homebrew-tap main Casks/vramless.rb "$work/vramless.rb" "vramless $version"
    ;;
  winget)
    "$here/windows/winget.sh" "$version" "$sums" "$work"
    v=${version#v} fork=momoElbn/winget-pkgs
    # From wherever the fork's master is. The pull request holds only the new files
    # below, and bringing the fork up to date needs a token that may change
    # workflows, whenever Microsoft changed one of theirs (v0.6.0's release).
    base=$(gh api "repos/$fork/git/ref/heads/master" --jq .object.sha)
    gh api "repos/$fork/git/refs" -f ref="refs/heads/vramless-$v" -f sha="$base" --silent
    for f in "$work"/*.yaml; do
      put "$fork" "vramless-$v" "manifests/m/momoelbn/vramless/$v/$(basename "$f")" "$f" "New version: momoelbn.vramless $v"
    done
    gh pr create -R microsoft/winget-pkgs --base master --head "momoElbn:vramless-$v" \
      --title "New version: momoelbn.vramless $v" --body "The desktop app's installer. Release notes: https://github.com/momoElbn/vramless/releases/tag/$version"
    ;;
  *) echo "publish.sh: homebrew or winget" >&2; exit 1 ;;
esac
