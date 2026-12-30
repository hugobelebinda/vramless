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
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/antigravity"
)

// ---- Antigravity's tasks (D76). They are Google's agent's, not opencode's, and
// have the same calls: a task's id says whose it is, and the lists hold both.

// connectAntigravity installs Google's program when it is missing and has it sign
// the person in, on Google's page. The sign-in is between the two: the app opens
// no page of its own and is given nothing.
func (s *server) connectAntigravity(ctx context.Context, turn int) error {
	const name = antigravity.Program
	if !s.has(ctx, name) {
		if s.install == nil {
			return errors.New("install Antigravity first: Google's sign-in is its own")
		}
		s.accounts.set(turn, accountLogin{State: "installing"})
		if err := s.install(ctx, name, func(done, total int64) {
			s.accounts.set(turn, accountLogin{State: "installing", Done: done, Total: total})
		}); err != nil {
			return err
		}
		if !s.has(ctx, name) {
			return errors.New("Antigravity is installed, but the app doesn't find it: open the app again") //nolint:staticcheck,revive // ST1005: a name
		}
		s.accounts.set(turn, accountLogin{State: "working"})
	}
	signedIn := func() bool { _, err := s.run(ctx, "", name, "login", "--status"); return err == nil }
	if !signedIn() {
		s.accounts.set(turn, accountLogin{State: "browser"})
		last := ""
		err := s.follow(ctx, func(line string) { // it opens the browser itself
			line = strings.TrimSpace(line)
			if u, err := url.Parse(line); err == nil && u.Scheme == "https" {
				s.accounts.set(turn, accountLogin{State: "browser", page: line})
			} else if line != "" {
				last = strings.TrimPrefix(line, "Error: ")
			}
		}, name, "login")
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !signedIn() {
			if err == nil || last == "" {
				last = "Antigravity isn't signed in"
			}
			return errors.New(last)
		}
		s.accounts.set(turn, accountLogin{State: "working"})
	}
	err := s.agy.Connect(ctx)
	if errors.Is(err, antigravity.ErrOld) { // the person's own, from before
		if _, failed := s.run(ctx, "", name, "update"); failed != nil {
			return err
		}
		err = s.agy.Connect(ctx)
	}
	return err
}

// freshenAntigravity looks at the account's models again, now and then.
func (s *server) freshenAntigravity() {
	if !s.agy.Stale() || !s.freshening.TryLock() {
		return
	}
	go func() {
		defer s.freshening.Unlock()
		ctx, cancel := context.WithTimeout(s.life, 2*time.Minute)
		defer cancel()
		if err := s.agy.Connect(ctx); err != nil && s.log != nil {
			s.log.Info("Antigravity's models weren't read again", slog.String("error", err.Error()))
		}
	}()
}

// serveAgy answers a call about a task of Antigravity's, and reports false for
// one that is opencode's. The path was checked against the allow list.
func (s *server) serveAgy(w http.ResponseWriter, r *http.Request, path string) bool {
	seg := strings.Split(path, "/")
	if seg[0] != "session" {
		return false
	}
	mine := len(seg) > 1 && antigravity.Mine(seg[1])
	starts, model := path == "session" && r.Method == http.MethodPost, len(seg) == 3 && seg[2] == "model"
	if !mine && !starts && !model {
		return false
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "the prompt is too large"})
		return true
	}
	if !mine {
		// Whose a new task is, its model says; and opencode is never given a model of Antigravity's.
		var in struct{ Model antigravity.ModelRef }
		if json.Unmarshal(body, &in) != nil || in.Model.Provider != antigravity.Provider {
			r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
			return false
		}
		if model {
			agyAnswer(w, nil, antigravity.ErrOther)
			return true
		}
	}
	out, err := s.agyCall(r, seg, body)
	agyAnswer(w, out, err)
	return true
}

// agyCall makes the call. nil is an answer without a body.
func (s *server) agyCall(r *http.Request, seg []string, body []byte) (any, error) {
	bad := &antigravity.Refused{Status: http.StatusBadRequest, Message: "the request can't be read"}
	read := func(v any) bool { return json.Unmarshal(body, v) == nil }
	if len(seg) == 1 {
		var in antigravity.Draft
		if !read(&in) {
			return nil, bad
		}
		return result(s.agy.Create(in))
	}
	id, what := seg[1], strings.Join(seg[2:], "/")
	if len(seg) == 5 { // permission/{id}/reply
		what = "reply"
	}
	switch r.Method + " " + what {
	case "GET ":
		return result(s.agy.Get(id))
	case "PATCH ":
		var in antigravity.Change
		if !read(&in) {
			return nil, bad
		}
		return result(s.agy.Patch(id, in))
	case "DELETE ":
		return nil, s.agy.Delete(id)
	case "GET message":
		most, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		return result(s.agy.Messages(id, most))
	case "POST prompt":
		var in antigravity.Prompt
		if !read(&in) {
			return nil, bad
		}
		return nil, s.agy.Prompt(id, in)
	case "POST synthetic":
		var in struct{ Text string }
		if !read(&in) {
			return nil, bad
		}
		return nil, s.agy.Note(id, in.Text)
	case "POST interrupt":
		return nil, s.agy.Interrupt(id)
	case "POST model":
		var in struct{ Model antigravity.ModelRef }
		if !read(&in) {
			return nil, bad
		}
		return nil, s.agy.SetModel(id, in.Model)
	case "POST agent":
		var in struct{ Agent string }
		if !read(&in) {
			return nil, bad
		}
		return nil, s.agy.SetAgent(id, in.Agent)
	case "POST reply":
		var in struct{ Decision string }
		if !read(&in) {
			return nil, bad
		}
		return nil, s.agy.Reply(id, seg[3], in.Decision)
	default:
		return nil, &antigravity.Refused{Status: http.StatusConflict, Message: "Antigravity can't do this"}
	}
}

func result[T any](v T, err error) (any, error) { return v, err }

func agyAnswer(w http.ResponseWriter, out any, err error) {
	var no *antigravity.Refused
	switch {
	case errors.As(err, &no):
		writeJSON(w, no.Status, map[string]string{"message": no.Message})
	case err != nil:
		writeError(w, http.StatusInternalServerError, err)
	case out == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusOK, map[string]any{"data": out})
	}
}

// withAgy are the lists of opencode's that Antigravity's own go into.
var withAgy = []string{"/api/session", "/api/session/active", "/api/permission/request", "/api/model"}

func addsAgy(r *http.Request) bool {
	return r.Method == http.MethodGet && slices.Contains(withAgy, r.URL.Path)
}

// addAgy puts them there. The interface sorts what it gets by itself.
func (s *server) addAgy(resp *http.Response) error {
	if resp.StatusCode != http.StatusOK || !addsAgy(resp.Request) {
		return nil
	}
	var mine []any
	q := resp.Request.URL.Query()
	switch resp.Request.URL.Path {
	case "/api/session":
		if !q.Has("location[directory]") {
			return nil // the same tasks, by their repository
		}
		for _, t := range s.agy.List(q.Get("archived") == "true") {
			mine = append(mine, t)
		}
	case "/api/permission/request":
		for _, k := range s.agy.Asks() {
			mine = append(mine, k)
		}
	case "/api/model":
		s.freshenAntigravity()
		for _, m := range s.agy.Models() {
			mine = append(mine, m)
		}
	}
	active := s.agy.Active()
	if len(mine) == 0 && (resp.Request.URL.Path != "/api/session/active" || len(active) == 0) {
		return nil
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return fmt.Errorf("read opencode's answer: %w", err)
	}
	var whole map[string]json.RawMessage
	if json.Unmarshal(data, &whole) == nil {
		var next any
		if resp.Request.URL.Path == "/api/session/active" {
			all := map[string]json.RawMessage{}
			_ = json.Unmarshal(whole["data"], &all)
			for _, id := range active {
				all[id] = json.RawMessage(`{"type":"running"}`)
			}
			next = all
		} else {
			var all []json.RawMessage
			_ = json.Unmarshal(whole["data"], &all)
			for _, v := range mine {
				one, err := json.Marshal(v)
				if err != nil {
					return fmt.Errorf("write Antigravity's: %w", err)
				}
				all = append(all, one)
			}
			next = all
		}
		if whole["data"], err = json.Marshal(next); err != nil {
			return fmt.Errorf("write the list: %w", err)
		}
		if data, err = json.Marshal(whole); err != nil {
			return fmt.Errorf("write the list: %w", err)
		}
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	resp.Header.Set("Content-Length", strconv.Itoa(len(data)))
	return nil
}

// weave puts Antigravity's events between those of opencode's event stream.
type weave struct {
	http.ResponseWriter
	mu      sync.Mutex
	inside  bool // opencode's last write ended in the middle of an event
	waiting []byte
}

func (v *weave) Write(p []byte) (int, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	n, err := v.ResponseWriter.Write(p)
	if err != nil || n == 0 {
		return n, err
	}
	if v.inside = !bytes.HasSuffix(p, []byte("\n\n")); !v.inside && len(v.waiting) > 0 {
		_, err = v.ResponseWriter.Write(v.waiting)
		v.waiting = nil
	}
	return n, err
}

// Flush sends what was written. ReverseProxy flushes after each write.
func (v *weave) Flush() {
	v.mu.Lock()
	defer v.mu.Unlock()
	_ = http.NewResponseController(v.ResponseWriter).Flush()
}

func (v *weave) event(data []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	one := append(append([]byte("data: "), data...), "\n\n"...)
	if v.inside {
		v.waiting = append(v.waiting, one...)
		return
	}
	_, _ = v.ResponseWriter.Write(one)
	_ = http.NewResponseController(v.ResponseWriter).Flush()
}

// serveEvents is opencode's event stream with Antigravity's events in it.
func (s *server) serveEvents(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	events, stop := s.agy.Listen()
	v := &weave{ResponseWriter: w, inside: true} // nothing goes before opencode's first event
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case e, ok := <-events:
				if !ok { // it was too slow: the page connects again, and reads everything
					cancel()
					return
				}
				v.event(e)
			case <-ctx.Done():
				return
			}
		}
	}()
	defer func() { stop(); cancel(); <-done }() // nothing is written once this has returned
	s.proxy.serve(v, r.WithContext(ctx))
}
