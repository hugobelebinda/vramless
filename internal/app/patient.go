package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"sync"
	"time"
)

// answerWithin is how long a call to the app may take before the window is told
// to ask again. macOS gives up on a request that hasn't been answered after a
// minute, and a folder dialog or a GPU that turns off can take longer.
const answerWithin = 20 * time.Second

// patience holds the calls that are still running.
type patience struct {
	mu    sync.Mutex
	calls map[string]*call
}

// call is one call's answer, kept until the window takes it.
type call struct {
	done   chan struct{} // closed when the answer is whole
	header http.Header
	code   int
	body   bytes.Buffer
}

func (c *call) Header() http.Header { return c.header }

func (c *call) WriteHeader(code int) {
	if c.code == 0 {
		c.code = code
	}
}

func (c *call) Write(p []byte) (int, error) {
	c.WriteHeader(http.StatusOK)
	return c.body.Write(p)
}

// patiently answers with what serve does, or, when that takes longer than
// within, with 202 {"wait":"<id>"}: the answer is then at /api/app/wait?id=<id>.
// The call isn't cut off when the window stops waiting for it.
func (p *patience) patiently(w http.ResponseWriter, r *http.Request, within time.Duration, serve http.HandlerFunc) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJSONBody+1))
	if err != nil {
		writeError(w, http.StatusRequestEntityTooLarge, errors.New("the request is too large"))
		return
	}
	own := r.Clone(context.WithoutCancel(r.Context()))
	own.Body = io.NopCloser(bytes.NewReader(body))
	c := &call{done: make(chan struct{}), header: http.Header{}}
	go func() {
		defer close(c.done)
		serve(c, own)
	}()
	p.finish(w, r, c, within)
}

func (p *patience) finish(w http.ResponseWriter, r *http.Request, c *call, within time.Duration) {
	slow := time.NewTimer(within)
	defer slow.Stop()
	select {
	case <-c.done:
		maps.Copy(w.Header(), c.header)
		if c.code == 0 {
			c.code = http.StatusOK
		}
		w.WriteHeader(c.code)
		_, _ = w.Write(c.body.Bytes()) // the window may be gone
	case <-slow.C:
		id, err := randomHex(16)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		p.mu.Lock()
		if p.calls == nil {
			p.calls = map[string]*call{}
		}
		p.calls[id] = c
		p.mu.Unlock()
		writeJSON(w, http.StatusAccepted, map[string]string{"wait": id})
	case <-r.Context().Done(): // the window is gone; the call goes on
	}
}

// has reports whether an answer is kept here under this id.
func (p *patience) has(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[id] != nil
}

// wait answers GET /api/app/wait?id=<id>.
func (p *patience) wait(w http.ResponseWriter, r *http.Request, within time.Duration) {
	id := r.URL.Query().Get("id")
	p.mu.Lock()
	c := p.calls[id]
	delete(p.calls, id)
	p.mu.Unlock()
	if c == nil {
		writeError(w, http.StatusNotFound, errors.New("there is no such call"))
		return
	}
	p.finish(w, r, c, within)
}
