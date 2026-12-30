package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeAccounts is opencode as far as the accounts go.
type fakeAccounts struct {
	mu        sync.Mutex
	connected map[string][]string // integration -> credentials
	keys      map[string]string
	calls     []string
	status    string // of the sign-in
	message   string
	late      int        // how often it doesn't know a service yet
	lists     [][]string // the services it knows, for each time it is asked at first
}

func (f *fakeAccounts) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	if _, password, _ := r.BasicAuth(); password != "pw" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	data := func(v any) { writeJSON(w, http.StatusOK, map[string]any{"data": v}) }
	one := func(id string) map[string]any {
		methods := map[string][]map[string]string{
			"claude-agent":   {{"type": "external", "id": "claude-login"}},
			"openai":         {{"type": "key"}, {"type": "oauth", "id": "chatgpt-browser"}},
			"github-copilot": {{"type": "oauth", "id": "device"}},
		}[id]
		connections := []map[string]string{}
		for _, c := range f.connected[id] {
			method := "oauth"
			if f.keys[id] != "" {
				method = "key"
			}
			connections = append(connections, map[string]string{"type": "credential", "id": c, "method": method})
		}
		return map[string]any{"id": id, "methods": methods, "connections": connections}
	}
	if _, err := os.Stat(r.URL.Query().Get("location[directory]")); err != nil { //nolint:gosec // G703: the test's own folder
		w.WriteHeader(http.StatusNotFound)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/"), "/")
	var in struct{ Key, MethodID string }
	_ = json.NewDecoder(r.Body).Decode(&in)
	switch {
	case parts[0] == "credential" && r.Method == http.MethodDelete:
		for id, list := range f.connected {
			f.connected[id] = slices.DeleteFunc(list, func(c string) bool { return c == parts[1] })
		}
		w.WriteHeader(http.StatusNoContent)
	case len(parts) == 1:
		all := []any{}
		if len(f.lists) > 0 {
			for _, id := range f.lists[0] {
				all = append(all, one(id))
			}
			f.lists = f.lists[1:]
			data(all)
			return
		}
		for _, a := range accounts {
			for _, id := range a.integrations() {
				all = append(all, one(id))
			}
		}
		data(all)
	case len(parts) == 2:
		if f.late > 0 {
			f.late--
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "not found"})
			return
		}
		data(one(parts[1]))
	case parts[3] == "key":
		f.keys[parts[1]] = in.Key
		f.connected[parts[1]] = append(f.connected[parts[1]], "cred_key")
		w.WriteHeader(http.StatusNoContent)
	case parts[3] == "external":
		f.connected[parts[1]] = append(f.connected[parts[1]], "cred_claude")
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPost:
		data(map[string]string{"attemptID": "con_1", "url": "https://sign.in/" + in.MethodID, "instructions": "Enter code: AB12-CD34"})
	case r.Method == http.MethodDelete:
		w.WriteHeader(http.StatusNoContent)
	default:
		if f.status == "complete" {
			f.connected[parts[1]] = []string{"cred_plan"}
		}
		data(map[string]string{"status": f.status, "message": f.message})
	}
}

func (f *fakeAccounts) set(status, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status, f.message = status, message
}

func (f *fakeAccounts) called(call string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Contains(f.calls, call)
}

func accountServer(t *testing.T, cfg serverConfig) (*server, *fakeAccounts, *bytes.Buffer) {
	t.Helper()
	f := &fakeAccounts{connected: map[string][]string{}, keys: map[string]string{}, status: "pending"}
	oc := httptest.NewServer(f)
	t.Cleanup(oc.Close)
	log := &bytes.Buffer{}
	cfg.OcURL, cfg.OcPassword, cfg.Session = oc.URL, "pw", "s"
	cfg.Log = slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := testServer(t, cfg)
	s.pace = time.Millisecond
	return s, f, log
}

// login waits for the sign-in to reach state.
func login(t *testing.T, s *server, state string) accountLogin {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if now := s.accounts.get(); now.State == state {
			return now
		}
	}
	t.Fatalf("the sign-in is %+v, want %s", s.accounts.get(), state)
	return accountLogin{}
}

func accountNow(t *testing.T, s *server, id string) AIAccount {
	t.Helper()
	rec := ask(t, s, http.MethodGet, "/api/app/accounts", "")
	var all []AIAccount
	decodeJSON(t, rec.Body.String(), &all)
	i := slices.IndexFunc(all, func(a AIAccount) bool { return a.ID == id })
	if i < 0 {
		t.Fatalf("no %s in %s", id, rec.Body)
	}
	return all[i]
}

func TestAccountWithAKey(t *testing.T) {
	const secret = "sk-very-secret-key"      //nolint:gosec // G101: made up
	dir := filepath.Join(t.TempDir(), "new") // a new computer has no folder yet, and opencode refuses one that isn't there
	s, f, log := accountServer(t, serverConfig{PrefsDir: dir})
	f.late = 2 // opencode has just started

	for _, body := range []string{`{"id":"nobody","how":"key","key":"` + secret + `"}`, `{"id":"copilot","how":"key","key":"` + secret + `"}`,
		`{"id":"xai","how":"login"}`, `{"id":"mistral","how":"login"}`, `{"id":"google","how":"key","key":"two words"}`, `{"id":"google","how":"key","key":""}`, `{"id":"google"}`} {
		if rec := ask(t, s, http.MethodPost, "/api/app/accounts/connect", body); rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), secret) {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	answers := ask(t, s, http.MethodPost, "/api/app/accounts/connect", `{"id":"google","how":"key","key":" `+secret+` "}`).Body.String()
	login(t, s, "done")
	if f.keys["google"] != secret {
		t.Errorf("opencode got the key %q", f.keys["google"])
	}
	if a := accountNow(t, s, "google"); !slices.Equal(a.Using, []string{"key"}) || !slices.Equal(a.Ways, []string{"login", "key"}) {
		t.Errorf("Google is %+v", a)
	}
	answers += ask(t, s, http.MethodGet, "/api/app/accounts/connect", "").Body.String() + ask(t, s, http.MethodGet, "/api/app/accounts", "").Body.String()
	if strings.Contains(answers, secret) || strings.Contains(log.String(), secret) {
		t.Error("the key is in an answer or in the log")
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if data, _ := os.ReadFile(filepath.Join(dir, f.Name())); bytes.Contains(data, []byte(secret)) {
			t.Errorf("the key is in %s", f.Name())
		}
	}
	if f.called("GET /api/credential") {
		t.Error("the app asked opencode for the secrets")
	}

	if rec := ask(t, s, http.MethodPost, "/api/app/accounts/disconnect", `{"id":"google"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("disconnect: %d %s", rec.Code, rec.Body)
	}
	if a := accountNow(t, s, "google"); len(a.Using) != 0 {
		t.Errorf("Google is still connected: %+v", a)
	}
	// The window can't reach opencode's own calls for this.
	for _, path := range []string{"/api/oc/credential", "/api/oc/integration", "/api/oc/integration/google"} {
		if rec := ask(t, s, http.MethodGet, path, ""); rec.Code != http.StatusNotFound {
			t.Errorf("%s answers %d", path, rec.Code)
		}
	}
}

// An opencode that has just started knows no service, then some of them: an
// account that is connected must not look as if it weren't.
func TestAccountsOfAnOpencodeThatHasJustStarted(t *testing.T) {
	s, f, _ := accountServer(t, serverConfig{})
	f.connected[claudeAgent] = []string{"cred_claude"}
	f.lists = [][]string{{}, {"openai", "anthropic"}}
	if a := accountNow(t, s, "claude"); !slices.Equal(a.Using, []string{"plan"}) {
		t.Errorf("Claude is %+v", a)
	}

	// One that never knows them all is waited for once, and one that knows none is an error.
	s.loading = 20 * time.Millisecond
	some := slices.Repeat([][]string{{"openai"}}, 10000)
	f.lists = slices.Repeat([][]string{{}}, 10000)
	if rec := ask(t, s, http.MethodGet, "/api/app/accounts", ""); rec.Code != http.StatusBadGateway {
		t.Errorf("without a service: %d %s", rec.Code, rec.Body)
	}
	f.lists = some
	accountNow(t, s, "openai")
	left := len(f.lists)
	if accountNow(t, s, "openai"); len(f.lists) != left-1 {
		t.Errorf("asked %d times, once it was waited for", left-len(f.lists))
	}
}

func TestAccountSignIn(t *testing.T) {
	var mu sync.Mutex
	var pages []string
	s, f, _ := accountServer(t, serverConfig{OpenURL: func(u string) error {
		mu.Lock()
		defer mu.Unlock()
		pages = append(pages, u)
		return nil
	}})
	start := func(id string) {
		ask(t, s, http.MethodPost, "/api/app/accounts/connect", `{"id":"`+id+`","how":"login"}`)
	}

	start("copilot")
	if now := login(t, s, "browser"); now.Code != "AB12-CD34" || now.ID != "copilot" {
		t.Errorf("the sign-in is %+v", now)
	}
	if rec := ask(t, s, http.MethodGet, "/api/app/accounts/connect", ""); strings.Contains(rec.Body.String(), "sign.in") {
		t.Errorf("the page's address is in %s", rec.Body)
	}
	if rec := ask(t, s, http.MethodPost, "/api/app/accounts/page", ""); rec.Code != http.StatusNoContent {
		t.Errorf("the page again: %d %s", rec.Code, rec.Body)
	}
	f.set("complete", "")
	login(t, s, "done")
	if a := accountNow(t, s, "copilot"); !slices.Equal(a.Using, []string{"plan"}) {
		t.Errorf("Copilot is %+v", a)
	}

	f.set("failed", "no seat")
	start("openai") // an opencode without the newest sign-in has the older one
	if now := login(t, s, "failed"); !strings.Contains(now.Error, "no seat") {
		t.Errorf("a refused sign-in says %q", now.Error)
	}
	mu.Lock()
	if !slices.Equal(pages, []string{"https://sign.in/device", "https://sign.in/device", "https://sign.in/chatgpt-browser"}) {
		t.Errorf("the pages opened were %q", pages)
	}
	mu.Unlock()

	f.set("pending", "")
	start("openai")
	login(t, s, "browser")
	ask(t, s, http.MethodDelete, "/api/app/accounts/connect", "")
	for end := time.Now().Add(5 * time.Second); !f.called("DELETE /api/integration/openai/connect/oauth/con_1"); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("opencode still waits for a sign-in that was dropped")
		}
	}
	if now := s.accounts.get(); now.State != "idle" {
		t.Errorf("after a cancel it is %+v", now)
	}
}

func TestAccountClaude(t *testing.T) {
	var mu sync.Mutex
	there, signedIn, refused, logins := false, false, true, 0
	lock := func(f func()) { mu.Lock(); defer mu.Unlock(); f() }
	s, f, _ := accountServer(t, serverConfig{
		Has: func(context.Context, string) bool { mu.Lock(); defer mu.Unlock(); return there },
		Run: func(_ context.Context, _, name string, args ...string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			if name+" "+strings.Join(args, " ") != "claude auth status" {
				t.Errorf("ran %s %q", name, args)
			}
			if !signedIn {
				return `{"loggedIn": false}`, errors.New("exit status 1")
			}
			return `{"loggedIn": true}`, nil
		},
		Follow: func(_ context.Context, line func(string), name string, args ...string) error {
			if name+" "+strings.Join(args, " ") != "claude auth login --claudeai" {
				t.Errorf("ran %s %q", name, args)
			}
			line("If the browser didn't open, visit:")
			line("https://claude.ai/oauth/authorize?x")
			mu.Lock()
			defer mu.Unlock()
			logins++
			if refused {
				line("Login failed")
				return errors.New("exit status 1")
			}
			signedIn = true
			return nil
		},
	})
	start := func() { ask(t, s, http.MethodPost, "/api/app/accounts/connect", `{"id":"claude","how":"login"}`) }

	if a := accountNow(t, s, "claude"); a.Needs != "claude" {
		t.Errorf("without Claude Code it is %+v", a)
	}
	start()
	if now := login(t, s, "failed"); !strings.Contains(now.Error, "install Claude Code") {
		t.Errorf("without Claude Code it says %q", now.Error)
	}
	lock(func() { there = true })
	start()
	if now := login(t, s, "failed"); now.Error != "Login failed" {
		t.Errorf("a refused sign-in says %q", now.Error)
	}
	if len(f.connected[claudeAgent]) != 0 {
		t.Error("opencode was told to use a Claude Code without a sign-in")
	}
	lock(func() { refused = false })
	start()
	login(t, s, "done")
	start() // connecting again changes nothing
	login(t, s, "done")
	if n := len(f.connected[claudeAgent]); n != 1 || logins != 2 {
		t.Errorf("%d connections after %d sign-ins, want 1 and 2", n, logins)
	}
}

func TestAccountClaudeInstalls(t *testing.T) {
	var mu sync.Mutex
	there, installs, fail := false, 0, errors.New("no space left")
	atInstall, goOn := make(chan struct{}), make(chan struct{})
	s, f, _ := accountServer(t, serverConfig{
		Has: func(context.Context, string) bool { mu.Lock(); defer mu.Unlock(); return there },
		Install: func(ctx context.Context, name string, progress func(done, total int64)) error {
			if name != "claude" {
				t.Errorf("installed %q", name)
			}
			progress(5, 10)
			atInstall <- struct{}{}
			select {
			case <-goOn:
			case <-ctx.Done():
				return ctx.Err()
			}
			mu.Lock()
			defer mu.Unlock()
			installs++
			there = fail == nil
			return fail
		},
		Run: func(context.Context, string, string, ...string) (string, error) {
			return `{"loggedIn": true}`, nil
		},
	})
	start := func() {
		ask(t, s, http.MethodPost, "/api/app/accounts/connect", `{"id":"claude","how":"login"}`)
		<-atInstall
		if now := s.accounts.get(); now.State != "installing" || now.Done != 5 || now.Total != 10 {
			t.Errorf("during the install it is %+v", now)
		}
	}

	start()
	goOn <- struct{}{}
	if now := login(t, s, "failed"); now.Error != "no space left" {
		t.Errorf("a failed install says %q", now.Error)
	}
	start()
	ask(t, s, http.MethodDelete, "/api/app/accounts/connect", "") // the install ends with it
	if now := s.accounts.get(); now.State != "idle" {
		t.Errorf("after a cancel it is %+v", now)
	}
	mu.Lock()
	fail = nil
	mu.Unlock()
	start()
	goOn <- struct{}{}
	login(t, s, "done")
	if len(f.connected[claudeAgent]) != 1 || installs != 2 {
		t.Errorf("%v after %d installs", f.connected, installs)
	}
}

func TestAccountsWithoutOpencode(t *testing.T) {
	s := testServer(t, serverConfig{Session: "s"})
	if rec := ask(t, s, http.MethodGet, "/api/app/accounts", ""); rec.Code != http.StatusBadGateway {
		t.Errorf("without opencode: %d %s", rec.Code, rec.Body)
	}
}
