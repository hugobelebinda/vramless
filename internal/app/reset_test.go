package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type resetStack struct {
	noStack
	resets int
	fail   error
}

func (f *resetStack) Reset(context.Context) error { f.resets++; return f.fail }

func TestStartingOver(t *testing.T) {
	t.Parallel()
	f, profile := &resetStack{fail: errors.New("the GPU didn't stop")}, "work"
	s := newStackServer(t, serverConfig{Stack: f, UseProfile: func(name string) { profile = name }})
	p := defaultPrefs()
	p.Projects, p.Profile, p.NoGPU = []string{t.TempDir()}, "work", true
	if err := s.prefs.set(p); err != nil {
		t.Fatal(err)
	}
	usage := filepath.Join(s.dir, "usage.db")
	if err := os.WriteFile(usage, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if w := ask(t, s, http.MethodPost, "/api/app/reset", ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "didn't stop") {
		t.Errorf("a failed one: %d %s", w.Code, w.Body)
	}
	if got, err := s.prefs.load(); err != nil || !reflect.DeepEqual(got, p) || profile != "work" {
		t.Errorf("it forgot %+v, %v, profile %q", got, err, profile)
	}
	f.fail = nil
	for range 2 {
		if w := ask(t, s, http.MethodPost, "/api/app/reset", ""); w.Code != http.StatusNoContent {
			t.Errorf("%d %s", w.Code, w.Body)
		}
	}
	if got, err := s.prefs.load(); err != nil || !reflect.DeepEqual(got, defaultPrefs()) || profile != "" {
		t.Errorf("left %+v, %v, profile %q", got, err, profile)
	}
	if _, err := os.Stat(usage); err != nil {
		t.Errorf("the usage: %v", err)
	}
	if w := ask(t, s, http.MethodGet, "/api/app/reset", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("a GET: %d", w.Code)
	}
}

// A paired computer can't have this one forget its settings, and the window of
// one that shows another resets its own.
func TestAPairedComputerCantStartThisOneOver(t *testing.T) {
	t.Parallel()
	desktop, laptop := newComputer(t, func(http.ResponseWriter, *http.Request) {}), newComputer(t, func(http.ResponseWriter, *http.Request) {})
	there, own := &resetStack{}, &resetStack{}
	desktop.s.stack, laptop.s.stack = there, own
	pairUp(t, desktop, laptop)
	laptop.window(t, http.MethodPost, "/api/app/reset", "")
	if there.resets != 0 || own.resets != 1 {
		t.Errorf("reset the desktop %d times, the laptop %d times", there.resets, own.resets)
	}
}
