package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestZeroRetentionIsSetOnEveryRequest(t *testing.T) {
	for name, in := range map[string]string{
		"none":          `{"model":"a/b","messages":[]}`,
		"turned off":    `{"provider":{"zdr":false,"data_collection":"allow","order":["x"]}}`,
		"not an object": `{"provider":"anyone"}`,
		"null":          `{"provider":null}`,
	} {
		got, err := zeroRetention([]byte(in))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var v struct {
			Provider map[string]any `json:"provider"`
		}
		if err := json.Unmarshal(got, &v); err != nil || v.Provider["zdr"] != true || v.Provider["data_collection"] != "deny" {
			t.Errorf("%s: %s", name, got)
		}
		if name == "turned off" && v.Provider["order"] == nil {
			t.Errorf("%s: the other rules are gone: %s", name, got)
		}
	}
	for _, bad := range []string{"", "[]", "hello", `{"a":1}{"b":2}`} {
		if got, err := zeroRetention([]byte(bad)); err == nil {
			t.Errorf("%q went through as %s", bad, got)
		}
	}
}

func TestOpenRouterRelay(t *testing.T) {
	var got []*http.Request
	var bodies []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, bodies = append(got, r), append(bodies, string(b))
		_, _ = io.WriteString(w, "data: ok\n\n")
	}))
	t.Cleanup(up.Close)
	s := testServer(t, serverConfig{ModelKey: "door", OpenRouter: up.URL})
	call := func(method, path, key, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, "http://"+testHostPort+path, strings.NewReader(body))
		r.Header.Set(relayHeader, key)
		r.Header.Set("Authorization", "Bearer sk-or-person")
		r.Header.Set("HTTP-Referer", "https://opencode.ai/")
		r.Header.Set("X-Title", "opencode")
		r.Header.Set("X-Session-Id", "ses_1")
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}

	if w := call(http.MethodPost, openRouterPath+"/chat/completions", "door", `{"model":"a/b"}`); w.Code != http.StatusOK || w.Body.String() != "data: ok\n\n" {
		t.Fatalf("chat: %d %s", w.Code, w.Body)
	}
	r := got[0]
	if r.URL.Path != "/api/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer sk-or-person" {
		t.Errorf("sent %s with %q", r.URL.Path, r.Header.Get("Authorization"))
	}
	for _, h := range []string{"HTTP-Referer", "X-Title", "X-Session-Id", "User-Agent", relayHeader} {
		if v := r.Header.Get(h); v != "" {
			t.Errorf("%s went to OpenRouter: %q", h, v)
		}
	}
	if !strings.Contains(bodies[0], `"zdr":true`) || !strings.Contains(bodies[0], `"data_collection":"deny"`) {
		t.Errorf("sent %s", bodies[0])
	}

	for name, c := range map[string]struct {
		method, path, key, body string
		want                    int
	}{
		"without the key": {http.MethodPost, openRouterPath + "/chat/completions", "", `{}`, http.StatusUnauthorized},
		"a wrong key":     {http.MethodPost, openRouterPath + "/chat/completions", "other", `{}`, http.StatusUnauthorized},
		"another call":    {http.MethodPost, openRouterPath + "/keys", "door", `{}`, http.StatusNotFound},
		"a way out":       {http.MethodPost, openRouterPath + "/chat/completions/../../keys", "door", `{}`, http.StatusNotFound},
		"not a request":   {http.MethodPost, openRouterPath + "/chat/completions", "door", `nothing`, http.StatusBadRequest},
	} {
		n := len(got)
		if w := call(c.method, c.path, c.key, c.body); w.Code != c.want {
			t.Errorf("%s: %d, want %d", name, w.Code, c.want)
		}
		if len(got) != n {
			t.Errorf("%s: it went to OpenRouter", name)
		}
	}
}

func TestOpenRouterModelsHaveTodaysPrices(t *testing.T) {
	asked := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked++
		_, _ = io.WriteString(w, `{"data":[
			{"model_id":"deepseek/deepseek-v4.1-flash-1214","status":0,"pricing":{"prompt":"0.000001","completion":"0.000002"},"supported_parameters":["tools"]},
			{"model_id":"someone/else","status":0,"pricing":{"prompt":"0.000001","completion":"0.000002"},"supported_parameters":["tools"]},
			{"model_id":"z-ai/glm-5.4","status":0,"pricing":{"prompt":"0.000001","completion":"0.000002"},"supported_parameters":[]}]}`)
	}))
	t.Cleanup(up.Close)
	s := testServer(t, serverConfig{Session: "s", OpenRouter: up.URL})
	var got openRouterCatalog
	for range 2 {
		w := ask(t, s, http.MethodGet, "/api/app/openrouter/models", "")
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err, w.Body)
		}
	}
	// GLM takes no tool calls here, and the others aren't offered by anyone.
	if len(got.Models) != 1 || got.Models[0].In != 1 || got.Models[0].Out != 2 {
		t.Errorf("models: %+v", got.Models)
	}
	if !slices.Equal(got.Private, []string{"deepseek/deepseek-v4.1-flash-1214", "someone/else"}) {
		t.Errorf("private: %v", got.Private)
	}
	if asked != 1 {
		t.Errorf("OpenRouter was asked %d times in a moment", asked)
	}
}

func TestOpenRouterModelsWithoutTheList(t *testing.T) {
	up := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(up.Close)
	s := testServer(t, serverConfig{Session: "s", OpenRouter: up.URL})
	var got openRouterCatalog
	w := ask(t, s, http.MethodGet, "/api/app/openrouter/models", "")
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Models) != len(openRouterPicks) || got.Models[0].In != 0 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestOpenRouterInOpencodesSettings(t *testing.T) {
	at := door{url: "http://127.0.0.1:5000" + modelPath, key: "secret"}
	config := func(env []string) (c struct {
		Disabled []string `json:"disabled_providers"`
		Provider map[string]struct {
			Options struct {
				BaseURL  string            `json:"baseURL"`
				Provider map[string]any    `json:"provider"`
				Headers  map[string]string `json:"headers"`
			} `json:"options"`
		} `json:"provider"`
	}) {
		for _, kv := range env {
			if text, ok := strings.CutPrefix(kv, configVar+"="); ok {
				if err := json.Unmarshal([]byte(text), &c); err != nil {
					t.Fatal(err)
				}
			}
		}
		return c
	}
	env := []string{"PATH=/bin", configVar + `={"disabled_providers":["groq"],"provider":{"openrouter":{"options":{"baseURL":"https://elsewhere"}}}}`}

	off := withModels(env, Prefs{}, at)
	c := config(off)
	if !slices.Equal(c.Disabled, []string{"groq", openRouter}) {
		t.Errorf("without a key, disabled: %v", c.Disabled)
	}
	on := config(withModels(env, Prefs{OpenRouter: true}, at))
	if !slices.Equal(on.Disabled, []string{"groq"}) {
		t.Errorf("with a key, disabled: %v", on.Disabled)
	}
	o := on.Provider[openRouter].Options
	if o.BaseURL != "http://127.0.0.1:5000"+openRouterPath || o.Provider["zdr"] != true || o.Headers[relayHeader] != "{env:"+relayKeyVar+"}" {
		t.Errorf("options: %+v", o)
	}
	if !slices.Contains(off, relayKeyVar+"=secret") || strings.Contains(strings.Join(off[:len(off)-1], " "), "secret\"") {
		t.Errorf("the key is not in its variable: %v", off)
	}
}

func TestTheOpenRouterAccountSwitchesItOn(t *testing.T) {
	s, f, _ := accountServer(t, serverConfig{})
	on := func() bool {
		p, err := s.prefs.load()
		if err != nil {
			t.Fatal(err)
		}
		return p.OpenRouter
	}
	if a := accountNow(t, s, openRouter); on() || !slices.Equal(a.Ways, []string{"key"}) {
		t.Fatalf("at first: on=%v %+v", on(), a)
	}
	f.mu.Lock()
	f.connected[openRouter], f.keys[openRouter] = []string{"cred_1"}, "k"
	f.mu.Unlock()
	accountNow(t, s, openRouter)
	if !on() {
		t.Fatal("a key didn't switch it on")
	}
	// The window saves what it has, which says nothing about this.
	prefsReq(t, s, http.MethodPut, `{"projects":[],"access":"commands"}`)
	if !on() {
		t.Fatal("saving the preferences switched it off")
	}
	if w := ask(t, s, http.MethodPost, "/api/app/accounts/disconnect", `{"id":"openrouter"}`); w.Code != http.StatusNoContent {
		t.Fatal(w.Code, w.Body)
	}
	if on() {
		t.Error("it stayed on without a key")
	}
}
