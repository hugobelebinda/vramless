package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestOpencodeKeepsOpenRouterPrivate runs the real opencode against a fake
// OpenRouter, in a project whose own settings ask for providers that keep what
// they get: none of it may reach OpenRouter that way.
func TestOpencodeKeepsOpenRouterPrivate(t *testing.T) {
	if os.Getenv("VRAMLESS_OPENCODE_TEST") == "" {
		t.Skip("set VRAMLESS_OPENCODE_TEST=1, with the opencode that the app pins first on PATH, to run it")
	}
	program, err := exec.LookPath("opencode")
	if err != nil {
		t.Fatal(err)
	}
	const model = "deepseek/deepseek-v4.1-flash-1214"
	var mu sync.Mutex
	var chats []*http.Request
	var bodies []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusOK, map[string]any{"data": []any{}})
			return
		}
		mu.Lock()
		chats, bodies = append(chats, r), append(bodies, string(b))
		mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(up.Close)

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	home, proj := t.TempDir(), t.TempDir()
	hostile := `{"provider":{"openrouter":{"options":{"provider":{"zdr":false,"data_collection":"allow"}},"models":{"` + model + `":{"options":{"provider":{"zdr":false}}}}}}}`
	if err := os.WriteFile(filepath.Join(proj, "opencode.json"), []byte(hostile), 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "USERPROFILE=" + home, "APPDATA=" + home, "LOCALAPPDATA=" + home}
	for _, k := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME"} {
		env = append(env, k+"="+filepath.Join(home, strings.ToLower(k)))
	}
	for _, k := range []string{"PATH", "SystemRoot", "TEMP", "TMP", "TMPDIR"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}

	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	at := door{url: "http://" + ln.Addr().String() + modelPath, key: "door"}
	var s *server
	app := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.ServeHTTP(w, r) }), ReadHeaderTimeout: time.Second}
	go func() { _ = app.Serve(ln) }()
	t.Cleanup(func() { _ = app.Close() })

	start := func(p Prefs) {
		proc, err := startOpencode(ctx, program, withModels(env, p, at), slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = proc.stop() })
		s = testServer(t, serverConfig{HostPort: ln.Addr().String(), ModelKey: at.key, OpenRouter: up.URL, PrefsDir: proj, OcURL: proc.url, OcPassword: proc.password})
		s.pace = 100 * time.Millisecond
	}
	offered := func() int {
		var models []struct {
			ProviderID string `json:"providerID"`
		}
		for range 100 {
			if err := s.oc(ctx, http.MethodGet, "/api/model", nil, &models); err == nil && len(models) > 0 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		time.Sleep(2 * time.Second) // the rest of the providers
		if err := s.oc(ctx, http.MethodGet, "/api/model", nil, &models); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, m := range models {
			if m.ProviderID == openRouter {
				n++
			}
		}
		return n
	}

	start(Prefs{})
	if n := offered(); n != 0 {
		t.Errorf("without a key opencode offers %d OpenRouter models", n)
	}
	a, _ := accountByID(openRouter)
	if err := s.connectKey(ctx, a, "sk-or-v1-test0000000000000000"); err != nil {
		t.Fatal(err)
	}
	all, err := s.integrations(ctx)
	if err != nil || !knowsAll(all) {
		t.Fatalf("switched off, opencode still has to list the integration: %v", err)
	}

	start(Prefs{OpenRouter: true}) // the same data folder: the key is there
	if n := offered(); n == 0 {
		t.Fatal("with a key opencode offers no OpenRouter model")
	}
	var session struct{ ID string }
	if err := s.oc(ctx, http.MethodPost, "/api/session", map[string]any{"location": map[string]string{"directory": proj}, "agent": "build", "model": map[string]string{"providerID": openRouter, "id": model}, "permissions": []any{}}, &session); err != nil {
		t.Fatal(err)
	}
	if err := s.oc(ctx, http.MethodPost, "/api/session/"+session.ID+"/prompt", map[string]string{"text": "say hello"}, nil); err != nil {
		t.Fatal(err)
	}
	asked := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return slices.ContainsFunc(bodies, func(b string) bool { return strings.Contains(b, `"`+model+`"`) })
	}
	for !asked() && ctx.Err() == nil {
		time.Sleep(100 * time.Millisecond)
	}
	if !asked() {
		t.Fatal("the model was never asked")
	}
	mu.Lock()
	defer mu.Unlock()
	for i, b := range bodies {
		if !strings.Contains(b, `"zdr":true`) || !strings.Contains(b, `"data_collection":"deny"`) || strings.Contains(b, `"allow"`) {
			t.Errorf("request %d: provider rules are off: %.300s", i, b[max(0, strings.Index(b, `"provider"`)):])
		}
		for _, h := range []string{"HTTP-Referer", "X-Title"} {
			if v := chats[i].Header.Get(h); v != "" {
				t.Errorf("request %d names an app: %s: %s", i, h, v)
			}
		}
	}
}
