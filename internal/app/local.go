package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// ---- the person's own model server (D68), and the model that helps (D69). Both go
// into the settings of the app's own opencode; the person's opencode config stays as it is.

// Local is a model server on the person's computer or network that speaks the
// OpenAI API.
type Local struct {
	URL    string       `json:"url"` // http://127.0.0.1:8080/v1
	Models []LocalModel `json:"models"`
}

// LocalModel is one model of it.
type LocalModel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Context int    `json:"context"` // tokens
	Images  bool   `json:"images"`  // it reads pictures
}

const (
	localProvider  = "vramless-local" // its name in opencode
	configVar      = "OPENCODE_CONFIG_CONTENT"
	minContext     = 4096
	defaultContext = 32768 // when the server doesn't say
	maxLocalModels = 50
)

func (l *Local) check() error {
	if l == nil {
		return nil
	}
	if _, err := localURL(l.URL); err != nil {
		return err
	}
	if len(l.Models) == 0 || len(l.Models) > maxLocalModels {
		return fmt.Errorf("choose between 1 and %d models", maxLocalModels)
	}
	for _, m := range l.Models {
		if m.ID == "" || len(m.ID) > 256 || len(m.Name) > 128 {
			return errors.New("a model of the server has no name")
		}
		if m.Context < minContext || m.Context > 10_000_000 {
			return fmt.Errorf("the context of %s has to be at least %d tokens", m.ID, minContext)
		}
	}
	return nil
}

// localURL is the server's address as opencode needs it. An address may be given
// as people write it: with or without http:// and /v1.
func localURL(address string) (string, error) {
	address = strings.TrimSpace(address)
	if address != "" && !strings.Contains(address, "://") {
		address = "http://" + address
	}
	u, err := url.Parse(address)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" {
		return "", errors.New("the address looks like http://127.0.0.1:8080/v1")
	}
	u.Path = strings.TrimSuffix(strings.TrimSuffix(u.Path, "/"), "/models")
	if u.Path == "" {
		u.Path = "/v1"
	}
	return u.Scheme + "://" + u.Host + u.Path, nil
}

// localPorts are where the usual servers listen: llama.cpp and Strata, LM Studio,
// Ollama, vLLM.
var localPorts = []string{"8080", "1234", "11434", "8000"}

// localHandler looks for a model server: at the address it is given, or on this
// computer's usual ports.
func (s *server) localHandler(w http.ResponseWriter, r *http.Request) {
	if at := r.URL.Query().Get("url"); at != "" {
		address, err := localURL(at)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		models, err := localModels(r.Context(), address, 5*time.Second)
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		writeJSON(w, http.StatusOK, []Local{{URL: address, Models: models}})
		return
	}
	found := make([]*Local, len(localPorts))
	var wg sync.WaitGroup
	for i, port := range localPorts {
		wg.Go(func() {
			address := "http://127.0.0.1:" + port + "/v1"
			if models, err := localModels(r.Context(), address, 2*time.Second); err == nil {
				found[i] = &Local{URL: address, Models: models}
			}
		})
	}
	wg.Wait()
	out := []Local{}
	for _, l := range found {
		if l != nil {
			out = append(out, *l)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// localModels asks the server which models it has, and how much context each takes
// where it says so.
func localModels(ctx context.Context, address string, within time.Duration) ([]LocalModel, error) {
	ctx, cancel := context.WithTimeout(ctx, within)
	defer cancel()
	var list struct {
		Data []struct {
			ID       string `json:"id"`
			MaxModel int    `json:"max_model_len"` // vLLM
			Meta     struct {
				Now   int `json:"n_ctx"`
				Train int `json:"n_ctx_train"` // what the model could take, not what the server gives it
			} `json:"meta"`
		} `json:"data"`
	}
	if err := getJSON(ctx, address+"/models", &list); err != nil {
		return nil, err
	}
	var props struct { // llama.cpp
		Default struct {
			Context int `json:"n_ctx"`
		} `json:"default_generation_settings"`
		Sees struct {
			Vision bool `json:"vision"`
		} `json:"modalities"`
	}
	_ = getJSON(ctx, strings.TrimSuffix(address, "/v1")+"/props", &props) // the others have none
	var out []LocalModel
	for _, m := range list.Data {
		if m.ID == "" || strings.Contains(strings.ToLower(m.ID), "embed") {
			continue
		}
		context := defaultContext
		for _, n := range []int{m.MaxModel, props.Default.Context, m.Meta.Now} {
			if n >= minContext {
				context = n
				break
			}
		}
		out = append(out, LocalModel{ID: m.ID, Name: localName(m.ID), Context: context, Images: props.Sees.Vision})
	}
	if len(out) == 0 {
		return nil, errors.New("the server has no model loaded")
	}
	return out[:min(len(out), maxLocalModels)], nil
}

// localName is a model's name for people: a file's without its folder and ending.
func localName(id string) string {
	name := id[strings.LastIndexAny(id, `/\`)+1:]
	return strings.TrimSuffix(name, ".gguf")
}

func getJSON(ctx context.Context, address string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("that address can't be asked")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("nothing answers at that address")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the server answers %s", resp.Status)
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(v) != nil {
		return errors.New("that isn't a server with the OpenAI API")
	}
	return nil
}

// helperSays tells the model that leads what its helper is for.
const helperSays = "Does a well-defined piece of work: an edit, a test, a search. Give it the goal, the exact files, the limits and how to check the result, since it doesn't see this conversation. " +
	"Prefer it for work you can describe completely, run at most two at a time, never two on the same files, and check what it did."

// withModels adds the person's own server and the helper to the settings that
// opencode gets in its environment.
func withModels(environ []string, p Prefs) []string {
	if p.Local == nil && p.Helper == nil {
		return environ
	}
	inline := map[string]any{}
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if text, ok := strings.CutPrefix(kv, configVar+"="); ok {
			if text != "" && json.Unmarshal([]byte(text), &inline) != nil {
				return environ // the person's own, with comments: left as it is
			}
			continue
		}
		out = append(out, kv)
	}
	if p.Local != nil {
		models := map[string]any{}
		for _, m := range p.Local.Models {
			input := []string{"text"}
			if m.Images {
				input = append(input, "image")
			}
			models[m.ID] = map[string]any{
				"name": m.Name, "attachment": m.Images,
				"modalities": map[string]any{"input": input, "output": []string{"text"}},
				"limit":      map[string]any{"context": m.Context, "output": min(m.Context/4, 32768)},
			}
		}
		section(inline, "provider")[localProvider] = map[string]any{
			"npm": "@ai-sdk/openai-compatible", "name": "Your computer",
			"options": map[string]any{"baseURL": p.Local.URL}, "models": models,
		}
	}
	if p.Helper != nil {
		section(inline, "agent")["helper"] = map[string]any{
			"mode": "subagent", "description": helperSays, "model": p.Helper.ProviderID + "/" + p.Helper.ID,
		}
	}
	data, err := json.Marshal(inline) // its keys are sorted: the same settings are the same text
	if err != nil {
		return environ
	}
	return append(out, configVar+"="+string(data))
}

func section(config map[string]any, name string) map[string]any {
	v, _ := config[name].(map[string]any)
	if v == nil {
		v = map[string]any{}
		config[name] = v
	}
	return v
}

// sameModels says whether opencode's settings are the same with both.
func sameModels(a, b Prefs) bool {
	if a.NoGPU != b.NoGPU || !reflect.DeepEqual(a.Helper, b.Helper) || (a.Local == nil) != (b.Local == nil) {
		return false
	}
	return a.Local == nil || a.Local.URL == b.Local.URL && slices.Equal(a.Local.Models, b.Local.Models)
}
