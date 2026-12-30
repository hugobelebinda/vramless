package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

func TestLocalServers(t *testing.T) {
	kinds := map[string]struct {
		files map[string]string
		want  []LocalModel
	}{
		"llama.cpp": {map[string]string{"/v1/models": `{"data":[{"id":"/models/Qwen4-35B.gguf","meta":{"n_ctx_train":262144}}]}`, "/props": `{"default_generation_settings":{"n_ctx":65536},"modalities":{"vision":true}}`},
			[]LocalModel{{ID: "/models/Qwen4-35B.gguf", Name: "Qwen4-35B", Context: 65536, Images: true}}},
		"vLLM": {map[string]string{"/v1/models": `{"data":[{"id":"Qwen/Qwen4","max_model_len":131072}]}`},
			[]LocalModel{{ID: "Qwen/Qwen4", Name: "Qwen4", Context: 131072}}},
		"Ollama": {map[string]string{"/v1/models": `{"data":[{"id":"qwen4:35b"},{"id":"nomic-embed-text"}]}`},
			[]LocalModel{{ID: "qwen4:35b", Name: "qwen4:35b", Context: defaultContext}}},
		"empty":    {map[string]string{"/v1/models": `{"data":[]}`}, nil},
		"not one":  {map[string]string{"/v1/models": `<html>`}, nil},
		"other":    {map[string]string{}, nil},
		"no props": {map[string]string{"/v1/models": `{"data":[{"id":"m","meta":{"n_ctx_train":262144}}]}`}, []LocalModel{{ID: "m", Name: "m", Context: defaultContext}}},
	}
	old := localPorts
	t.Cleanup(func() { localPorts = old })
	localPorts = nil
	s := testServer(t, serverConfig{Session: "s"})
	for name, k := range kinds {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if text, ok := k.files[r.URL.Path]; ok {
				_, _ = w.Write([]byte(text))
				return
			}
			http.NotFound(w, r)
		}))
		t.Cleanup(srv.Close)
		u, _ := url.Parse(srv.URL)
		localPorts = append(localPorts, u.Port())
		rec := ask(t, s, http.MethodGet, "/api/app/local?url="+url.QueryEscape(u.Host), "")
		if k.want == nil {
			if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "server") {
				t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
			}
			continue
		}
		var got []Local
		decodeJSON(t, rec.Body.String(), &got)
		if len(got) != 1 || got[0].URL != srv.URL+"/v1" || !slices.Equal(got[0].Models, k.want) {
			t.Errorf("%s: %s", name, rec.Body)
		}
	}
	var found []Local
	decodeJSON(t, ask(t, s, http.MethodGet, "/api/app/local", "").Body.String(), &found)
	if len(found) != 4 {
		t.Errorf("found %d servers on the usual ports, want 4: %+v", len(found), found)
	}
}

func TestLocalURL(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:8080": "http://127.0.0.1:8080/v1", "http://box:1234/v1/": "http://box:1234/v1", "https://box/v1/models": "https://box/v1",
		"box:1/api/v3": "http://box:1/api/v3", "": "", "ftp://box": "", "http://me:pw@box/v1": "", "http://box/v1?key=1": "",
	} {
		if got, err := localURL(in); got != want || (err == nil) != (want != "") {
			t.Errorf("localURL(%q) = %q, %v, want %q", in, got, err, want)
		}
	}
}

func TestWithModels(t *testing.T) {
	local := &Local{URL: "http://127.0.0.1:8080/v1", Models: []LocalModel{{ID: "qwen4", Name: "Qwen4", Context: 65536, Images: true}}}
	env := []string{"PATH=/bin", configVar + `={"model":"vramless/x","agent":{"plan":{"model":"vramless/ergo"}},"provider":{"mine":{}}}`}
	if got := withModels(env, Prefs{}); !slices.Equal(got, env) {
		t.Errorf("without a choice the environment changed: %q", got)
	}
	p := Prefs{Local: local, Helper: &ModelRef{ProviderID: localProvider, ID: "qwen4"}}
	got := withModels(env, p)
	if again := withModels(env, p); !slices.Equal(got, again) {
		t.Error("the same choice makes another environment, and opencode would start again")
	}
	var v struct {
		Model    string
		Provider map[string]struct {
			Options struct{ BaseURL string }
			Models  map[string]struct {
				Limit      struct{ Context, Output int }
				Modalities struct{ Input []string }
			}
		}
		Agent map[string]struct{ Mode, Model, Description string }
	}
	if len(got) != 2 || got[0] != "PATH=/bin" {
		t.Fatalf("the environment is %q", got)
	}
	if err := json.Unmarshal([]byte(strings.TrimPrefix(got[1], configVar+"=")), &v); err != nil {
		t.Fatal(err)
	}
	m := v.Provider[localProvider].Models["qwen4"]
	if v.Provider[localProvider].Options.BaseURL != local.URL || m.Limit.Context != 65536 || m.Limit.Output != 16384 || !slices.Equal(m.Modalities.Input, []string{"text", "image"}) {
		t.Errorf("the local server is %+v", v.Provider[localProvider])
	}
	if h := v.Agent["helper"]; h.Mode != "subagent" || h.Model != "vramless-local/qwen4" || h.Description == "" {
		t.Errorf("the helper is %+v", h)
	}
	if _, ok := v.Provider["mine"]; !ok || v.Model != "vramless/x" || v.Agent["plan"].Model != "vramless/ergo" {
		t.Errorf("what was there is lost: %+v", v)
	}
	broken := []string{configVar + "=// theirs"}
	if got := withModels(broken, p); !slices.Equal(got, broken) {
		t.Errorf("the person's own settings were replaced: %q", got)
	}
}

func TestPrefsKeepTheModels(t *testing.T) {
	s := testServer(t, serverConfig{PrefsDir: t.TempDir()})
	base := `{"projects":[],"access":"commands","effort":"medium",`
	good := base + `"helper":{"providerID":"claude-agent","id":"haiku"},"local":{"url":"http://127.0.0.1:8080/v1","models":[{"id":"q","name":"Q","context":65536}]}}`
	if rec := prefsReq(t, s, http.MethodPut, good); rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	p, err := s.prefs.load()
	if err != nil || p.Helper == nil || p.Helper.ID != "haiku" || p.Local == nil || p.Local.Models[0].Context != 65536 {
		t.Errorf("saved %+v, %v", p, err)
	}
	for _, bad := range []string{`"local":{"url":"nowhere at all","models":[{"id":"q","context":65536}]}}`, `"local":{"url":"http://a/v1","models":[]}}`,
		`"local":{"url":"http://a/v1","models":[{"id":"q","context":10}]}}`, `"helper":{"providerID":"x"}}`} {
		if rec := prefsReq(t, s, http.MethodPut, base+bad); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, rec.Code)
		}
	}
	other := p
	other.Helper = nil
	if !sameModels(p, p) || sameModels(p, other) || sameModels(p, Prefs{Helper: p.Helper}) || sameModels(Prefs{}, Prefs{NoGPU: true}) {
		t.Error("sameModels doesn't see what changed")
	}
}
