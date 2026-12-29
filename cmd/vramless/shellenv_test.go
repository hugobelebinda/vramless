package main

import (
	"maps"
	"testing"
)

func TestMergeShellEnv(t *testing.T) {
	current := []string{"PATH=/usr/bin", "KEEP=1", "TERM=xterm-256color"}
	// Noise before and after the marks, a value with a newline and an '=',
	// names that are not names, and the names that are skipped.
	output := []byte("welcome to the shell\n" +
		shellEnvBegin +
		"HOME=/home/person\x00PATH=/opt/homebrew/bin\x00KEEP=2\x00" +
		"MULTI=first\nsecond=x\x00BAD NAME=1\x00=novalue\x001BAD=2\x00" +
		"SHLVL=1\x00PWD=/tmp\x00OLDPWD=/here\x00TERM=dumb\x00VRAMLESS_SHELL_ENV=1\x00\x00" +
		shellEnvEnd +
		"noise after the marks\n")
	got := mergeShellEnv(current, output)
	want := map[string]string{
		"HOME":  "/home/person",      // not in the current environment
		"PATH":  "/opt/homebrew/bin", // always from the shell
		"MULTI": "first\nsecond=x",   // a value with a newline and an '='
	}
	if !maps.Equal(got, want) {
		t.Errorf("mergeShellEnv = %q, want %q", got, want)
	}
	if _, ok := got["KEEP"]; ok {
		t.Error("KEEP was merged although the environment already has it")
	}
}

func TestMergeShellEnvNoMarks(t *testing.T) {
	for _, output := range [][]byte{
		nil,
		[]byte("nothing here\n"),
		[]byte(shellEnvBegin + "HOME=/home/person\x00"), // the end is missing
		[]byte("HOME=/home/person\x00" + shellEnvEnd),   // the begin is missing
	} {
		if got := mergeShellEnv([]string{"PATH=/usr/bin"}, output); len(got) != 0 {
			t.Errorf("mergeShellEnv(%q) = %q, want an empty map", output, got)
		}
	}
}
