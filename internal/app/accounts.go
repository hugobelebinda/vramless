package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/antigravity"
	"github.com/momoElbn/vramless/internal/private"
)

// ---- the person's accounts with other AI services (D67). opencode signs in to
// them and keeps the sign-in or the key; for Claude, Claude Code does, and for a
// Google account Antigravity, whose tasks don't run in opencode (D76). This file
// only asks for it, and never says or writes what the secret is.

// account is a service the app can connect.
type account struct {
	id, name string
	login    *ocLogin // the person's plan; nil when there is only a key
	key      string   // the opencode integration that takes an API key
}

// ocLogin is one of opencode's sign-ins.
type ocLogin struct {
	integration string
	methods     []string          // the first one this opencode has
	answer      map[string]string // to the questions the method asks
	code        bool              // it works from any computer: the others' page comes back to this one
}

const claudeAgent = "claude-agent" // opencode's integration that runs Claude Code

var accounts = []account{
	{id: "claude", name: "Claude", login: &ocLogin{integration: claudeAgent, methods: []string{"claude-login"}}, key: "anthropic"},
	{id: "openai", name: "OpenAI", login: &ocLogin{integration: "openai", methods: []string{"chatgpt-token-sharing", "chatgpt-browser"}}, key: "openai"},
	{id: "google", name: "Google", login: &ocLogin{integration: antigravity.Provider}, key: "google"},
	{id: "copilot", name: "GitHub Copilot", login: &ocLogin{integration: "github-copilot", methods: []string{"device"}, answer: map[string]string{"deploymentType": "github.com"}, code: true}},
	{id: "xai", name: "xAI", key: "xai"},
	{id: "mistral", name: "Mistral", key: "mistral"},
	{id: "deepseek", name: "DeepSeek", key: "deepseek"},
	{id: openRouter, name: "OpenRouter", key: openRouter},
}

func accountByID(id string) (account, bool) {
	i := slices.IndexFunc(accounts, func(a account) bool { return a.id == id })
	if i < 0 {
		return account{}, false
	}
	return accounts[i], true
}

// integrations are the providers the account's models have.
func (a account) integrations() []string {
	var out []string
	if a.login != nil {
		out = append(out, a.login.integration)
	}
	if a.key != "" && !slices.Contains(out, a.key) {
		out = append(out, a.key)
	}
	return out
}

// antigravity reports whether Google's program signs in to it.
func (a account) antigravity() bool {
	return a.login != nil && a.login.integration == antigravity.Provider
}

// AIAccount is what the interface shows of one.
type AIAccount struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Ways  []string `json:"ways"`          // login, key: how it can be connected
	Using []string `json:"using"`         // plan, key, env: how it is connected; empty when it isn't
	Needs string   `json:"needs"`         // claude, antigravity: the program that has to be installed for its login
	Has   []string `json:"has,omitempty"` // the providers opencode lists its models under
}

// ocIntegration is what opencode says of a service. The connections hold no
// secret: only GET /api/credential does, which the app never asks for.
type ocIntegration struct {
	ID      string `json:"id"`
	Methods []struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	} `json:"methods"`
	Connections []struct {
		Type   string `json:"type"`
		ID     string `json:"id"`
		Method string `json:"method"`
	} `json:"connections"`
}

// accountsHandler lists the accounts, connected or not.
func (s *server) accountsHandler(w http.ResponseWriter, r *http.Request) {
	all, err := s.integrations(r.Context())
	if err != nil {
		writeError(w, http.StatusBadGateway, err)
		return
	}
	out := make([]AIAccount, 0, len(accounts))
	for _, a := range accounts {
		v := AIAccount{ID: a.id, Name: a.name, Ways: []string{}, Using: []string{}, Has: a.integrations()}
		if a.login != nil {
			v.Ways = append(v.Ways, "login")
		}
		if a.key != "" {
			v.Ways = append(v.Ways, "key")
		}
		if a.id == "claude" && !s.has(r.Context(), "claude") {
			v.Needs = "claude"
		}
		if a.antigravity() {
			if s.agy.Connected() {
				v.Using = append(v.Using, "plan")
			} else if !s.has(r.Context(), antigravity.Program) {
				v.Needs = antigravity.Provider
			}
		}
		for _, in := range all {
			if !slices.Contains(v.Has, in.ID) {
				continue
			}
			for _, c := range in.Connections {
				if use := using(a, in.ID, c.Type, c.Method); !slices.Contains(v.Using, use) {
					v.Using = append(v.Using, use)
				}
			}
		}
		if a.id == openRouter {
			s.openRouterIs(len(v.Using) > 0)
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

func using(a account, integration, kind, method string) string {
	switch {
	case kind == "env":
		return "env"
	case method == "key" || a.login == nil || integration != a.login.integration:
		return "key"
	default:
		return "plan"
	}
}

// accountLogin is where a connection is.
type accountLogin struct {
	ID    string `json:"id,omitempty"`
	State string `json:"state"`          // idle, installing, working, browser, done, failed
	Code  string `json:"code,omitempty"` // browser: what the person types there
	Error string `json:"error,omitempty"`
	Done  int64  `json:"done,omitempty"` // installing: the bytes so far, and in all
	Total int64  `json:"total,omitempty"`
	page  string // the sign-in's address: it stays here
}

type accountConnect struct {
	mu     sync.Mutex
	now    accountLogin
	cancel context.CancelFunc
	turn   int
}

func (c *accountConnect) get() accountLogin {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now.State == "" {
		return accountLogin{State: "idle"}
	}
	return c.now
}

func (c *accountConnect) set(turn int, now accountLogin) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turn == turn {
		now.ID = c.now.ID
		c.now = now
	}
}

func (c *accountConnect) begin(cancel context.CancelFunc, now accountLogin) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
	}
	c.turn++
	c.cancel, c.now = cancel, now
	return c.turn
}

// validKey is an API key: one word, whatever the service.
var validKey = regexp.MustCompile(`^[\x21-\x7e]{8,}$`)

// accountConnectHandler connects an account (POST), says how far that is (GET),
// or drops it (DELETE).
func (s *server) accountConnectHandler(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		var in struct{ ID, How, Key string }
		if !readJSON(w, r, &in) {
			return
		}
		a, ok := accountByID(in.ID)
		in.Key = strings.TrimSpace(in.Key)
		switch {
		case !ok, in.How == "login" && a.login == nil, in.How == "key" && a.key == "", in.How != "login" && in.How != "key":
			writeError(w, http.StatusBadRequest, errors.New("that account can't be connected this way"))
			return
		case in.How == "key" && (len(in.Key) > 4096 || !validKey.MatchString(in.Key)):
			writeError(w, http.StatusBadRequest, errors.New("that doesn't look like an API key"))
			return
		}
		if in.How == "login" && !a.login.code && atTheHost(w, r, "Sign in to "+a.name) {
			return
		}
		open := s.opener(r)
		ctx, cancel := context.WithTimeout(s.life, 15*time.Minute)
		turn := s.accounts.begin(cancel, accountLogin{ID: a.id, State: "working"})
		go func() {
			defer cancel()
			var err error
			switch {
			case in.How == "key":
				err = s.connectKey(ctx, a, in.Key)
			case a.antigravity():
				err = s.connectAntigravity(ctx, turn)
			case a.login.integration == claudeAgent:
				err = s.connectClaude(ctx, turn, a)
			default:
				err = s.connectLogin(ctx, turn, a, open)
			}
			if err != nil {
				s.accounts.set(turn, accountLogin{State: "failed", Error: err.Error()})
				return
			}
			if a.id == openRouter {
				s.openRouterIs(true)
			}
			s.accounts.set(turn, accountLogin{State: "done"})
		}()
	case http.MethodDelete:
		s.accounts.begin(nil, accountLogin{})
	}
	writeJSON(w, http.StatusOK, s.accounts.get())
}

// accountPageHandler opens the sign-in's page once more.
func (s *server) accountPageHandler(w http.ResponseWriter, r *http.Request) {
	page, open := s.accounts.get().page, s.opener(r)
	if page == "" || open == nil {
		writeError(w, http.StatusConflict, errors.New("no sign-in is under way"))
		return
	}
	if err := open(page); err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// accountDropHandler makes opencode forget the account's sign-ins and keys. What
// Claude Code, Antigravity or the environment holds isn't opencode's, and stays.
func (s *server) accountDropHandler(w http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !readJSON(w, r, &in) {
		return
	}
	a, ok := accountByID(in.ID)
	if !ok {
		writeError(w, http.StatusBadRequest, errors.New("no such account"))
		return
	}
	for _, id := range a.integrations() {
		if id == antigravity.Provider {
			if err := s.agy.Disconnect(); err != nil {
				writeError(w, http.StatusInternalServerError, err)
				return
			}
			continue
		}
		now, err := s.integration(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusBadGateway, err)
			return
		}
		for _, c := range now.Connections {
			if c.Type != "credential" {
				continue
			}
			if err := s.oc(r.Context(), http.MethodDelete, "/api/credential/"+url.PathEscape(c.ID), nil, nil); err != nil {
				writeError(w, http.StatusBadGateway, err)
				return
			}
		}
	}
	if a.id == openRouter {
		s.openRouterIs(false)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *server) connectKey(ctx context.Context, a account, key string) error {
	if _, err := s.integration(ctx, a.key); err != nil {
		return err
	}
	return s.oc(ctx, http.MethodPost, "/api/integration/"+a.key+"/connect/key", map[string]string{"key": key}, nil)
}

// signInCode is the one-time code in opencode's instructions.
var signInCode = regexp.MustCompile(`(?i)code:\s*([0-9A-Z]{3,}(?:-[0-9A-Z]{3,})+)`)

// connectLogin runs one of opencode's sign-ins: a page in the browser, and for
// some a code to type there.
func (s *server) connectLogin(ctx context.Context, turn int, a account, open func(string) error) error {
	in, err := s.integration(ctx, a.login.integration)
	if err != nil {
		return err
	}
	method := in.method(a.login.methods)
	if method == "" {
		return fmt.Errorf("this opencode has no sign-in for %s: update it", a.name)
	}
	body := map[string]any{"methodID": method}
	if a.login.answer != nil {
		body["answer"] = a.login.answer
	}
	base := "/api/integration/" + in.ID + "/connect/oauth"
	var attempt struct {
		AttemptID    string `json:"attemptID"`
		URL          string `json:"url"`
		Instructions string `json:"instructions"`
	}
	if err := s.oc(ctx, http.MethodPost, base, body, &attempt); err != nil {
		return err
	}
	one := base + "/" + url.PathEscape(attempt.AttemptID)
	over := false
	defer func() {
		if !over { // the person left it: opencode stops waiting too
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = s.oc(ctx, http.MethodDelete, one, nil, nil)
		}
	}()
	now := accountLogin{State: "browser", page: attempt.URL}
	if m := signInCode.FindStringSubmatch(attempt.Instructions); m != nil {
		now.Code = m[1]
	}
	if err := showPage(attempt.URL, open); err != nil {
		return err
	}
	s.accounts.set(turn, now)
	for {
		var st struct{ Status, Message string }
		if err := s.oc(ctx, http.MethodGet, one, nil, &st); err != nil {
			return err
		}
		switch st.Status {
		case "complete":
			over = true
			return nil
		case "failed":
			over = true
			return fmt.Errorf("%s refused the sign-in: %s", a.name, st.Message)
		case "expired":
			over = true
			return errors.New("the sign-in took too long. Try again")
		}
		if err := pause(ctx, s.pace); err != nil {
			return err
		}
	}
}

// showPage opens a sign-in's page, which is always on the web.
func showPage(page string, open func(string) error) error {
	if u, err := url.Parse(page); err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("opencode gave no address for the sign-in")
	}
	if open == nil {
		return errors.New("this app can't open a browser")
	}
	return open(page)
}

// connectClaude lets opencode use Claude Code. The person signs in with Claude
// Code itself, on Anthropic's page: Vramless neither shows a sign-in of its own nor
// sees it. Without Claude Code it is installed first, as Anthropic's installer
// does it: pressing Connect is all the person does (D72).
func (s *server) connectClaude(ctx context.Context, turn int, a account) error {
	if !s.has(ctx, "claude") {
		if s.install == nil {
			return errors.New("install Claude Code first: Claude's sign-in is its own")
		}
		s.accounts.set(turn, accountLogin{State: "installing"})
		if err := s.install(ctx, "claude", func(done, total int64) {
			s.accounts.set(turn, accountLogin{State: "installing", Done: done, Total: total})
		}); err != nil {
			return err
		}
		if !s.has(ctx, "claude") {
			return errors.New("Claude Code is installed, but the app doesn't find it: open the app again") //nolint:staticcheck,revive // ST1005: a name
		}
		s.accounts.set(turn, accountLogin{State: "working"})
	}
	in, err := s.integration(ctx, claudeAgent)
	if err != nil {
		return err
	}
	method := in.method(a.login.methods)
	if method == "" {
		return errors.New("this opencode can't use Claude Code yet: update it")
	}
	if !s.claudeSignedIn(ctx) {
		s.accounts.set(turn, accountLogin{State: "browser"})
		last := ""
		err := s.follow(ctx, func(line string) { // it opens the browser itself
			line = strings.TrimSpace(line)
			if u, err := url.Parse(line); err == nil && u.Scheme == "https" {
				s.accounts.set(turn, accountLogin{State: "browser", page: line})
			} else if line != "" {
				last = line
			}
		}, "claude", "auth", "login", "--claudeai")
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.claudeSignedIn(ctx) {
			if err == nil || last == "" {
				last = "Claude Code isn't signed in"
			}
			return errors.New(last)
		}
		s.accounts.set(turn, accountLogin{State: "working"})
	}
	if len(in.Connections) > 0 {
		return nil // it uses Claude Code already
	}
	return s.oc(ctx, http.MethodPost, "/api/integration/"+claudeAgent+"/connect/external", map[string]string{"methodID": method}, nil)
}

func (s *server) claudeSignedIn(ctx context.Context) bool {
	out, _ := s.run(ctx, "", "claude", "auth", "status") // it fails when there is no sign-in, and says so
	var st struct {
		LoggedIn bool `json:"loggedIn"`
	}
	return json.Unmarshal([]byte(out), &st) == nil && st.LoggedIn
}

func (in ocIntegration) method(ids []string) string {
	for _, id := range ids {
		for _, m := range in.Methods {
			if m.ID == id {
				return id
			}
		}
	}
	return ""
}

// integration waits for one of opencode's services: it knows none until it has
// loaded its plugins, a moment after its start.
func (s *server) integration(ctx context.Context, id string) (ocIntegration, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		var in ocIntegration
		err := s.oc(ctx, http.MethodGet, "/api/integration/"+id, nil, &in)
		if err == nil && in.ID == id {
			return in, nil
		}
		if pause(ctx, s.pace) != nil {
			if err == nil || ctx.Err() != nil {
				err = fmt.Errorf("opencode doesn't know %s: update it", id)
			}
			return ocIntegration{}, err
		}
	}
}

// integrations lists opencode's services once it knows those of the accounts. Just
// after a start it answers with none, and then with some: an account that is
// connected would look as if it weren't. An opencode that lacks one of them is
// waited for once.
func (s *server) integrations(ctx context.Context) ([]ocIntegration, error) {
	to, end := s.proxy.target.Load(), time.Now().Add(s.loading)
	for {
		var all []ocIntegration
		if err := s.oc(ctx, http.MethodGet, "/api/integration", nil, &all); err != nil {
			return nil, err
		}
		if s.loaded.Load() == to || knowsAll(all) {
			return all, nil
		}
		if time.Now().After(end) {
			if len(all) == 0 {
				return nil, errors.New("opencode is still starting")
			}
			s.loaded.Store(to)
			return all, nil
		}
		if err := pause(ctx, s.pace); err != nil {
			return nil, err
		}
		to = s.proxy.target.Load() // it may have been started again
	}
}

func knowsAll(all []ocIntegration) bool {
	for _, a := range accounts {
		for _, id := range a.integrations() {
			if id != antigravity.Provider && !slices.ContainsFunc(all, func(in ocIntegration) bool { return in.ID == id }) {
				return false
			}
		}
	}
	return true
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// oc makes one call to opencode, and reads the data of its answer into out. An
// error never holds what was sent.
func (s *server) oc(ctx context.Context, method, path string, in, out any) error {
	to := s.proxy.target.Load()
	if to == nil || to.base.Host == "" {
		return errors.New("opencode isn't running yet")
	}
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return errors.New("the request can't be written")
		}
		body = bytes.NewReader(data)
	}
	// On a new computer the folder isn't there yet, and opencode refuses one that isn't.
	if err := private.MkdirAll(s.dir); err != nil {
		return fmt.Errorf("the app's folder can't be made: %w", err)
	}
	address := to.base.Scheme + "://" + to.base.Host + path + "?" + url.Values{"location[directory]": {s.dir}}.Encode()
	req, err := http.NewRequestWithContext(ctx, method, address, body)
	if err != nil {
		return errors.New("opencode's address is wrong")
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth("opencode", to.password)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		s.log.Debug("opencode didn't answer", slog.String("call", method+" "+path))
		return errors.New("opencode doesn't answer")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return errors.New("opencode's answer broke off")
	}
	if resp.StatusCode >= http.StatusBadRequest {
		var e struct{ Message string }
		if json.Unmarshal(data, &e) != nil || e.Message == "" {
			e.Message = resp.Status
		}
		return fmt.Errorf("opencode: %s", e.Message)
	}
	if out == nil {
		return nil
	}
	v := struct {
		Data any `json:"data"`
	}{out}
	if err := json.Unmarshal(data, &v); err != nil {
		return errors.New("opencode's answer isn't what the app expects")
	}
	return nil
}
