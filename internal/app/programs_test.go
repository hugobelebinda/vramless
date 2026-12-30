package app

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/momoElbn/vramless/internal/awslogin"
)

// eventually waits until what the goroutines do holds.
func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for range 500 {
		if holds() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("waited too long for %s", what)
}

func TestOpencodeIsInstalledFromTheWindow(t *testing.T) {
	var there, asked atomic.Bool
	used := make(chan string, 4)
	k := &keeper{
		find: func(context.Context) (Opencode, error) {
			if !there.Load() {
				return Opencode{}, errors.New("it isn't on this computer yet")
			}
			return Opencode{Path: helperBinary(t), Version: "2.6.7", Own: true}, nil
		},
		environ: func(context.Context) []string { return helperEnviron(t.TempDir()) },
		use:     func(url, _ string) { used <- url }, log: discardLog(),
	}
	k.install = func(_ context.Context, name string, progress func(done, total int64)) error {
		progress(5, 10)
		if got := k.get(); name != "opencode" || got.State != "installing" || got.Done != 5 || got.Total != 10 {
			t.Errorf("installing %s: %+v", name, got)
		}
		if !asked.Swap(true) {
			return errors.New("no network")
		}
		there.Store(true)
		return nil
	}
	s := newStackServer(t, serverConfig{Opencode: k, Life: t.Context(), Has: func(context.Context, string) bool { return false }})
	if err := k.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	eventually(t, "missing", func() bool { return k.get().State == "missing" })
	var list []Program
	decodeJSON(t, ask(t, s, http.MethodGet, "/api/app/programs", "").Body.String(), &list)
	if len(list) != 3 || list[0].Name != "opencode" || list[0].Error == "" || list[1].State != "missing" {
		t.Errorf("programs %+v", list)
	}
	install := func() int {
		return ask(t, s, http.MethodPost, "/api/app/programs", `{"name":"opencode","do":"install"}`).Code
	}
	if code := install(); code != http.StatusAccepted {
		t.Fatalf("install: %d", code)
	}
	eventually(t, "the failure", func() bool { return k.get().State == "failed" && k.get().Error == "no network" })
	if code := install(); code != http.StatusAccepted {
		t.Fatalf("install again: %d", code)
	}
	eventually(t, "opencode", func() bool { return k.get().State == "ready" })
	if url := <-used; !strings.HasPrefix(url, "http://127.0.0.1:") || k.get().Version != "2.6.7" {
		t.Errorf("used %s, %+v", url, k.get())
	}
	// It ends by itself: the window says so, and can start it again.
	_ = k.proc.cmd.Process.Kill()
	eventually(t, "its end", func() bool { return k.get().State == "failed" })
	if code := ask(t, s, http.MethodPost, "/api/app/programs", `{"name":"opencode","do":"start"}`).Code; code != http.StatusAccepted {
		t.Fatalf("start: %d", code)
	}
	eventually(t, "opencode again", func() bool { return k.get().State == "ready" })
	if err := k.Close(); err != nil {
		t.Errorf("close: %v", err)
	}
	if err := k.Start(t.Context()); err == nil {
		t.Error("it started after the end")
	}
	if code := ask(t, s, http.MethodPost, "/api/app/programs", `{"name":"curl","do":"install"}`).Code; code != http.StatusBadRequest {
		t.Errorf("another program: %d", code)
	}
}

func TestSlowCallsAreAskedAgain(t *testing.T) {
	var p patience
	release := make(chan struct{})
	serve := func(w http.ResponseWriter, r *http.Request) {
		<-release
		if r.Context().Err() != nil {
			t.Error("the call was cut off")
		}
		writeError(w, http.StatusConflict, Needs{What: "aws", Text: "Sign in"})
	}
	ctx, cancel := context.WithCancel(t.Context())
	w := httptest.NewRecorder()
	p.patiently(w, httptest.NewRequestWithContext(ctx, http.MethodPost, "/x", strings.NewReader("{}")), time.Millisecond, serve)
	cancel()
	var more struct{ Wait string }
	decodeJSON(t, w.Body.String(), &more)
	if w.Code != http.StatusAccepted || more.Wait == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	close(release)
	w = httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/app/wait?id="+more.Wait, nil)
	p.wait(w, r, time.Minute)
	if w.Code != http.StatusConflict || w.Body.String() != `{"error":"Sign in","needs":"aws"}`+"\n" || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("%d %s %v", w.Code, w.Body, w.Header())
	}
	w = httptest.NewRecorder()
	if p.wait(w, r, time.Minute); w.Code != http.StatusNotFound {
		t.Errorf("an answer was given twice: %d", w.Code)
	}
}

func TestGitHubToolIsInstalledByItself(t *testing.T) {
	t.Parallel()
	var has, failed atomic.Bool
	release := make(chan struct{})
	s := newStackServer(t, serverConfig{
		Life: t.Context(), Has: func(_ context.Context, name string) bool { return name == "git" || has.Load() },
		OpenURL: func(string) error { return nil },
		Follow:  func(context.Context, func(string), string, ...string) error { return nil },
		Install: func(_ context.Context, name string, progress func(done, total int64)) error {
			if has.Load() || name != "gh" {
				t.Errorf("installed %s, there: %v", name, has.Load())
			}
			progress(5, 10)
			<-release
			if !failed.Swap(true) {
				return errors.New("no network")
			}
			has.Store(true)
			return nil
		},
	})
	gh := func() Program {
		var list []Program
		decodeJSON(t, ask(t, s, http.MethodGet, "/api/app/programs", "").Body.String(), &list)
		return list[0]
	}
	install := func() int {
		return ask(t, s, http.MethodPost, "/api/app/programs", `{"name":"gh","do":"install"}`).Code
	}
	if code := install(); code != http.StatusAccepted {
		t.Fatalf("install: %d", code)
	}
	eventually(t, "the progress", func() bool { p := gh(); return p.State == "installing" && p.Done == 5 && p.Total == 10 })
	if code := install(); code != http.StatusConflict {
		t.Errorf("twice at once: %d", code)
	}
	release <- struct{}{}
	eventually(t, "the failure", func() bool { p := gh(); return p.State == "failed" && p.Error == "no network" })
	if code := install(); code != http.StatusAccepted {
		t.Fatalf("install again: %d", code)
	}
	// The sign-in waits for that install, and doesn't start its own.
	ask(t, s, http.MethodPost, "/api/app/github/connect", "")
	release <- struct{}{}
	eventually(t, "the sign-in", func() bool { return s.ghLogin.get().State == "done" })
	if p := gh(); p.State != "ready" {
		t.Errorf("after: %+v", p)
	}
}

func TestGitHubSignIn(t *testing.T) {
	t.Parallel()
	var has atomic.Bool
	opened := make(chan string, 1)
	finish := make(chan error, 1)
	s := newStackServer(t, serverConfig{
		Life: t.Context(), Has: func(context.Context, string) bool { return has.Load() },
		OpenURL: func(url string) error { opened <- url; return nil },
		Install: func(_ context.Context, name string, _ func(done, total int64)) error {
			has.Store(name == "gh")
			return nil
		},
		Follow: func(_ context.Context, line func(string), name string, args ...string) error {
			if name != "gh" || args[0] != "auth" || args[1] != "login" {
				t.Errorf("ran %s %v", name, args)
			}
			line("! First copy your one-time code: AB12-CD34")
			err := <-finish
			if err != nil {
				line("the code expired")
			}
			return err
		},
	})
	state := func() (v ghSignIn) {
		decodeJSON(t, ask(t, s, http.MethodGet, "/api/app/github/connect", "").Body.String(), &v)
		return v
	}
	if got := state(); got.State != "idle" {
		t.Errorf("before: %+v", got)
	}
	ask(t, s, http.MethodPost, "/api/app/github/connect", "")
	if url := <-opened; url != ghDevicePage {
		t.Errorf("opened %s", url)
	}
	if got := state(); got.State != "browser" || got.Code != "AB12-CD34" {
		t.Errorf("in the browser: %+v", got)
	}
	finish <- errors.New("exit status 1")
	eventually(t, "the failure", func() bool { return state().Error == "the code expired" })
	ask(t, s, http.MethodPost, "/api/app/github/connect", "")
	<-opened
	finish <- nil
	eventually(t, "the sign-in", func() bool { return state().State == "done" })
}

type fakeSignIn struct {
	now   awslogin.Status
	asked awslogin.Request
}

func (f *fakeSignIn) Start(r awslogin.Request) error {
	f.asked, f.now = r, awslogin.Status{State: "browser", URL: "https://us-east-1.signin.aws.amazon.com/v1/authorize?state=x"}
	return nil
}
func (f *fakeSignIn) Status() awslogin.Status { return f.now }
func (f *fakeSignIn) Cancel()                 { f.now = awslogin.Status{State: "idle"} }
func (f *fakeSignIn) Choose(account, _ string) error {
	if account != "1" {
		return errors.New("not yours")
	}
	f.now = awslogin.Status{State: "done", Profile: "vramless"}
	return nil
}

func TestAWSSignInRoutes(t *testing.T) {
	t.Parallel()
	f := &fakeSignIn{now: awslogin.Status{State: "idle"}}
	opened := ""
	s := newStackServer(t, serverConfig{SignIn: f, OpenURL: func(url string) error { opened = url; return nil }})
	if w := ask(t, s, http.MethodPost, "/api/app/aws/page", ""); w.Code != http.StatusConflict {
		t.Errorf("a page without a sign-in: %d", w.Code)
	}
	w := ask(t, s, http.MethodPost, "/api/app/aws", `{"how":"company","address":"acme"}`)
	if w.Code != http.StatusOK || f.asked.Address != "acme" || strings.Contains(w.Body.String(), "authorize") || !strings.Contains(w.Body.String(), `"browser"`) {
		t.Errorf("start: %d %s", w.Code, w.Body)
	}
	if w := ask(t, s, http.MethodPost, "/api/app/aws/page", ""); w.Code != http.StatusNoContent || opened != f.now.URL {
		t.Errorf("the page: %d, opened %q", w.Code, opened)
	}
	if w := ask(t, s, http.MethodPost, "/api/app/aws/role", `{"account":"2","role":"Admin"}`); w.Code != http.StatusConflict {
		t.Errorf("another account: %d", w.Code)
	}
	if w := ask(t, s, http.MethodPost, "/api/app/aws/role", `{"account":"1","role":"Admin"}`); w.Code != http.StatusNoContent {
		t.Errorf("the account: %d", w.Code)
	}
	// The next start of the app uses the profile the sign-in went to.
	if w := ask(t, s, http.MethodGet, "/api/app/aws", ""); !strings.Contains(w.Body.String(), `"done"`) || SavedProfile(s.prefs.dir) != "vramless" {
		t.Errorf("signed in: %s, and the profile kept is %q", w.Body, SavedProfile(s.prefs.dir))
	}
	if w := ask(t, s, http.MethodDelete, "/api/app/aws", ""); !strings.Contains(w.Body.String(), `"idle"`) {
		t.Errorf("cancel: %s", w.Body)
	}
}

func TestNewerRelease(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"v0.6.0", "v0.5.8", true}, {"v0.10.0", "v0.9.9", true}, {"v0.5.8", "v0.5.8", false}, {"v0.5.7", "v0.5.8", false}, {"v1.0.0", "dev", false}, {"nonsense", "v0.5.8", false}} {
		if newer(c.a, c.b) != c.want {
			t.Errorf("newer(%s, %s) = %v", c.a, c.b, !c.want)
		}
	}
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if ua := r.Header.Get("User-Agent"); ua != "vramless" {
			t.Errorf("it says %q", ua)
		}
		writeJSON(w, http.StatusOK, map[string]string{"tag_name": "v0.7.0", "html_url": "https://github.com/x"})
	}))
	defer srv.Close()
	u := updates{from: srv.URL}
	if v, err := u.check(t.Context(), ""); err != nil || v.Version != "" || calls != 0 {
		t.Errorf("a build of one's own asked: %+v, %v", v, err)
	}
	for range 2 {
		if v, err := u.check(t.Context(), "v0.6.0"); err != nil || v.Version != "v0.7.0" {
			t.Errorf("%+v, %v", v, err)
		}
	}
	if calls != 1 {
		t.Errorf("asked %d times", calls)
	}
}

type fakeUpgrade struct {
	mu       sync.Mutex
	err      error
	tags     []string
	reopened int
	hold     chan struct{}
}

func (f *fakeUpgrade) Install(_ context.Context, tag string, progress func(done, total int64)) error {
	progress(3, 10)
	<-f.hold
	progress(10, 10)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tags = append(f.tags, tag)
	return f.err
}

func (f *fakeUpgrade) Reopen(...int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reopened++
	return nil
}

func TestTheAppInstallsItsUpdateAndRestarts(t *testing.T) {
	t.Parallel()
	releases := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"tag_name": "v0.7.0", "html_url": "https://github.com/x"})
	}))
	defer releases.Close()
	type view struct {
		Version, URL, State, Problem string
		Install                      bool
		Done, Total                  int64
	}
	start := func(up Upgrade) (s *server, quit chan struct{}, look func() view) {
		quit = make(chan struct{})
		s = testServer(t, serverConfig{HostPort: testHostPort, Session: "s", Life: t.Context(), Release: "v0.6.0", Upgrade: up, Quit: func() { close(quit) }})
		s.updates.from = releases.URL
		return s, quit, func() (v view) {
			decodeJSON(t, ask(t, s, http.MethodGet, "/api/app/update", "").Body.String(), &v)
			return v
		}
	}
	wait := func(look func() view, state string) view {
		t.Helper()
		for range 200 {
			if v := look(); v.State == state {
				return v
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("it never was %q: %+v", state, look())
		return view{}
	}

	s, _, look := start(nil)
	if v := look(); v.Version != "v0.7.0" || v.Install {
		t.Errorf("a copy that isn't the app's to replace: %+v", v)
	}
	if w := ask(t, s, http.MethodPost, "/api/app/update", "{}"); w.Code != http.StatusConflict {
		t.Errorf("installed anyway: %d", w.Code)
	}

	up := &fakeUpgrade{hold: make(chan struct{})}
	s, quit, look := start(up)
	if v := look(); !v.Install || v.State != "" {
		t.Errorf("before: %+v", v)
	}
	if w := ask(t, s, http.MethodPost, "/api/app/update", `{"restart":true}`); w.Code != http.StatusConflict {
		t.Errorf("a restart without an install: %d", w.Code)
	}
	for range 2 { // a second click changes nothing
		if w := ask(t, s, http.MethodPost, "/api/app/update", "{}"); w.Code != http.StatusAccepted {
			t.Fatalf("install: %d %s", w.Code, w.Body)
		}
	}
	for look().Done != 3 {
		time.Sleep(time.Millisecond)
	}
	if v := look(); v.State != "downloading" || v.Total != 10 {
		t.Errorf("on the way: %+v", v)
	}
	close(up.hold)
	wait(look, "installed")
	if w := ask(t, s, http.MethodPost, "/api/app/update", `{"restart":true}`); w.Code != http.StatusNoContent {
		t.Fatalf("restart: %d %s", w.Code, w.Body)
	}
	select {
	case <-quit:
	case <-time.After(5 * time.Second):
		t.Error("the app didn't close")
	}
	up.mu.Lock()
	defer up.mu.Unlock()
	if len(up.tags) != 1 || up.tags[0] != "v0.7.0" || up.reopened != 1 {
		t.Errorf("installed %q, opened again %d times", up.tags, up.reopened)
	}

	bad := &fakeUpgrade{hold: make(chan struct{}), err: errors.New("no room")}
	close(bad.hold)
	s, _, look = start(bad)
	ask(t, s, http.MethodPost, "/api/app/update", "{}")
	if v := wait(look, "failed"); v.Problem != "no room" {
		t.Errorf("a failure: %+v", v)
	}
}
