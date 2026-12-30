package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

func decodeJSON(t *testing.T, s string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), v); err != nil {
		t.Fatalf("decode %q: %v", s, err)
	}
}

const testHostPort = "127.0.0.1:8080"

// fakeGPU is the GPU of the tests: it counts its calls and records whether
// the context a call got was cancelled while the call ran, which must not
// happen: the calls get a context that outlives the request.
type fakeGPU struct {
	mu sync.Mutex

	statusCalls int
	startCalls  int
	stopCalls   int

	status         GPUStatus
	statusCtxClean bool // the last Status call's context was not cancelled
	startCtxClean  bool
	stopCtxClean   bool
	keepCalls      int

	startErr error
	stopErr  error

	// release, when set, holds Status and Start until it is closed.
	release chan struct{}
}

func (f *fakeGPU) Status(ctx context.Context) GPUStatus {
	f.mu.Lock()
	f.statusCalls++
	f.mu.Unlock()
	if f.release != nil {
		<-f.release
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statusCtxClean = ctx.Err() == nil
	return f.status
}

func (f *fakeGPU) Start(ctx context.Context) error {
	f.mu.Lock()
	f.startCalls++
	f.mu.Unlock()
	if f.release != nil {
		<-f.release
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startCtxClean = ctx.Err() == nil
	return f.startErr
}

func (f *fakeGPU) Keep(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keepCalls++
	return f.stopErr
}

func (f *fakeGPU) Stop(ctx context.Context) error {
	f.mu.Lock()
	f.stopCalls++
	f.mu.Unlock()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCtxClean = ctx.Err() == nil
	return f.stopErr
}

// testServer builds the handler with a fake opencode URL left as the test
// wants and an interface of its own: nothing here depends on the files in
// internal/app/ui.
func testServer(t *testing.T, cfg serverConfig) *server {
	t.Helper()
	if cfg.HostPort == "" {
		cfg.HostPort = testHostPort
	}
	if cfg.Key == "" {
		cfg.Key = "testkey"
	}
	if cfg.Session == "" {
		cfg.Session = "testsess"
	}
	if cfg.PrefsDir == "" {
		cfg.PrefsDir = t.TempDir()
	}
	if cfg.GPU == nil {
		cfg.GPU = &fakeGPU{}
	}
	if cfg.UI == nil {
		cfg.UI = fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>app</html>")}}
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return newServer(cfg)
}

func doReq(t *testing.T, s http.Handler, method, target, host string, hdr map[string]string, body io.Reader) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(context.Background(), method, target, body)
	r.Host = host
	if host == "" {
		r.Host = testHostPort
	}
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func cookieFor(port string) string {
	return "vramless_app_" + port + "=testsess"
}

func TestServerRefusesAnotherHost(t *testing.T) {
	s := testServer(t, serverConfig{})
	w := doReq(t, s, "GET", "http://evil.example/", "evil.example", nil, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("another Host answered %d, want 403", w.Code)
	}
	// The security headers are on every answer, refusals included.
	for key, want := range map[string]string{
		"Content-Security-Policy": "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
		"Cache-Control":           "no-store",
	} {
		if got := w.Header().Get(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestServerRefusesAnotherOrigin(t *testing.T) {
	s := testServer(t, serverConfig{})
	hdr := map[string]string{"Cookie": cookieFor("8080"), "Origin": "http://evil.example"}
	w := doReq(t, s, "GET", "http://"+testHostPort+"/api/app/info", "", hdr, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("another Origin answered %d, want 403", w.Code)
	}
	// The app's own Origin passes.
	hdr["Origin"] = "http://" + testHostPort
	w = doReq(t, s, "GET", "http://"+testHostPort+"/api/app/info", "", hdr, nil)
	if w.Code != http.StatusOK {
		t.Errorf("the app's own Origin answered %d, want 200", w.Code)
	}
}

func TestServerRefusesCrossSiteStateChanges(t *testing.T) {
	s := testServer(t, serverConfig{})

	// A state change from a cross-site page is refused.
	hdr := map[string]string{"Cookie": cookieFor("8080"), "Sec-Fetch-Site": "cross-site"}
	w := doReq(t, s, "POST", "http://"+testHostPort+"/api/app/gpu/start", "", hdr, nil)
	if w.Code != http.StatusForbidden {
		t.Errorf("Sec-Fetch-Site: cross-site answered %d, want 403", w.Code)
	}
	// same-origin and absent both pass.
	for _, site := range []string{"same-origin", "absent"} {
		hdr := map[string]string{"Cookie": cookieFor("8080")}
		if site != "absent" {
			hdr["Sec-Fetch-Site"] = site
		}
		w := doReq(t, s, "POST", "http://"+testHostPort+"/api/app/gpu/start", "", hdr, nil)
		if w.Code != http.StatusAccepted {
			t.Errorf("Sec-Fetch-Site %q answered %d, want 202", site, w.Code)
		}
	}
	// GET needs no Sec-Fetch-Site check.
	w = doReq(t, s, "GET", "http://"+testHostPort+"/api/app/gpu", "", map[string]string{"Cookie": cookieFor("8080"), "Sec-Fetch-Site": "cross-site"}, nil)
	if w.Code != http.StatusOK {
		t.Errorf("a GET with Sec-Fetch-Site: cross-site answered %d, want 200", w.Code)
	}
}

func TestServerKeyAndCookie(t *testing.T) {
	s := testServer(t, serverConfig{})

	// A wrong key is 401, even with the cookie already there.
	hdr := map[string]string{"Cookie": cookieFor("8080")}
	w := doReq(t, s, "GET", "http://"+testHostPort+"/?key=wrong", "", hdr, nil)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("a wrong key answered %d, want 401", w.Code)
	}

	// The right key sets the cookie and answers 303 to /.
	w = doReq(t, s, "GET", "http://"+testHostPort+"/?key=testkey", "", nil, nil)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("the right key answered %d, want 303", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/" {
		t.Errorf("Location = %q, want /", loc)
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies, want 1", len(cookies))
	}
	c := cookies[0]
	if c.Name != "vramless_app_8080" {
		t.Errorf("cookie name = %q", c.Name)
	}
	if c.Value != "testsess" {
		t.Errorf("cookie value = %q", c.Value)
	}
	if !c.HttpOnly {
		t.Error("the cookie is not HttpOnly")
	}
	if c.SameSite != http.SameSiteStrictMode {
		t.Errorf("cookie SameSite = %v, want Strict", c.SameSite)
	}
	if c.Path != "/" {
		t.Errorf("cookie Path = %q", c.Path)
	}

	// Without the cookie, everything else is 401 with a short plain text.
	w = doReq(t, s, "GET", "http://"+testHostPort+"/api/app/info", "", nil, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("no cookie answered %d, want 401", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q, want a plain text", ct)
	}
	if len(w.Body.String()) > 40 {
		t.Errorf("the 401 is not short: %q", w.Body.String())
	}
	// A wrong cookie value is refused too, in constant time.
	w = doReq(t, s, "GET", "http://"+testHostPort+"/api/app/info", "", map[string]string{"Cookie": "vramless_app_8080=nope"}, nil)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("a wrong cookie answered %d, want 401", w.Code)
	}

	// With the cookie, the request works.
	w = doReq(t, s, "GET", "http://"+testHostPort+"/api/app/info", "", map[string]string{"Cookie": cookieFor("8080")}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("the cookie answered %d, want 200", w.Code)
	}
}

func TestServerRoutes(t *testing.T) {
	s := testServer(t, serverConfig{Version: "v1.2.3", Opencode: &keeper{status: Program{Version: "2.5.1"}}})
	hdr := map[string]string{"Cookie": cookieFor("8080")}

	// The interface's files, from the embedded (here: mapped) FS.
	w := doReq(t, s, "GET", "http://"+testHostPort+"/", "", hdr, nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "app") {
		t.Errorf("GET / answered %d %q", w.Code, w.Body.String())
	}

	// /api/app/info.
	w = doReq(t, s, "GET", "http://"+testHostPort+"/api/app/info", "", hdr, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("info answered %d", w.Code)
	}
	var info map[string]any
	decodeJSON(t, w.Body.String(), &info)
	if info["version"] != "v1.2.3" || info["opencode"] != "2.5.1" {
		t.Errorf("info = %v", info)
	}

	// The GPU status.
	w = doReq(t, s, "GET", "http://"+testHostPort+"/api/app/gpu", "", hdr, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("gpu answered %d", w.Code)
	}

	// Unknown paths are 404.
	w = doReq(t, s, "GET", "http://"+testHostPort+"/nope", "", hdr, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("unknown path answered %d, want 404", w.Code)
	}

	// A method the route does not take is 405.
	w = doReq(t, s, "DELETE", "http://"+testHostPort+"/api/app/info", "", hdr, nil)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("DELETE info answered %d, want 405", w.Code)
	}
}

func TestServerGPUCopy(t *testing.T) {
	gpu := &fakeGPU{status: GPUStatus{State: "ready", Model: "qwen4-35b"}}
	s := testServer(t, serverConfig{GPU: gpu})
	hdr := map[string]string{"Cookie": cookieFor("8080")}

	// Two GETs make one Status call: the copy is at most 10 s old.
	for i := 0; i < 2; i++ {
		w := doReq(t, s, "GET", "http://"+testHostPort+"/api/app/gpu", "", hdr, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("gpu answered %d", w.Code)
		}
	}
	gpu.mu.Lock()
	calls := gpu.statusCalls
	gpu.mu.Unlock()
	if calls != 1 {
		t.Errorf("%d GETs made %d Status calls, want 1", 2, calls)
	}

	// Start drops the copy: the next GET calls Status again.
	if w := doReq(t, s, "POST", "http://"+testHostPort+"/api/app/gpu/start", "", hdr, nil); w.Code != http.StatusAccepted {
		t.Fatalf("start answered %d, want 202", w.Code)
	}
	doReq(t, s, "GET", "http://"+testHostPort+"/api/app/gpu", "", hdr, nil)
	gpu.mu.Lock()
	calls = gpu.statusCalls
	gpu.mu.Unlock()
	if calls != 2 {
		t.Errorf("after Start the next GET made %d Status calls in total, want 2", calls)
	}
}

func TestServerGPUErrorIs409(t *testing.T) {
	gpu := &fakeGPU{startErr: errors.New("the stack is not deployed")}
	s := testServer(t, serverConfig{GPU: gpu})
	hdr := map[string]string{"Cookie": cookieFor("8080")}

	w := doReq(t, s, "POST", "http://"+testHostPort+"/api/app/gpu/start", "", hdr, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("a failing Start answered %d, want 409", w.Code)
	}
	var body map[string]string
	decodeJSON(t, w.Body.String(), &body)
	if body["error"] != "the stack is not deployed" {
		t.Errorf("409 body = %v", body)
	}

	// Stop too.
	gpu2 := &fakeGPU{stopErr: errors.New("busy")}
	s2 := testServer(t, serverConfig{GPU: gpu2})
	w = doReq(t, s2, "POST", "http://"+testHostPort+"/api/app/gpu/stop", "", hdr, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("a failing Stop answered %d, want 409", w.Code)
	}
	if w = doReq(t, s2, "POST", "http://"+testHostPort+"/api/app/gpu/keep", "", hdr, nil); w.Code != http.StatusConflict || gpu2.keepCalls != 1 {
		t.Fatalf("a failing Keep answered %d after %d calls, want 409 after 1", w.Code, gpu2.keepCalls)
	}
}

func TestServerGPUContextsOutliveTheRequest(t *testing.T) {
	release := make(chan struct{})
	gpu := &fakeGPU{release: release, status: GPUStatus{State: "ready"}}
	s := testServer(t, serverConfig{GPU: gpu})

	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://"+testHostPort+"/api/app/gpu", nil)
	r.Host = testHostPort
	r.AddCookie(&http.Cookie{Name: "vramless_app_8080", Value: "testsess"}) //nolint:gosec // G124: a cookie of a request
	done := make(chan struct{})
	go func() {
		defer close(done)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
	}()

	// The request ends while Status is still running: the call must not be
	// cancelled, it gets a context that is not the request's.
	cancel()
	time.Sleep(50 * time.Millisecond)
	close(release)
	<-done
	clean := func() bool {
		gpu.mu.Lock()
		defer gpu.mu.Unlock()
		return gpu.statusCtxClean
	}
	for end := time.Now().Add(5 * time.Second); !clean() && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond) // the call goes on without the request
	}

	gpu.mu.Lock()
	defer gpu.mu.Unlock()
	if !gpu.statusCtxClean {
		t.Error("the request's context was cancelled into the Status call")
	}
	if gpu.statusCalls != 1 {
		t.Errorf("Status was called %d times, want 1", gpu.statusCalls)
	}
}

func TestServerPrefsBodyLimit(t *testing.T) {
	s := testServer(t, serverConfig{})
	hdr := map[string]string{"Cookie": cookieFor("8080")}
	body := strings.NewReader(strings.Repeat("x", maxJSONBody+1))
	w := doReq(t, s, "PUT", "http://"+testHostPort+"/api/app/prefs", "", hdr, body)
	if w.Code != http.StatusBadRequest {
		t.Errorf("a body over 1 MiB answered %d, want 400", w.Code)
	}
}
