package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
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
	// Computer is the paired computer it runs on (D84), and URL its address there;
	// empty: this computer reaches it itself.
	Computer     string `json:"computer,omitempty"`
	ComputerName string `json:"computer_name,omitempty"`
}

// LocalModel is one model of it.
type LocalModel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Context int    `json:"context"` // tokens
	Images  bool   `json:"images"`  // it reads pictures
	// The server doesn't say these two: they are a guess, or what the person said.
	ContextGuess bool `json:"context_guess,omitempty"`
	ImagesGuess  bool `json:"images_guess,omitempty"`
}

const (
	localProvider  = "vramless-local" // its name in opencode
	configVar      = "OPENCODE_CONFIG_CONTENT"
	minContext     = 512
	maxContext     = 10_000_000
	defaultContext = 32768 // when the server doesn't say
	maxLocalModels = 50
)

var validComputer = regexp.MustCompile(`^[0-9a-f]{16}$`) // remote.Computer's ID

func (l *Local) check() error {
	if l == nil {
		return nil
	}
	if _, err := localURL(l.URL); err != nil {
		return err
	}
	if l.Computer != "" && !validComputer.MatchString(l.Computer) || len(l.ComputerName) > 128 {
		return errors.New("that isn't a paired computer")
	}
	if len(l.Models) == 0 || len(l.Models) > maxLocalModels {
		return fmt.Errorf("choose between 1 and %d models", maxLocalModels)
	}
	for _, m := range l.Models {
		if m.ID == "" || len(m.ID) > 256 || len(m.Name) > 128 {
			return errors.New("a model of the server has no name")
		}
		if m.Context < minContext || m.Context > maxContext {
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
// Ollama, vLLM. They come first, before the other ports of this computer.
var localPorts = []string{"8080", "1234", "11434", "8000"}

// maxPorts is how many ports of this computer are asked for a model server.
const maxPorts = 200

// localHandler looks for a model server: at the address it is given, or on the
// ports that a program listens on, here and on the paired computers. A POST asks the one the
// person uses again, and answers with the preferences.
func (s *server) localHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		p, changed, err := s.prefs.follow(r.Context(), s.borrowedNow)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		if changed && s.opencode != nil {
			go s.opencode.Refresh(s.life) // with the new context, once no task works
		}
		writeJSON(w, http.StatusOK, p)
		return
	}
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
	writeJSON(w, http.StatusOK, s.allServers(r.Context()))
}

// localServers are the model servers of this computer, on whatever port.
func localServers(ctx context.Context) []Local {
	ports := slices.Clone(localPorts)
	if open, err := listening(ctx); err == nil {
		// Only the ones that are open: Windows takes two seconds to say that one isn't.
		ports = slices.DeleteFunc(ports, func(p string) bool { return !slices.Contains(open, p) })
		for _, p := range open {
			if !slices.Contains(ports, p) {
				ports = append(ports, p)
			}
		}
	}
	found := make([]*Local, min(len(ports), maxPorts))
	var wg sync.WaitGroup
	for i := range found {
		wg.Go(func() {
			address := "http://127.0.0.1:" + ports[i] + "/v1"
			if models, err := localModels(ctx, address, 2*time.Second); err == nil {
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
	return out
}

// follow asks the person's model server what it runs now, and keeps that: it may
// have been started again with another model or context, or on another port. A
// server that is off changes nothing. there asks for one on another computer; nil
// leaves that one as it is.
func (s *prefsStore) follow(ctx context.Context, there func(context.Context, Local) (Local, bool)) (Prefs, bool, error) {
	p, err := s.load()
	if err != nil || p.Local == nil {
		return p, false, err
	}
	was := *p.Local
	ask := askAgain
	if was.Computer != "" {
		ask = there
	}
	if ask == nil {
		return p, false, nil
	}
	now, ok := ask(ctx, was)
	if !ok {
		return p, false, nil
	}
	changed := false
	p, err = s.change(func(p *Prefs) bool {
		if p.Local == nil || !sameServer(*p.Local, was) {
			return false // the person chose another one meanwhile
		}
		changed = !sameServer(now, was)
		p.Local = &now
		for _, m := range []**ModelRef{&p.Model, &p.Plan, &p.Helper} {
			if *m == nil || (*m).ProviderID != localProvider || slices.ContainsFunc(now.Models, func(l LocalModel) bool { return l.ID == (*m).ID }) {
				continue
			}
			if *m = nil; len(now.Models) == 1 {
				*m = &ModelRef{ProviderID: localProvider, ID: now.Models[0].ID}
			}
		}
		return changed
	})
	return p, changed, err
}

// askAgain is the server as it is now, and whether it was found.
func askAgain(ctx context.Context, was Local) (Local, bool) {
	now := Local{URL: was.URL}
	var err error
	u, _ := url.Parse(was.URL)
	here := u != nil && isHere(u.Hostname())
	open, unknown := listening(ctx)
	if gone := here && unknown == nil && !slices.Contains(open, u.Port()); !gone {
		if now.Models, err = localModels(ctx, was.URL, 2*time.Second); err == nil {
			now.Models = keepSaid(now.Models, was.Models)
			return now, true
		}
	}
	if !here {
		return was, false
	}
	// On another port only with the same model: another server isn't what they chose.
	for _, l := range localServers(ctx) {
		if sharesModel(l, was) {
			l.Models = keepSaid(l.Models, was.Models)
			return l, true
		}
	}
	return was, false
}

func sharesModel(a, b Local) bool {
	return slices.ContainsFunc(a.Models, func(m LocalModel) bool {
		return slices.ContainsFunc(b.Models, func(w LocalModel) bool { return w.ID == m.ID })
	})
}

// keepSaid fills in what the server doesn't say now with what was known.
func keepSaid(now, was []LocalModel) []LocalModel {
	for i, m := range now {
		at := slices.IndexFunc(was, func(w LocalModel) bool { return w.ID == m.ID })
		if at < 0 {
			continue
		}
		if m.ContextGuess {
			now[i].Context = was[at].Context
		}
		if m.ImagesGuess {
			now[i].Images = was[at].Images
		}
	}
	return now
}

// localModels asks the server which models it has, and how much context each runs
// with. That isn't part of the OpenAI API, and there are many servers: whatever
// they answer is searched for the names they use. The loaded models come first.
func localModels(ctx context.Context, address string, limit time.Duration) ([]LocalModel, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var list, studio struct {
		Data []map[string]any `json:"data"`
	}
	if err := askJSON(ctx, address+"/models", nil, &list); err != nil {
		return nil, err
	}
	root := strings.TrimSuffix(address, "/v1")
	var ollama struct { // the models it has loaded
		Models []struct {
			Model   string `json:"model"`
			Context int    `json:"context_length"`
		} `json:"models"`
	}
	var noOllama error
	// What a server says about itself: llama.cpp and the ones like it, Strata,
	// Radiance, TabbyAPI, TGI. A server says 404 to what it doesn't have.
	places := []string{"/props", "/health", "/server_info", "/v1/model", "/info"}
	about := make([]map[string]any, len(places))
	var wg sync.WaitGroup
	for i, path := range places {
		wg.Go(func() { _ = askJSON(ctx, root+path, nil, &about[i]) })
	}
	wg.Go(func() { _ = askJSON(ctx, root+"/api/v0/models", nil, &studio) }) // LM Studio says more there
	wg.Go(func() { noOllama = askJSON(ctx, root+"/api/ps", nil, &ollama) })
	wg.Wait()

	type model struct {
		LocalModel
		loaded, stated bool // it is loaded; the server says whether it is
	}
	var found []model
	for _, row := range list.Data {
		id, _ := row["id"].(string)
		for _, more := range studio.Data {
			if more["id"] == id {
				maps.Copy(row, more)
			}
		}
		if id == "" || strings.Contains(strings.ToLower(id), "embed") || row["type"] == "embeddings" || len(found) == maxLocalModels {
			continue
		}
		m := model{LocalModel: LocalModel{ID: id, Name: localName(id), Context: contextIn(row)}}
		m.loaded, m.stated = loadedIn(row)
		images, said := imagesIn(row)
		m.Images, m.ImagesGuess = images, !said
		for _, o := range ollama.Models {
			if o.Model == id {
				m.Context, m.loaded = o.Context, true
			}
		}
		found = append(found, m)
	}
	for i := range found {
		wg.Go(func() {
			m, about := &found[i], about
			if noOllama == nil && ollama.Models != nil {
				askOllama(ctx, root, &m.LocalModel)
			}
			if m.stated && len(found) > 1 {
				about = nil                     // that is about another model, or about none
				if m.loaded && m.Context == 0 { // llama.cpp with several. Asking for one that isn't loaded would load it
					own := map[string]any{}
					_ = askJSON(ctx, root+"/props?model="+url.QueryEscape(m.ID), nil, &own)
					about = append(about, own)
				}
			}
			for _, says := range about {
				if m.Context == 0 {
					m.Context = contextIn(says)
				}
				if images, said := imagesIn(says); m.ImagesGuess && said {
					m.Images, m.ImagesGuess = images, false
				}
			}
			if m.Context < minContext {
				m.Context, m.ContextGuess = defaultContext, true
			}
		})
	}
	wg.Wait()
	if len(found) == 0 {
		return nil, errors.New("the server has no model loaded")
	}
	var out []LocalModel
	for _, first := range []bool{true, false} {
		for _, m := range found {
			if m.loaded == first {
				out = append(out, m.LocalModel)
			}
		}
	}
	return out, nil
}

// contextNames are what servers call the context that a model runs with, from
// the clearest. What the model could take has other names (n_ctx_train,
// max_context_length, max_position_embeddings), and is no use here.
var contextNames = []string{"loaded_context_length", "effective_context", "max_model_len", "n_ctx", "max_seq_len", "max_total_tokens", "max_context", "context_length", "context_window", "context_size", "ctx_size", "num_ctx"}

// contextIn is the context an answer names, or 0. llama.cpp's is the one of a
// single request, when it answers several at once.
func contextIn(answer map[string]any) int {
	for _, name := range contextNames {
		for at := range within(answer, 3) {
			if n, ok := at[name].(float64); ok && n >= 1 && n <= maxContext {
				return int(n)
			}
		}
	}
	return 0
}

// imagesIn is whether an answer says that the model reads pictures, and whether
// it says anything about it.
func imagesIn(answer map[string]any) (images, said bool) {
	if kind, ok := answer["type"].(string); ok && (kind == "vlm" || kind == "llm") {
		return kind == "vlm", true // LM Studio
	}
	for at := range within(answer, 3) {
		for _, name := range []string{"vision", "images", "supports_vision"} {
			if v, ok := at[name].(bool); ok {
				return v, true
			}
		}
		for _, name := range []string{"input_modalities", "modalities"} {
			if v, ok := at[name].([]any); ok {
				return slices.Contains(v, any("image")), true
			}
		}
	}
	return false, false
}

// loadedIn is whether a model is loaded, and whether the server says so.
func loadedIn(row map[string]any) (loaded, said bool) {
	for _, name := range []string{"status", "state"} {
		v := row[name]
		if inner, ok := v.(map[string]any); ok {
			v = inner["value"]
		}
		if text, ok := v.(string); ok {
			return text == "loaded", true
		}
	}
	return false, false
}

// within goes through an answer and the objects in it, the outer ones first.
func within(answer map[string]any, deep int) iter.Seq[map[string]any] {
	return func(yield func(map[string]any) bool) {
		level := []map[string]any{answer}
		for range deep {
			var next []map[string]any
			for _, at := range level {
				if !yield(at) {
					return
				}
				for _, name := range slices.Sorted(maps.Keys(at)) {
					if inner, ok := at[name].(map[string]any); ok {
						next = append(next, inner)
					}
				}
			}
			level = next
		}
	}
}

var numCtx = regexp.MustCompile(`(?m)^num_ctx\s+(\d+)`)

// askOllama adds what Ollama says about a model that isn't loaded: the context
// only when the model has one of its own, since Ollama chooses it at the start.
func askOllama(ctx context.Context, root string, m *LocalModel) {
	var show struct {
		Parameters   string   `json:"parameters"`
		Capabilities []string `json:"capabilities"`
	}
	if askJSON(ctx, root+"/api/show", map[string]string{"model": m.ID}, &show) != nil {
		return
	}
	m.Images, m.ImagesGuess = slices.Contains(show.Capabilities, "vision"), show.Capabilities == nil
	if own := numCtx.FindStringSubmatch(show.Parameters); own != nil && m.Context == 0 {
		m.Context, _ = strconv.Atoi(own[1])
	}
}

// localName is a model's name for people: a file's without its folder and ending.
func localName(id string) string {
	name := id[strings.LastIndexAny(id, `/\`)+1:]
	return strings.TrimSuffix(name, ".gguf")
}

// asker asks the ports of this computer: whatever listens there must not send
// the question on to somewhere else.
var asker = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// askJSON reads the answer to a GET, or to a POST of body.
func askJSON(ctx context.Context, address string, body, v any) error {
	method, sent := http.MethodGet, io.Reader(nil)
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("app: %w", err)
		}
		method, sent = http.MethodPost, bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, sent) //nolint:gosec // G704: the person's own server, at the address they give
	if err != nil {
		return errors.New("that address can't be asked")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := asker.Do(req) //nolint:gosec // G704: as above
	if err != nil {
		return errors.New("nothing answers at that address")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return errors.New("the server asks for a key, which Vramless can't give it yet")
	}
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

// withModels adds the person's own server, the helper and the way to OpenRouter
// to the settings that opencode gets in its environment. opencode reaches another
// computer's server and OpenRouter through at, whose key goes in a variable of
// its own.
func withModels(environ []string, p Prefs, at door) []string {
	if p.Local == nil && p.Helper == nil && at.url == "" {
		return environ
	}
	out, inline, ok := inlineOf(environ)
	if !ok {
		return environ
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
		name, options := "Your computer", map[string]any{"baseURL": p.Local.URL}
		if p.Local.Computer != "" {
			name, options = p.Local.ComputerName, map[string]any{"baseURL": at.url, "apiKey": "{env:" + computerKeyVar + "}"}
			out = append(out, computerKeyVar+"="+at.key)
		}
		section(inline, "provider")[localProvider] = map[string]any{
			"npm": "@ai-sdk/openai-compatible", "name": name, "options": options, "models": models,
		}
	}
	if at.url != "" {
		out = withOpenRouter(inline, out, p.OpenRouter, at)
	}
	if p.Helper != nil {
		section(inline, "agent")["helper"] = map[string]any{
			"mode": "subagent", "description": helperSays, "model": p.Helper.ProviderID + "/" + p.Helper.ID,
		}
	}
	return withInline(environ, out, inline)
}

// withOpenRouter has opencode reach OpenRouter through this server, with the
// rules for providers in the settings as well. Without a key it is switched off:
// naming it here would else offer all its models.
func withOpenRouter(inline map[string]any, out []string, connected bool, at door) []string {
	provider := section(section(inline, "provider"), openRouter)
	options := section(provider, "options")
	options["baseURL"] = strings.TrimSuffix(at.url, modelPath) + openRouterPath
	options["provider"] = map[string]any{"zdr": true, "data_collection": "deny"}
	section(options, "headers")[relayHeader] = "{env:" + relayKeyVar + "}"
	off, _ := inline["disabled_providers"].([]any)
	off = slices.DeleteFunc(off, func(v any) bool { return v == openRouter })
	if !connected {
		off = append(off, openRouter)
	}
	if len(off) > 0 {
		inline["disabled_providers"] = off
	} else {
		delete(inline, "disabled_providers")
	}
	return append(out, relayKeyVar+"="+at.key)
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
	if a.NoGPU != b.NoGPU || a.OpenRouter != b.OpenRouter || !reflect.DeepEqual(a.Helper, b.Helper) || (a.Local == nil) != (b.Local == nil) {
		return false
	}
	return a.Local == nil || sameServer(*a.Local, *b.Local)
}

func sameServer(a, b Local) bool {
	return a.URL == b.URL && a.Computer == b.Computer && a.ComputerName == b.ComputerName && slices.Equal(a.Models, b.Models)
}
