//go:build windows

package main

import "testing"

func TestPathEdits(t *testing.T) {
	const dir = `C:\Users\Ada\AppData\Local\Programs\Vramless`
	const rest = `%USERPROFILE%\bin;C:\Tools\;"C:\Program Files\x"`
	for name, c := range map[string]struct{ path, added, removed string }{
		"empty":         {"", dir, ""},
		"others":        {rest, rest + ";" + dir, rest},
		"a last ;":      {rest + ";", rest + ";" + dir, rest + ";"},
		"there already": {rest + ";" + dir, rest + ";" + dir, rest},
		"another case":  {`c:\users\ada\appdata\local\programs\vramless\;` + rest, `c:\users\ada\appdata\local\programs\vramless\;` + rest, rest},
		"a longer name": {dir + " Beta", dir + " Beta;" + dir, dir + " Beta"},
	} {
		if got := withDir(c.path, dir); got != c.added {
			t.Errorf("%s: added = %q, want %q", name, got, c.added)
		}
		if got := withoutDir(c.path, dir); got != c.removed {
			t.Errorf("%s: removed = %q, want %q", name, got, c.removed)
		}
	}
}
