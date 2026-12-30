// Package makefile tests the Makefile itself.
package makefile

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// recorder stands in for the programs the Makefile runs: it writes one line, with
// its name, GOBIN and each argument ended by a unit separator. Its `go install`
// puts a recorder where the real one would put golangci-lint.
const recorder = `#!/usr/bin/env bash
{ printf '%s\x1f' "${0##*/}" "${GOBIN:-}" "$@"; echo; } >>"$MAKEFILE_TEST_LOG"
if [[ ${1:-} == install ]]; then
  mkdir -p "$GOBIN"
  cp "$0" "$GOBIN/golangci-lint"
fi
`

// A checkout in a folder such as "My Projects" builds and lints like any other:
// no path is cut in two at the space.
func TestCheckoutPathWithSpaces(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Makefile needs bash")
	}
	if _, err := exec.LookPath("make"); err != nil {
		t.Skip("make is not installed")
	}
	tmp, err := filepath.EvalSymlinks(t.TempDir()) // as make's CURDIR has it
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "my own projects")
	tools := filepath.Join(tmp, "tools")
	for _, d := range []string{dir, tools} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	makefile, err := os.ReadFile("../../Makefile")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), makefile, 0o600); err != nil { //nolint:gosec // G703: this repository's Makefile, copied to a test folder
		t.Fatal(err)
	}
	for _, name := range []string{"go", "shellcheck", "terraform", "tflint", "checkov"} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte(recorder), 0o700); err != nil { //nolint:gosec // G306: a program has to be executable
			t.Fatal(err)
		}
	}

	log := filepath.Join(tmp, "calls")
	// Without ARCH_DOCS, lint has no copies of documents to compare.
	cmd := exec.CommandContext(t.Context(), "make", "build", "lint", "tf-lint", "ARCH_DOCS=")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"), "MAKEFILE_TEST_LOG="+log)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make: %v\n%s", err, out)
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}

	var outputs, configs []string
	var installedIn string
	linted := false
	for call := range strings.Lines(string(data)) {
		words := strings.Split(strings.TrimSuffix(call, "\x1f\n"), "\x1f")
		name, gobin, args := words[0], words[1], words[2:]
		switch {
		case name == "go" && args[0] == "build":
			i := slices.Index(args, "-o")
			outputs = append(outputs, inside(dir, args[i+1]))
			if len(args) != i+3 {
				t.Errorf("go build got %q after -o, want one path and one package", args[i+1:])
			}
		case name == "go" && args[0] == "install":
			installedIn = filepath.Clean(gobin)
		case name == "golangci-lint":
			linted = true
		case name == "tflint":
			for _, a := range args {
				if v, ok := strings.CutPrefix(a, "--config="); ok {
					configs = append(configs, v)
				}
			}
		}
	}
	if want := []string{filepath.Join(dir, "bin", "linux-amd64", "vramless-agent"), filepath.Join(dir, "bin")}; !slices.Equal(outputs, want) {
		t.Errorf("go build writes to %q, want %q", outputs, want)
	}
	if want := filepath.Join(dir, "bin", "tools"); filepath.Dir(installedIn) != want {
		t.Errorf("golangci-lint is installed in %q, want a folder of %q", installedIn, want)
	}
	if !linted {
		t.Error("golangci-lint didn't run")
	}
	if len(configs) == 0 {
		t.Error("tflint got no --config")
	}
	for _, c := range configs {
		if want := filepath.Join(dir, "deploy", "terraform", ".tflint.hcl"); c != want {
			t.Errorf("tflint --config=%q, want %q", c, want)
		}
	}
}

// inside is path as a program running in dir sees it.
func inside(dir, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(dir, path)
}
