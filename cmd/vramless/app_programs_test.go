package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/momoElbn/vramless/internal/tools"
)

func TestFindOpencode(t *testing.T) {
	h := newHarness(t)
	dir := filepath.Join(h.home, "tools")
	own := tools.Path(dir, "opencode")
	yours := ""
	h.env.look = func(string) (string, error) {
		if yours == "" {
			return "", errors.New("not found")
		}
		return "/usr/bin/opencode", nil
	}
	h.env.run = func(_ context.Context, name string, _ ...string) ([]byte, error) {
		if name == own {
			return []byte("2.6.7"), nil
		}
		return []byte(yours), nil
	}
	t.Setenv("PATH", "/usr/bin")

	if _, err := findOpencode(t.Context(), h.env, dir); err == nil || !strings.Contains(err.Error(), "isn't on this computer") {
		t.Errorf("without one: %v", err)
	}
	yours = "1.19.6"
	if _, err := findOpencode(t.Context(), h.env, dir); err == nil || !strings.Contains(err.Error(), "1.19.6") {
		t.Errorf("with an old one: %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if o, err := findOpencode(t.Context(), h.env, dir); err != nil || o.Path != own || !o.Own || !strings.HasPrefix(os.Getenv("PATH"), dir) {
		t.Errorf("with an old one and the app's: %+v, %v, PATH %s", o, err, os.Getenv("PATH"))
	}
	yours = "2.3.2"
	if o, err := findOpencode(t.Context(), h.env, dir); err != nil || o.Version != "2.3.2" || o.Own {
		t.Errorf("the person's own comes first: %+v, %v", o, err)
	}
}

func TestMisplaced(t *testing.T) {
	for exe, bad := range map[string]bool{
		"/Applications/Vramless.app" + bundleCLI:                                         false,
		"/Volumes/Vramless/Vramless.app" + bundleCLI:                                     true,
		"/private/var/folders/x/T/AppTranslocation/1-2/d/Vramless.app" + bundleCLI:       true,
		"/opt/homebrew/Caskroom/vramless/0.6.0/Vramless.app/Contents/Resources/vramless": false,
	} {
		if err := misplaced(exe); (err != nil) != bad {
			t.Errorf("%s: %v", exe, err)
		}
	}
}

func TestCommandLink(t *testing.T) {
	dir := t.TempDir()
	var script string
	c := commandLink{
		cli: "/Applications/It's \"mine\".app" + bundleCLI, link: filepath.Join(dir, "none", "vramless"),
		look: func(string) (string, error) { return "", errors.New("not found") },
		run:  func(_ context.Context, _ string, args ...string) ([]byte, error) { script = args[1]; return nil, nil },
	}
	if c.Installed() {
		t.Error("installed")
	}
	// The folder isn't there, so the link needs the administrator.
	if err := c.Install(t.Context()); err != nil || !strings.Contains(script, `ln -s '/Applications/It'\\''s \"mine\".app/Contents`) {
		t.Errorf("%v, ran %s", err, script)
	}
	// Another program of that name stays.
	c.link = filepath.Join(dir, "vramless")
	if err := os.WriteFile(c.link, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.Install(t.Context()); err == nil {
		t.Error("another program was replaced")
	}
}
