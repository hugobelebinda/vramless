package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// modelServer answers with files, by path; a path with a query only to that query.
func modelServer(t *testing.T, files map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if text, ok := files[r.URL.RequestURI()+string(body)]; ok {
			_, _ = w.Write([]byte(text))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func portOf(srv *httptest.Server) string {
	u, _ := url.Parse(srv.URL)
	return u.Port()
}

// onPorts makes these the ports that something listens on.
func onPorts(t *testing.T, ports ...string) {
	t.Helper()
	old := listening
	t.Cleanup(func() { listening = old })
	listening = func(context.Context) ([]string, error) { return ports, nil }
}

func TestLocalServers(t *testing.T) {
	kinds := map[string]struct {
		files map[string]string
		want  []LocalModel
	}{
		"llama.cpp": {map[string]string{"/v1/models": `{"data":[{"id":"/models/Qwen4-35B.gguf","meta":{"n_ctx_train":262144}}]}`, "/props": `{"default_generation_settings":{"n_ctx":65536},"modalities":{"vision":true}}`},
			[]LocalModel{{ID: "/models/Qwen4-35B.gguf", Name: "Qwen4-35B", Context: 65536, Images: true}}},
		"llama.cpp with several": {map[string]string{"/v1/models": `{"data":[{"id":"a","status":{"value":"unloaded"}},{"id":"b/c:Q4","status":{"value":"loaded"}}]}`, "/props": `{}`, "/props?model=b%2Fc%3AQ4": `{"default_generation_settings":{"n_ctx":98304}}`},
			[]LocalModel{{ID: "b/c:Q4", Name: "c:Q4", Context: 98304, ImagesGuess: true}, {ID: "a", Name: "a", Context: defaultContext, ContextGuess: true, ImagesGuess: true}}},
		"vLLM": {map[string]string{"/v1/models": `{"data":[{"id":"Qwen/Qwen4","max_model_len":131072}]}`},
			[]LocalModel{{ID: "Qwen/Qwen4", Name: "Qwen4", Context: 131072, ImagesGuess: true}}},
		"LM Studio": {map[string]string{"/v1/models": `{"data":[{"id":"gemma"},{"id":"qwen4"},{"id":"nomic"}]}`,
			"/api/v0/models": `{"data":[{"id":"gemma","type":"llm","state":"not-loaded","max_context_length":131072},{"id":"qwen4","type":"vlm","state":"loaded","max_context_length":262144,"loaded_context_length":48000},{"id":"nomic","type":"embeddings"}]}`},
			[]LocalModel{{ID: "qwen4", Name: "qwen4", Context: 48000, Images: true}, {ID: "gemma", Name: "gemma", Context: defaultContext, ContextGuess: true}}},
		"Ollama": {map[string]string{"/v1/models": `{"data":[{"id":"own:7b"},{"id":"qwen4:35b"},{"id":"nomic-embed-text"},{"id":"idle"}]}`, "/api/ps": `{"models":[{"model":"qwen4:35b","context_length":40960}]}`,
			`/api/show{"model":"own:7b"}`: `{"parameters":"stop \"x\"\nnum_ctx   16384","capabilities":["completion"]}`, `/api/show{"model":"qwen4:35b"}`: `{"parameters":"num_ctx 2048","capabilities":["completion","vision"]}`},
			[]LocalModel{{ID: "qwen4:35b", Name: "qwen4:35b", Context: 40960, Images: true}, {ID: "own:7b", Name: "own:7b", Context: 16384}, {ID: "idle", Name: "idle", Context: defaultContext, ContextGuess: true, ImagesGuess: true}}},
		"Strata": {map[string]string{"/v1/models": `{"data":[{"id":"swift-1.5"}]}`, "/health": `{"status":"ok","max_context":65536,"model":"swift-1.5","images":true,"loaded":true}`},
			[]LocalModel{{ID: "swift-1.5", Name: "swift-1.5", Context: 65536, Images: true}}},
		"Basalt": {map[string]string{"/v1/models": `{"data":[{"id":"a","status":"unloaded","meta":{"n_ctx":0}},{"id":"b","status":"loaded","context_length":98304,"meta":{"n_ctx":98304},"architecture":{"input_modalities":["text","image"]}}]}`, "/health": `{"max_context":98304}`},
			[]LocalModel{{ID: "b", Name: "b", Context: 98304, Images: true}, {ID: "a", Name: "a", Context: defaultContext, ContextGuess: true, ImagesGuess: true}}},
		"Radiance": {map[string]string{"/v1/models": `{"data":[{"id":"r","owned_by":"radiance"}]}`, "/health": `{"status":"ok"}`, "/server_info": `{"server":{"model":"r","max_model_len":200000,"max_tokens_cap":null}}`},
			[]LocalModel{{ID: "r", Name: "r", Context: 200000, ImagesGuess: true}}},
		"TabbyAPI": {map[string]string{"/v1/models": `{"data":[{"id":"m"}]}`, "/v1/model": `{"id":"m","parameters":{"max_seq_len":24576}}`},
			[]LocalModel{{ID: "m", Name: "m", Context: 24576, ImagesGuess: true}}},
		"a small context": {map[string]string{"/v1/models": `{"data":[{"id":"m","max_model_len":2048}]}`}, []LocalModel{{ID: "m", Name: "m", Context: 2048, ImagesGuess: true}}},
		"no props":        {map[string]string{"/v1/models": `{"data":[{"id":"m","meta":{"n_ctx_train":262144}}]}`}, []LocalModel{{ID: "m", Name: "m", Context: defaultContext, ContextGuess: true, ImagesGuess: true}}},
		"empty":           {map[string]string{"/v1/models": `{"data":[]}`}, nil},
		"not one":         {map[string]string{"/v1/models": `<html>`}, nil},
		"other":           {map[string]string{}, nil},
	}
	s := testServer(t, serverConfig{Session: "s"})
	var ports []string
	for name, k := range kinds {
		srv := modelServer(t, k.files)
		ports = append(ports, portOf(srv))
		rec := ask(t, s, http.MethodGet, "/api/app/local?url="+url.QueryEscape("127.0.0.1:"+portOf(srv)), "")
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
	// On any port, and one that sends the question elsewhere isn't one.
	away := httptest.NewServer(http.RedirectHandler("http://127.0.0.1:"+ports[0]+"/v1/models", http.StatusFound))
	t.Cleanup(away.Close)
	onPorts(t, append(ports, portOf(away))...)
	var found []Local
	decodeJSON(t, ask(t, s, http.MethodGet, "/api/app/local", "").Body.String(), &found)
	if len(found) != 11 {
		t.Errorf("found %d servers, want 11: %+v", len(found), found)
	}
}

// The server that this test starts is on a port that the system lists.
func TestListening(t *testing.T) {
	srv := modelServer(t, nil)
	ports, err := listening(t.Context())
	if err != nil || !slices.Contains(ports, portOf(srv)) {
		t.Errorf("%s isn't in %v, %v", portOf(srv), ports, err)
	}
}

func TestPorts(t *testing.T) {
	want := []string{"1234", "8080", "8081", "11434"}
	for name, got := range map[string][]string{
		"Linux": procPorts(`  sl  local_address rem_address   st tx_queue
   0: 0100007F:1F90 00000000:0000 0A 00000000:00000000
   1: 00000000:2CAA 00000000:0000 0A 00000000:00000000
   2: 0100007F:1F92 0100007F:9C40 01 00000000:00000000
   3: 0500A8C0:1F93 00000000:0000 0A 00000000:00000000
   4: 00000000:0016 00000000:0000 0A 00000000:00000000
   0: 00000000000000000000000000000000:04D2 00000000000000000000000000000000:0000 0A 0
   1: 00000000000000000000000001000000:1F91 00000000000000000000000000000000:0000 0A 0
   2: 00000000000000000000000001000000:1F90 00000000000000000000000000000000:0000 0A 0`),
		"Windows, in French": netstatPorts("\r\nConnexions actives\r\n\r\n  Proto  Adresse locale  Adresse distante  \u00c9tat\r\n  TCP    0.0.0.0:135    0.0.0.0:0    LISTENING\r\n" +
			"  TCP    127.0.0.1:8080    0.0.0.0:0    \u00c0 l'\u00e9coute\r\n  TCP    192.168.0.5:139    0.0.0.0:0    LISTENING\r\n  TCP    127.0.0.1:9000    127.0.0.1:5000    ESTABLISHED\r\n" +
			"  TCP    0.0.0.0:11434    0.0.0.0:0    LISTENING\r\n  TCP    [::]:1234    [::]:0    LISTENING\r\n  TCP    [::1]:8081    [::]:0    LISTENING\r\n  UDP    0.0.0.0:5353    *:*\r\n"),
		"macOS": netstatPorts(`Active Internet connections (including servers)
Proto Recv-Q Send-Q  Local Address          Foreign Address        (state)
tcp4       0      0  127.0.0.1.8080         *.*                    LISTEN
tcp46      0      0  *.11434                *.*                    LISTEN
tcp4       0      0  192.168.0.5.9000       17.57.1.1.443          ESTABLISHED
tcp6       0      0  ::1.8081               *.*                    LISTEN
tcp4       0      0  127.0.0.1.1234         *.*                    LISTEN
tcp4       0      0  *.22                   *.*                    LISTEN`),
	} {
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", name, got, want)
		}
	}
}

// The model server is started again: with another context, on another port, with
// another model, and not at all.
func TestLocalFollows(t *testing.T) {
	files := map[string]string{"/v1/models": `{"data":[{"id":"q","max_model_len":65536}]}`}
	srv := modelServer(t, files)
	onPorts(t, portOf(srv))
	s := testServer(t, serverConfig{Session: "s", PrefsDir: t.TempDir()})
	prefs := `{"projects":[],"access":"commands","effort":"medium","model":{"providerID":"vramless-local","id":"q"},"plan":{"providerID":"claude-agent","id":"opus"},"local":{"url":"` + srv.URL + `/v1","models":[{"id":"q","name":"Q","context":32768,"images":true}]}}`
	if rec := ask(t, s, http.MethodPut, "/api/app/prefs", prefs); rec.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", rec.Code, rec.Body)
	}
	again := func() Prefs {
		t.Helper()
		rec := ask(t, s, http.MethodPost, "/api/app/local", "")
		var p Prefs
		decodeJSON(t, rec.Body.String(), &p)
		if saved, err := s.prefs.load(); err != nil || rec.Code != http.StatusOK || !sameModels(saved, p) {
			t.Fatalf("answered %d %s, saved %+v, %v", rec.Code, rec.Body, saved, err)
		}
		return p
	}
	if p := again(); p.Local.Models[0].Context != 65536 || !p.Local.Models[0].Images {
		t.Errorf("another context: %+v", p.Local)
	}

	moved := modelServer(t, map[string]string{"/v1/models": `{"data":[{"id":"q"}]}`})
	other := modelServer(t, map[string]string{"/v1/models": `{"data":[{"id":"z"}]}`})
	onPorts(t, portOf(other), portOf(moved))
	if p := again(); p.Local.URL != moved.URL+"/v1" || p.Local.Models[0].Context != 65536 {
		t.Errorf("another port, where the context isn't said: %+v", p.Local)
	}
	onPorts(t, portOf(other))
	if p := again(); p.Local.URL != moved.URL+"/v1" || p.Model == nil {
		t.Errorf("only another server is on: %+v", p.Local)
	}

	onPorts(t, portOf(srv))
	files["/v1/models"] = `{"data":[{"id":"new","max_model_len":8192}]}`
	p := again()
	p.Local.URL = srv.URL + "/v1"
	if err := s.prefs.set(p); err != nil {
		t.Fatal(err)
	}
	if p := again(); p.Local.Models[0].ID != "new" || p.Model == nil || p.Model.ID != "new" || p.Plan == nil || p.Plan.ID != "opus" {
		t.Errorf("another model: %+v, model %+v, plan %+v", p.Local, p.Model, p.Plan)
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
	if got := withModels(env, Prefs{}, door{}); !slices.Equal(got, env) {
		t.Errorf("without a choice the environment changed: %q", got)
	}
	p := Prefs{Local: local, Helper: &ModelRef{ProviderID: localProvider, ID: "qwen4"}}
	got := withModels(env, p, door{})
	if again := withModels(env, p, door{}); !slices.Equal(got, again) {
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
	if got := withModels(broken, p, door{}); !slices.Equal(got, broken) {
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
