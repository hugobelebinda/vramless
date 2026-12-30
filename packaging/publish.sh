#!/usr/bin/env bash
# publish.sh: point a package manager at a release that is out.
#
# Usage: GH_TOKEN=... packaging/publish.sh homebrew|winget <version, as v0.6.0> <checksums.txt>
#
#   homebrew   writes Casks/vramless.rb in momoElbn/homebrew-tap
#   winget     opens a pull request in microsoft/winget-pkgs from the person's fork;
#              Microsoft's checks and a moderator decide when it merges
#
# When a release's step fails, run it by hand with your own login (gh auth token) and
# the release's checksums.txt: what is there already stays.
set -euo pipefail

where=$1 version=$2 sums=$3
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# api is gh api with a second chance. For the fork of winget-pkgs, which is very
# large and rarely used, GitHub has answered a release's call with 404 (v0.5.8) or with
# an error and nothing else (v0.8.0, v0.8.1), and the same call later with yes. What
# it answers is printed, without the token. A login or a value it doesn't accept
# (401, 422) stays that way, so that isn't asked again.
api() {
  local n status
  for n in 1 2 3 4 5; do
    if gh api -i "$@" >"$work/answer" 2>"$work/error"; then
      tr -d '\r' <"$work/answer" | sed '1,/^$/d' # without the headers
      return
    fi
    status=$(head -n 1 "$work/answer" | tr -d '\r')
    echo "publish.sh: ${status:-no answer} for gh api ${*:1:3}: $(cat "$work/error")" >&2
    [[ $status =~ ^HTTP/[0-9.]+\ (401|422) ]] && return 1
    [[ $n = 5 ]] || sleep $((n * ${PUBLISH_WAIT:-10}))
  done
  return 1
}

# put writes a file, or leaves it when a run before this one did.
put() { # <repo> <branch> <path> <file> <message>
  local sha
  sha=$(gh api "repos/$1/contents/$3?ref=$2" --jq .sha 2>/dev/null) || sha=""
  api -X PUT "repos/$1/contents/$3" -f branch="$2" -f message="$5" -f content="$(base64 <"$4" | tr -d '\n')" ${sha:+-f sha="$sha"} >/dev/null
}

case $where in
  homebrew)
    "$here/macos/cask.sh" "$version" "$sums" >"$work/vramless.rb"
    put momoElbn/homebrew-tap main Casks/vramless.rb "$work/vramless.rb" "vramless $version"
    ;;
  winget)
    "$here/windows/winget.sh" "$version" "$sums" "$work"
    v=${version#v} fork=momoElbn/winget-pkgs
    # The request is the last thing made, so its files are there.
    open() { api "repos/microsoft/winget-pkgs/pulls?state=open&head=momoElbn:vramless-$v" --jq '.[0].html_url // ""'; }
    url=$(open)
    [[ -n $url ]] && { echo "$url is open already"; exit 0; }
    # From wherever the fork's master is. The pull request holds only the new files
    # below, and bringing the fork up to date needs a token that may change
    # workflows, whenever Microsoft changed one of theirs (v0.6.0's release).
    base=$(api "repos/$fork/git/ref/heads/master" --jq .object.sha)
    # The branch is there already when a run before this one made it, or when GitHub
    # made it and then answered with an error.
    made() { gh api "repos/$fork/git/ref/heads/vramless-$v" --silent 2>/dev/null; }
    made || api "repos/$fork/git/refs" -f ref="refs/heads/vramless-$v" -f sha="$base" >/dev/null || made
    for f in "$work"/*.yaml; do
      put "$fork" "vramless-$v" "manifests/m/momoelbn/vramless/$v/$(basename "$f")" "$f" "New version: momoelbn.vramless $v"
    done
    api repos/microsoft/winget-pkgs/pulls -f base=master -f head="momoElbn:vramless-$v" \
      -f title="New version: momoelbn.vramless $v" \
      -f body="The desktop app's installer. Release notes: https://github.com/momoElbn/vramless/releases/tag/$version" \
      --jq .html_url || { url=$(open); echo "${url:?there is no request}"; }
    ;;
  *) echo "publish.sh: homebrew or winget" >&2; exit 1 ;;
esac
