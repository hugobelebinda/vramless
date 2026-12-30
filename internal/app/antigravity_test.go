package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/momoElbn/vramless/internal/antigravity"
)

// startAgy is a pretend agy, for antigravity.Options.Start: it has one model,
// asks before each answer whether it may run "ls", and says "Hello.".
func startAgy(version *string) func() (io.ReadWriteCloser, error) {
	return func() (io.ReadWriteCloser, error) {
		fromApp, in := io.Pipe()
		out, toApp := io.Pipe()
		go func() {
			defer toApp.Close()
			sc := bufio.NewScanner(fromApp)
			prompt := ""
			for sc.Scan() {
				var m struct {
					ID     json.RawMessage
					Method string
				}
				_ = json.Unmarshal(sc.Bytes(), &m)
				result := `{}`
				switch m.Method {
				case "initialize":
					result = `{"agentInfo":{"version":"` + *version + `"}}`
				case "session/new", "session/set_config_option":
					result = `{"sessionId":"s1","configOptions":[{"id":"model","options":[{"value":"gemini","name":"Gemini"}]}]}`
				case "session/prompt":
					prompt = string(m.ID)
					fmt.Fprintln(toApp, `{"jsonrpc":"2.0","id":"q","method":"session/request_permission","params":{"sessionId":"s1","toolCall":{"toolCallId":"c1","title":"Run command?","kind":"execute","rawInput":{"CommandLine":"ls"}},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}}`)
					continue
				case "": // the permission's answer
					fmt.Fprintln(toApp, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Hello."}}}}`)
					m.ID, result = json.RawMessage(prompt), `{"stopReason":"end_turn"}`
				}
				if len(m.ID) > 0 {
					fmt.Fprintf(toApp, `{"jsonrpc":"2.0","id":%s,"result":%s}`+"\n", m.ID, result)
				}
			}
		}()
		return struct {
			io.Reader
			io.WriteCloser
		}{out, in}, nil
	}
}

func agyIn(t *testing.T, dir string) *antigravity.Agent {
	t.Helper()
	version := "1.6.6"
	a := antigravity.New(antigravity.Options{Dir: filepath.Join(dir, "antigravity"), Start: startAgy(&version)})
	t.Cleanup(a.Close)
	return a
}

func TestAccountAntigravity(t *testing.T) {
	var mu sync.Mutex
	there, signedIn, refused := false, false, true
	version, ran := "1.6.0", []string{}
	dir := t.TempDir()
	agent := antigravity.New(antigravity.Options{Dir: filepath.Join(dir, "antigravity"), Start: startAgy(&version)})
	t.Cleanup(agent.Close)
	const page = "https://accounts.google.com/o/oauth2/auth?state=a-secret-state"
	var s *server
	var log *bytes.Buffer
	s, _, log = accountServer(t, serverConfig{
		PrefsDir: dir, Agy: agent,
		Has: func(_ context.Context, name string) bool { mu.Lock(); defer mu.Unlock(); return there && name == "agy" },
		Install: func(_ context.Context, name string, progress func(done, total int64)) error {
			mu.Lock()
			defer mu.Unlock()
			progress(1, 2)
			there = true
			ran = append(ran, "install "+name)
			return nil
		},
		Run: func(_ context.Context, _, name string, args ...string) (string, error) {
			mu.Lock()
			defer mu.Unlock()
			call := name + " " + strings.Join(args, " ")
			ran = append(ran, call)
			switch call {
			case "agy login --status":
				if !signedIn {
					return "", errors.New("not signed in")
				}
			case "agy update":
				version = "1.6.6"
			default:
				t.Errorf("ran %s", call)
			}
			return "", nil
		},
		Follow: func(_ context.Context, line func(string), name string, args ...string) error {
			mu.Lock()
			defer mu.Unlock()
			ran = append(ran, name+" "+strings.Join(args, " "))
			line("Opening your browser to sign in with Google...")
			line("")
			line("  " + page)
			line("Waiting for sign-in to complete...")
			if now := s.accounts.get(); now.State != "browser" || now.page != page {
				t.Errorf("the sign-in is %+v", now)
			}
			if refused {
				line("Error: access denied")
				return errors.New("exit status 1")
			}
			signedIn = true
			return nil
		},
	})

	if a := accountNow(t, s, "google"); a.Needs != "antigravity" || !slices.Equal(a.Ways, []string{"login", "key"}) || len(a.Using) != 0 {
		t.Errorf("Google is %+v", a)
	}
	connect := func() { ask(t, s, http.MethodPost, "/api/app/accounts/connect", `{"id":"google","how":"login"}`) }
	connect()
	if now := login(t, s, "failed"); now.Error != "access denied" {
		t.Errorf("a refused sign-in says %q", now.Error)
	}
	if a := accountNow(t, s, "google"); a.Needs != "" || len(a.Using) != 0 {
		t.Errorf("after a refused sign-in Google is %+v", a)
	}
	mu.Lock()
	refused = false
	mu.Unlock()
	connect()
	login(t, s, "done")
	if a := accountNow(t, s, "google"); !slices.Equal(a.Using, []string{"plan"}) || !slices.Equal(a.Has, []string{"antigravity", "google"}) {
		t.Errorf("Google is %+v", a)
	}
	mu.Lock()
	if want := []string{"install agy", "agy login --status", "agy login", "agy login --status", "agy login --status", "agy login", "agy login --status", "agy update"}; !slices.Equal(ran, want) {
		t.Errorf("ran %q", ran)
	}
	mu.Unlock()
	if strings.Contains(log.String(), "a-secret-state") {
		t.Error("the sign-in's page is in the log")
	}
	if rec := ask(t, s, http.MethodPost, "/api/app/accounts/disconnect", `{"id":"google"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("disconnect: %d %s", rec.Code, rec.Body)
	}
	if a := accountNow(t, s, "google"); len(a.Using) != 0 || !signedIn {
		t.Errorf("Google is still connected: %+v", a)
	}
}

func TestAntigravityTasksAreBesideOpencodes(t *testing.T) {
	var mu sync.Mutex
	var got []string
	release := make(chan struct{})
	oc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r.Method+" "+r.URL.Path+" "+string(body))
		mu.Unlock()
		switch r.URL.Path {
		case "/api/event":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"type\":\"server.connected\"}\n\ndata: {\"type\":")
			_ = http.NewResponseController(w).Flush()
			<-release
			fmt.Fprint(w, "\"half\"}\n\n")
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		case "/api/session/active":
			fmt.Fprint(w, `{"data":{"ses_1":{"type":"running"}}}`)
		case "/api/session":
			fmt.Fprint(w, `{"data":[{"id":"ses_1"}],"cursor":{"next":"x"}}`)
		case "/api/model":
			fmt.Fprint(w, `{"data":[{"providerID":"opencode","id":"free"}],"location":{}}`)
		case "/api/permission/request":
			fmt.Fprint(w, `{"data":[]}`)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer oc.Close()
	dir, folder := t.TempDir(), t.TempDir()
	s := testServer(t, serverConfig{OcURL: oc.URL, OcPassword: "pw", Session: "s", PrefsDir: dir, Agy: agyIn(t, dir), Log: slog.New(slog.DiscardHandler)})
	if err := s.agy.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string) string {
		t.Helper()
		rec := ask(t, s, method, "/api/oc/"+path, body)
		if rec.Code >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return strings.TrimSpace(rec.Body.String())
	}

	// The events come through a real connection.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.serveOc(w, r) }))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/oc/event", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	events := bufio.NewScanner(resp.Body)
	next := func() map[string]any {
		t.Helper()
		for events.Scan() {
			if data, ok := strings.CutPrefix(events.Text(), "data: "); ok {
				var e map[string]any
				if err := json.Unmarshal([]byte(data), &e); err != nil {
					t.Fatalf("a broken event: %s", data)
				}
				return e
			}
		}
		t.Fatal("the events ended")
		return nil
	}
	if e := next(); e["type"] != "server.connected" {
		t.Fatalf("first %v", e)
	}

	where, _ := json.Marshal(folder)
	var made struct{ Data struct{ ID string } }
	decodeJSON(t, call(http.MethodPost, "session", `{"location":{"directory":`+string(where)+`},"agent":"build","model":{"providerID":"antigravity","id":"gemini"},"permissions":[]}`), &made)
	id := made.Data.ID
	if !antigravity.Mine(id) {
		t.Fatalf("the task is %q", id)
	}
	call(http.MethodPost, "session", `{"model":{"providerID":"opencode","id":"free"}}`)
	call(http.MethodPost, "session/"+id+"/synthetic", `{"text":"a note"}`)
	call(http.MethodPost, "session/"+id+"/prompt", `{"text":"Hi"}`)
	close(release) // opencode's own event was half written until now
	if e := next(); e["type"] != "half" {
		t.Errorf("Antigravity's events cut opencode's: %v", e)
	}
	var kinds []string
	request := ""
	for len(kinds) == 0 || kinds[len(kinds)-1] != "permission.asked" {
		e := next()
		kinds = append(kinds, e["type"].(string))
		if e["type"] == "permission.asked" {
			request = e["data"].(map[string]any)["id"].(string)
		}
	}
	if kinds[0] != "session.inbox.enqueued" {
		t.Errorf("the events: %q", kinds)
	}
	for path, want := range map[string][]string{
		"session?location[directory]=x&archived=false": {`"ses_1"`, id, `"next":"x"`},
		"session/active":     {`"ses_1"`, id},
		"permission/request": {request},
		"model":              {`"free"`, `"antigravity"`},
		"session/" + id:      {`"title":"Hi"`},
	} {
		body := call(http.MethodGet, path, "")
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s has no %s: %s", path, w, body)
			}
		}
	}
	for _, path := range []string{"session?location[directory]=x&archived=true", "session?project=p&archived=false"} {
		if body := call(http.MethodGet, path, ""); strings.Contains(body, id) {
			t.Errorf("%s has it: %s", path, body)
		}
	}
	call(http.MethodPost, "session/"+id+"/permission/"+request+"/reply", `{"decision":"once"}`)
	for next()["type"] != "session.execution.succeeded" {
	}
	if body := call(http.MethodGet, "session/"+id+"/message?limit=200&order=desc", ""); !strings.Contains(body, "Hello.") || strings.Index(body, "Hello.") > strings.Index(body, `"text":"Hi"`) {
		t.Errorf("the messages: %s", body)
	}

	call(http.MethodPost, "session/"+id+"/agent", `{"agent":"plan"}`)
	call(http.MethodPost, "session/"+id+"/model", `{"model":{"providerID":"antigravity","id":"gemini","variant":"high"}}`)
	call(http.MethodPost, "session/"+id+"/interrupt", ``)
	call(http.MethodPost, "session/ses_1/model", `{"model":{"providerID":"opencode","id":"free"}}`)
	for path, body := range map[string]string{
		"session/ses_1/model":             `{"model":{"providerID":"antigravity","id":"gemini"}}`,
		"session/" + id + "/model":        `{"model":{"providerID":"opencode","id":"free"}}`,
		"session/" + id + "/compact":      ``,
		"session/" + id + "/agent":        `{`,
		"session/agy_0/prompt":            `{"text":"a"}`,
		"session/" + id + "/revert/stage": `{}`,
	} {
		if rec := ask(t, s, http.MethodPost, "/api/oc/"+path, body); rec.Code < 400 || !strings.Contains(rec.Body.String(), "message") {
			t.Errorf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}
	call(http.MethodPatch, "session/"+id, `{"archived":true}`)
	if body := call(http.MethodGet, "session?location[directory]=x&archived=true", ""); !strings.Contains(body, id) {
		t.Errorf("settled, it isn't there: %s", body)
	}
	call(http.MethodDelete, "session/"+id, "")
	mu.Lock()
	defer mu.Unlock()
	for _, g := range got {
		if strings.Contains(g, "agy_") || strings.Contains(g, "antigravity") {
			t.Errorf("opencode was asked %s", g)
		}
	}
	if !slices.Contains(got, `POST /api/session {"model":{"providerID":"opencode","id":"free"}}`) || !slices.Contains(got, `POST /api/session/ses_1/model {"model":{"providerID":"opencode","id":"free"}}`) {
		t.Errorf("opencode's own weren't passed on whole: %q", got)
	}
}

func TestWeaveWaitsForTheEndOfAnEvent(t *testing.T) {
	rec := httptest.NewRecorder()
	v := &weave{ResponseWriter: rec, inside: true}
	v.event([]byte("early"))
	for _, p := range []string{"data: 1\n\n", "data: 2", "\n", "\n", ": beat\n\n"} {
		_, _ = v.Write([]byte(p))
		v.event([]byte("mine"))
	}
	const mine = "data: mine\n\n"
	want := "data: 1\n\ndata: early\n\n" + mine + "data: 2\n\n: beat\n\n" + mine + mine + mine + mine
	if got := rec.Body.String(); got != want {
		t.Errorf("wrote %q", got)
	}
}
