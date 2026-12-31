package app

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/openrouter"
)

// ---- the person's own OpenRouter key (D88). opencode keeps it, as it keeps the
// other keys (D67), and sends its requests to this server, which passes them on to
// OpenRouter. Here each one gets zero data retention and no data collection, which
// no setting of opencode's or of a project's can take back, and loses the headers
// that name an app. The key passes through, and is never kept or logged.

const (
	openRouter     = "openrouter"      // opencode's provider and integration
	openRouterPath = "/api/openrouter" // opencode's address of OpenRouter, here
	relayKeyVar    = "VRAMLESS_RELAY_KEY"
	relayHeader    = "X-Vramless-Key"
	maxRelayed     = 64 << 20 // a conversation with pictures
	pricesFresh    = time.Hour
)

// relayPosts are the calls that carry a conversation: each gets the provider rules.
var relayPosts = []string{"/chat/completions", "/responses", "/messages"}

// relayGets carry nothing of the person's: the models, and the key's own facts.
var relayGets = []string{"/models", "/models/user", "/key"}

// openRouterRelay takes one request of opencode's to OpenRouter.
func (s *server) openRouterRelay(w http.ResponseWriter, r *http.Request) {
	if s.modelKey == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get(relayHeader)), []byte(s.modelKey)) != 1 {
		sayToAgent(w, http.StatusUnauthorized, "not signed in")
		return
	}
	call := strings.TrimPrefix(r.URL.Path, openRouterPath)
	var body []byte
	switch {
	case r.Method == http.MethodGet && slices.Contains(relayGets, call):
	case r.Method == http.MethodPost && slices.Contains(relayPosts, call):
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRelayed))
		if err != nil {
			sayToAgent(w, http.StatusRequestEntityTooLarge, "the request is too large")
			return
		}
		if body, err = zeroRetention(data); err != nil {
			sayToAgent(w, http.StatusBadRequest, "Vramless can't read this request to OpenRouter, and doesn't pass it on")
			return
		}
	default:
		sayToAgent(w, http.StatusNotFound, "Vramless doesn't pass this on to OpenRouter")
		return
	}
	to, err := url.Parse(s.openRouterAt() + "/api/v1" + call)
	if err != nil {
		sayToAgent(w, http.StatusBadGateway, "OpenRouter's address is wrong")
		return
	}
	to.RawQuery = r.URL.RawQuery
	(&httputil.ReverseProxy{
		FlushInterval: -1, // the answer is shown as it comes
		Rewrite: func(p *httputil.ProxyRequest) {
			p.Out.URL, p.Out.Host = to, to.Host
			head := http.Header{"User-Agent": {""}}
			for _, name := range []string{"Authorization", "Content-Type", "Accept"} {
				if v := p.In.Header.Get(name); v != "" {
					head.Set(name, v)
				}
			}
			p.Out.Header = head
			if body != nil {
				p.Out.Body, p.Out.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
				p.Out.Header.Set("Content-Length", strconv.Itoa(len(body)))
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			sayToAgent(w, http.StatusBadGateway, "OpenRouter doesn't answer. Is this computer online?")
		},
	}).ServeHTTP(w, r)
}

// zeroRetention is the request with the rules for its providers: none keeps it, and
// none trains on it. OpenRouter refuses it when no provider is left.
func zeroRetention(data []byte) ([]byte, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(data, &request); err != nil {
		return nil, err //nolint:wrapcheck // never shown
	}
	rules := map[string]json.RawMessage{}
	_ = json.Unmarshal(request["provider"], &rules) // none, or not an object: ours alone
	if rules == nil {
		rules = map[string]json.RawMessage{}
	}
	rules["zdr"], rules["data_collection"] = json.RawMessage("true"), json.RawMessage(`"deny"`)
	with, err := json.Marshal(rules)
	if err != nil {
		return nil, err //nolint:wrapcheck // never shown
	}
	if request == nil {
		request = map[string]json.RawMessage{}
	}
	request["provider"] = with
	return json.Marshal(request) //nolint:wrapcheck // never shown
}

func (s *server) openRouterAt() string {
	if s.openRouterSite != "" {
		return s.openRouterSite
	}
	return openrouter.DefaultSite
}

// openRouterIs notes whether opencode has a key for OpenRouter, and starts
// opencode again when that changed: without one it doesn't offer OpenRouter.
func (s *server) openRouterIs(connected bool) {
	changed := false
	if _, err := s.prefs.change(func(p *Prefs) bool {
		changed = p.OpenRouter != connected
		p.OpenRouter = connected
		return changed
	}); err != nil || !changed || s.opencode == nil {
		return
	}
	go s.opencode.Refresh(s.life)
}

// ---- what the app offers of OpenRouter

// openRouterModel is one of the models the app proposes.
type openRouterModel struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	By    string  `json:"by"`
	Brand string  `json:"brand,omitempty"`
	In    float64 `json:"in,omitempty"`  // USD per 1M tokens, the typical zero-retention provider
	Out   float64 `json:"out,omitempty"` // as In
}

// openRouterPicks are the most capable and the most used models on OpenRouter
// that take tool calls with zero data retention, as its lists said on 2026-12-31.
// The first is the one a person starts with.
var openRouterPicks = []openRouterModel{
	{ID: "deepseek/deepseek-v4.1-flash-1214", Name: "DeepSeek V4.1 Flash 1214", By: "DeepSeek", Brand: "deepseek"},
	{ID: "moonshotai/kimi-k3.1-pro", Name: "Kimi K3.1 Pro", By: "Moonshot AI", Brand: "kimi"},
	{ID: "z-ai/glm-5.4", Name: "GLM 5.4", By: "Z.ai"},
	{ID: "minimax/minimax-m4", Name: "MiniMax M4", By: "MiniMax", Brand: "minimax"},
	{ID: "anthropic/claude-opus-5.5", Name: "Claude Opus 5.5", By: "Anthropic", Brand: "claude"},
	{ID: "openai/gpt-6.2-sol", Name: "GPT-6.2 Sol", By: "OpenAI", Brand: "openai"},
}

type openRouterCatalog struct {
	Models []openRouterModel `json:"models"`
	// Private are the models that a request can go to: the others would be
	// refused. Empty when OpenRouter's list couldn't be read.
	Private []string `json:"private"`
}

type openRouterCache struct {
	mu   sync.Mutex
	at   time.Time
	last openRouterCatalog
}

// openRouterModelsHandler lists the proposed models with what they cost now. The
// prices are read from OpenRouter's public list, which needs no key.
func (s *server) openRouterModelsHandler(w http.ResponseWriter, r *http.Request) {
	c := &s.orModels
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.last.Private) == 0 || time.Since(c.at) > pricesFresh {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		eps, err := openrouter.Client{Site: s.openRouterAt()}.ZDREndpoints(ctx)
		switch {
		case err == nil:
			c.last, c.at = catalogOf(eps), time.Now()
		case len(c.last.Models) == 0:
			writeJSON(w, http.StatusOK, openRouterCatalog{Models: openRouterPicks, Private: []string{}})
			return
		}
	}
	writeJSON(w, http.StatusOK, c.last)
}

// catalogOf prices the proposed models, and leaves out one that no provider
// takes with zero data retention any more.
func catalogOf(eps []openrouter.Endpoint) openRouterCatalog {
	out := openRouterCatalog{Models: []openRouterModel{}, Private: []string{}}
	seen := map[string]bool{}
	for _, e := range eps {
		if !seen[e.ModelID] {
			seen[e.ModelID] = true
			if _, ok := openrouter.TypicalPrices(eps, e.ModelID); ok {
				out.Private = append(out.Private, e.ModelID)
			}
		}
	}
	slices.Sort(out.Private)
	for _, m := range openRouterPicks {
		if p, ok := openrouter.TypicalPrices(eps, m.ID); ok {
			m.In, m.Out = p.In, p.Out
			out.Models = append(out.Models, m)
		}
	}
	return out
}
