// Package acp speaks the Agent Client Protocol: JSON-RPC 2.0, one message a
// line, with a coding agent that runs as a program (https://agentclientprotocol.com).
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// longestLine is the most one message may take: a picture or a file's text can
// be in it.
const longestLine = 64 << 20

// The codes an agent answers with that the app looks for.
const (
	CodeSignIn    = -32000 // it needs a sign-in
	CodeNoSession = -32002 // it doesn't know the session
	codeNoMethod  = -32601
)

// ErrClosed is the error of a call whose agent has ended.
var ErrClosed = errors.New("the agent has ended")

// Error is what the other side answered instead of a result.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// IsCode reports whether err is the agent's answer with this code.
func IsCode(err error, code int) bool {
	var e *Error
	return errors.As(err, &e) && e.Code == code
}

// Handler takes what the agent sends by itself. Both are called in the order
// the agent wrote, so neither may wait; an answer to Ask can come later.
type Handler struct {
	Notify func(method string, params json.RawMessage)
	Ask    func(method string, params json.RawMessage, reply func(result any)) bool // false: there is no such method
}

// Conn is the line to one agent.
type Conn struct {
	h       Handler
	writing sync.Mutex
	w       io.Writer
	mu      sync.Mutex
	last    int64
	waiting map[int64]chan message
	done    chan struct{}
}

type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

// New reads the agent's messages from r until it ends, and writes to w.
func New(r io.Reader, w io.Writer, h Handler) *Conn {
	c := &Conn{h: h, w: w, waiting: map[int64]chan message{}, done: make(chan struct{})}
	go c.read(r)
	return c
}

// Done is closed when the agent has ended.
func (c *Conn) Done() <-chan struct{} { return c.done }

func (c *Conn) read(r io.Reader) {
	defer close(c.done)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), longestLine)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		var m message
		if len(line) == 0 || line[0] != '{' || json.Unmarshal(line, &m) != nil {
			continue // a line for people: agents print one now and then
		}
		switch {
		case m.Method != "" && len(m.ID) > 0:
			c.asked(m)
		case m.Method != "":
			if c.h.Notify != nil {
				c.h.Notify(m.Method, bytes.Clone(m.Params))
			}
		default:
			c.answered(m)
		}
	}
}

func (c *Conn) asked(m message) {
	id := bytes.Clone(m.ID)
	var once sync.Once
	reply := func(result any) {
		once.Do(func() {
			out := message{ID: id}
			var err error
			if out.Result, err = json.Marshal(result); err != nil {
				out.Error = &Error{Code: -32603, Message: "the answer can't be written"}
			}
			go func() { _ = c.write(out) }() // the reader must not wait for an agent that is writing itself
		})
	}
	if c.h.Ask == nil || !c.h.Ask(m.Method, bytes.Clone(m.Params), reply) {
		once.Do(func() {
			out := message{ID: id, Error: &Error{Code: codeNoMethod, Message: "method not found: " + m.Method}}
			go func() { _ = c.write(out) }()
		})
	}
}

func (c *Conn) answered(m message) {
	var id int64
	if json.Unmarshal(m.ID, &id) != nil {
		return
	}
	m.Result = bytes.Clone(m.Result)
	c.mu.Lock()
	to := c.waiting[id]
	delete(c.waiting, id)
	c.mu.Unlock()
	if to != nil {
		to <- m
	}
}

func (c *Conn) write(m message) error {
	m.Version = "2.0"
	data, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("write to the agent: %w", err)
	}
	c.writing.Lock()
	defer c.writing.Unlock()
	if _, err := c.w.Write(append(data, '\n')); err != nil {
		return ErrClosed
	}
	return nil
}

// Notify sends a message that has no answer.
func (c *Conn) Notify(method string, params any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("write to the agent: %w", err)
	}
	return c.write(message{Method: method, Params: data})
}

// Call asks the agent, and reads its answer into out.
func (c *Conn) Call(ctx context.Context, method string, params, out any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("write to the agent: %w", err)
	}
	to := make(chan message, 1)
	c.mu.Lock()
	c.last++
	id := c.last
	c.waiting[id] = to
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
	}()
	if err := c.write(message{ID: json.RawMessage(fmt.Sprint(id)), Method: method, Params: data}); err != nil {
		return err
	}
	var m message
	select {
	case m = <-to:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		select { // it may have answered with its last words
		case m = <-to:
		default:
			return ErrClosed
		}
	}
	if m.Error != nil {
		return m.Error
	}
	if out == nil || len(m.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(m.Result, out); err != nil {
		return fmt.Errorf("the agent's answer to %s: %w", method, err)
	}
	return nil
}
