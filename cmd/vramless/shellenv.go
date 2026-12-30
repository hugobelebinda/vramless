package main

import (
	"bytes"
	"regexp"
	"strings"
)

// The marks the shell's setup prints around the environment, so that
// mergeShellEnv can tell it from the noise of the setup itself.
const (
	shellEnvBegin = "\nVRAMLESS_ENV_BEGIN\n"
	shellEnvEnd   = "\nVRAMLESS_ENV_END\n"
)

// shellEnvName is a variable name a shell may set.
var shellEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// shellEnvSkip are the names that describe this process rather than the
// person: merging them would confuse the shell and the app.
var shellEnvSkip = map[string]bool{
	"SHLVL":              true,
	"PWD":                true,
	"OLDPWD":             true,
	"_":                  true,
	"TERM":               true,
	"VRAMLESS_SHELL_ENV": true,
}

// mergeShellEnv is what loadShellEnv should set: the variables of output
// between the two marks, NUL-separated KEY=VALUE. PATH is always taken from
// the shell; every other variable only when the current environment doesn't
// have it. Names that are not [A-Za-z_][A-Za-z0-9_]* and the ones in
// shellEnvSkip are skipped. Without the marks, output holds nothing to merge.
func mergeShellEnv(current []string, output []byte) map[string]string {
	updates := map[string]string{}
	start := bytes.Index(output, []byte(shellEnvBegin))
	if start < 0 {
		return updates
	}
	body := output[start+len(shellEnvBegin):]
	end := bytes.Index(body, []byte(shellEnvEnd))
	if end < 0 {
		return updates
	}
	have := make(map[string]bool, len(current))
	for _, kv := range current {
		if i := strings.Index(kv, "="); i > 0 {
			have[kv[:i]] = true
		}
	}
	for _, entry := range strings.Split(string(body[:end]), "\x00") {
		i := strings.Index(entry, "=")
		if i <= 0 {
			continue
		}
		name, value := entry[:i], entry[i+1:]
		if !shellEnvName.MatchString(name) || shellEnvSkip[name] {
			continue
		}
		if name == "PATH" || !have[name] {
			updates[name] = value
		}
	}
	return updates
}
