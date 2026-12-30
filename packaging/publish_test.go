// Package packaging has the tests of the scripts next to it.
package packaging

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeGH answers as GitHub does, from files in $STATE: a branch or a pull request
// that was made is there afterwards. It writes the calls that change something to
// $STATE/calls. While $STATE/refuse has lines, making the branch gives the answer in
// the first of them, with nothing after it.
const fakeGH = `#!/usr/bin/env bash
all="$*"
headers() { case $all in *" -i "*) printf 'HTTP/2.0 %s\r\nServer: x\r\n\r\n' "$1" ;; esac; }
case $all in
  *git/ref/heads/master*) headers "200 OK"; echo 1234 ;;
  *git/ref/heads/vramless-*) [[ -f $STATE/branch ]] ;;
  *git/refs*)
    echo branch >>"$STATE/calls"
    if [[ -s $STATE/refuse ]]; then
      headers "$(head -n 1 "$STATE/refuse")"; sed -i.bak 1d "$STATE/refuse"
      if [[ -f $STATE/made-anyway ]]; then touch "$STATE/branch"; fi
      echo "unexpected end of JSON input" >&2; exit 1
    fi
    touch "$STATE/branch"; headers "201 Created" ;;
  *"-X PUT"*) echo file >>"$STATE/calls"; headers "201 Created" ;;
  *contents*) exit 1 ;;
  *"pulls?state=open"*) headers "200 OK"; if [[ -f $STATE/pr ]]; then echo https://example.com/pr; fi ;;
  *"/pulls -f"*)
    echo pr >>"$STATE/calls"
    if [[ -s $STATE/lost ]]; then
      headers "$(head -n 1 "$STATE/lost")"; sed -i.bak 1d "$STATE/lost"; touch "$STATE/pr"; exit 1
    fi
    touch "$STATE/pr"; headers "201 Created"; echo https://example.com/pr ;;
  *) echo "unexpected: gh $all" >&2; exit 9 ;;
esac
`

func TestWinGetSubmission(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("publish.sh runs on the release's Linux machine")
	}
	const all = "branch file file file pr"
	for _, c := range []struct {
		name  string
		state map[string]string // the files in $STATE before it runs
		calls string
		says  string
		fails bool
	}{
		{name: "the first time", calls: all, says: "https://example.com/pr"},
		{name: "GitHub refuses twice, with nothing to read", state: map[string]string{"refuse": "502 Bad Gateway\n500 Internal Server Error\n"}, calls: "branch " + "branch " + all, says: "HTTP/2.0 502 Bad Gateway"},
		{name: "GitHub made the branch and said it didn't", state: map[string]string{"refuse": "502 Bad Gateway\n422 Unprocessable Entity\n", "made-anyway": ""}, calls: "branch " + all},
		{name: "GitHub made the request and said it didn't", state: map[string]string{"lost": "502 Bad Gateway\n422 Unprocessable Entity\n"}, calls: all + " pr", says: "https://example.com/pr"},
		{name: "a login it doesn't accept isn't tried again", state: map[string]string{"refuse": "401 Unauthorized\n"}, calls: "branch", says: "HTTP/2.0 401 Unauthorized", fails: true},
		{name: "GitHub never answers well", state: map[string]string{"refuse": strings.Repeat("502 Bad Gateway\n", 9)}, calls: "branch branch branch branch branch", fails: true},
		{name: "a run before it stopped after the branch", state: map[string]string{"branch": ""}, calls: "file file file pr"},
		{name: "the request is open already", state: map[string]string{"branch": "", "pr": ""}, says: "is open already"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, text string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
					t.Fatal(err)
				}
			}
			write("gh", fakeGH, 0o755)
			sum := strings.Repeat("ab", 32)
			write("checksums.txt", sum+"  Vramless-Windows-x64-Setup.exe\n"+sum+"  Vramless-Windows-arm64-Setup.exe\n", 0o644)
			for name, text := range c.state {
				write(name, text, 0o644)
			}

			cmd := exec.CommandContext(t.Context(), "bash", "publish.sh", "winget", "v9.9.9", filepath.Join(dir, "checksums.txt")) //nolint:gosec // G204: a file this test made
			cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "STATE="+dir, "PUBLISH_WAIT=0")
			out, err := cmd.CombinedOutput()
			if (err != nil) != c.fails {
				t.Errorf("it ended with %v", err)
			}
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if got := strings.Join(strings.Fields(string(calls)), " "); got != c.calls {
				t.Errorf("it made %q, want %q", got, c.calls)
			}
			if !strings.Contains(string(out), c.says) {
				t.Errorf("it doesn't say %q", c.says)
			}
			if t.Failed() {
				t.Logf("%s", out)
			}
		})
	}
}
