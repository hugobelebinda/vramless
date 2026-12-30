package app

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type eraseStack struct {
	noStack
	erased int
	fail   error
}

func (f *eraseStack) Erase(context.Context) error { f.erased++; return f.fail }

func TestErase(t *testing.T) {
	t.Parallel()
	f, profile := &eraseStack{fail: errors.New("AWS refused")}, "work"
	s := newStackServer(t, serverConfig{Stack: f, UseProfile: func(name string) { profile = name }})
	p := defaultPrefs()
	p.Projects, p.Profile, p.NoGPU = []string{t.TempDir()}, "work", true
	if err := s.prefs.set(p); err != nil {
		t.Fatal(err)
	}
	if w := ask(t, s, http.MethodPost, "/api/app/erase", ""); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "AWS refused") {
		t.Errorf("a failed one: %d %s", w.Code, w.Body)
	}
	if got, err := s.prefs.load(); err != nil || !reflect.DeepEqual(got, p) || profile != "work" {
		t.Errorf("it forgot %+v, %v, profile %q", got, err, profile)
	}
	f.fail = nil
	for range 2 {
		if w := ask(t, s, http.MethodPost, "/api/app/erase", ""); w.Code != http.StatusNoContent {
			t.Errorf("%d %s", w.Code, w.Body)
		}
	}
	if got, err := s.prefs.load(); err != nil || !reflect.DeepEqual(got, defaultPrefs()) || profile != "" {
		t.Errorf("left %+v, %v, profile %q", got, err, profile)
	}
	if w := ask(t, s, http.MethodGet, "/api/app/erase", ""); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("a GET: %d", w.Code)
	}
}

// A window that shows another computer erases its own, and both sides of a
// pairing go with it.
func TestEraseEndsThePairings(t *testing.T) {
	t.Parallel()
	desktop, laptop := newComputer(t, func(http.ResponseWriter, *http.Request) {}), newComputer(t, func(http.ResponseWriter, *http.Request) {})
	there, own := &eraseStack{}, &eraseStack{}
	desktop.s.stack, laptop.s.stack = there, own
	pairUp(t, desktop, laptop)
	laptop.ask(t, http.MethodPost, "/api/app/erase", "", nil)
	if there.erased != 0 || own.erased != 1 {
		t.Errorf("erased the desktop %d times, the laptop %d times", there.erased, own.erased)
	}
	if b, err := laptop.shelf.Get(); err != nil || len(b.Hosts) != 0 || b.Active != "" {
		t.Errorf("still paired: %+v, %v", b, err)
	}
	desktop.ask(t, http.MethodPost, "/api/app/erase", "", nil)
	if b, err := desktop.shelf.Get(); err != nil || len(b.Guests) != 0 || b.On {
		t.Errorf("still lets in: %+v, %v", b, err)
	}
}
