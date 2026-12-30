package app

import (
	"context"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Every file index.html names is served, with a type a browser accepts under
// nosniff, and only with the cookie.
func TestInterfaceFilesAreServed(t *testing.T) {
	t.Parallel()
	ui, err := fs.Sub(uiAssets, "ui")
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(serverConfig{HostPort: "127.0.0.1:1234", Key: "k", Session: "s", OcURL: "http://127.0.0.1:1", PrefsDir: t.TempDir(), GPU: noopGPU{}, UI: ui})
	get := func(path string, cookie bool) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:1234"+path, nil)
		if cookie {
			r.AddCookie(&http.Cookie{Name: s.cookieName, Value: "s"}) //nolint:gosec // G124: a cookie of a request
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	page := get("/", true).Body.String()
	for _, name := range []string{"tokens.css", "app.css", "views.css", "ui.css", "icons.js", "api.js", "state.js", "app.js", "sidebar.js", "setup.js", "task.js", "github.js", "usage.js", "settings.js", "terminal.js", "computers.js", "main.js", "vendor/xterm/xterm.js", "vendor/xterm/addon-fit.js", "vendor/xterm/xterm.css", "logo.svg"} {
		if !strings.Contains(page, `"`+name+`"`) {
			t.Errorf("index.html doesn't load %s", name)
		}
		w := get("/"+name, true)
		if want := uiTypes[filepath.Ext(name)]; w.Code != http.StatusOK || w.Header().Get("Content-Type") != want {
			t.Errorf("%s: %d %q, want 200 %q", name, w.Code, w.Header().Get("Content-Type"), want)
		}
		if w := get("/"+name, false); w.Code != http.StatusUnauthorized {
			t.Errorf("%s without the cookie: %d", name, w.Code)
		}
	}
	if w := get("/api/other", true); w.Code != http.StatusNotFound {
		t.Errorf("/api/other: %d", w.Code)
	}
}

func TestAProjectThatIsGoneStaysSaved(t *testing.T) {
	t.Parallel()
	gone := filepath.Join(t.TempDir(), "gone")
	p := Prefs{Projects: []string{gone}, Access: accessAsk}
	if _, err := validatePrefs(p, nil); err == nil {
		t.Error("a folder that doesn't exist was added")
	}
	if _, err := validatePrefs(p, []string{gone}); err != nil {
		t.Errorf("a saved project that is gone blocks saving: %v", err)
	}
}

// slowGPU answers "off" only after a while, as AWS does.
type slowGPU struct{ noopGPU }

func (slowGPU) Status(context.Context) GPUStatus {
	time.Sleep(3 * time.Second)
	return GPUStatus{State: "off"}
}
func (slowGPU) Start(context.Context) error { return nil }

func TestAStatusFromBeforeAStartIsntKept(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		c := newGPUCache(slowGPU{})
		go c.get(t.Context())
		time.Sleep(time.Second)
		if err := c.start(t.Context()); err != nil {
			t.Fatal(err)
		}
		time.Sleep(5 * time.Second)
		c.mu.Lock()
		fresh := c.fresh
		c.mu.Unlock()
		if fresh {
			t.Error("the status from before the start is still served")
		}
	})
}

func TestNoTestFileShips(t *testing.T) {
	t.Parallel()
	files, err := os.ReadDir("ui")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.Contains(f.Name(), "test") {
			t.Errorf("ui/%s would ship in the binary", f.Name())
		}
	}
}

// The interface's own tests are JavaScript (uitest). CI's runners have Node.
func TestInterfaceState(t *testing.T) {
	t.Parallel()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node isn't installed")
	}
	if out, err := exec.CommandContext(t.Context(), node, "--test", "uitest/state.test.mjs").CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
}
