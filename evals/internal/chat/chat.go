// Package chat sends chat requests to an OpenAI-compatible server, as opencode
// does, and reads the answer's text and tool calls.
package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Client is one model on one server.
type Client struct {
	BaseURL string // ends in /v1
	Key     string // empty: none is sent
	Model   string
	HTTP    *http.Client
}

// Message is one message of a conversation.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolCall is a call as the protocol writes it.
type ToolCall struct {
	ID       string   `json:"id"`
	Type     string   `json:"type"`
	Function Function `json:"function"`
}

// Function is the tool and its arguments, which are JSON in a string.
type Function struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// Request is one turn.
type Request struct {
	Messages   []Message
	Tools      []json.RawMessage
	ToolChoice string // empty: the server's default, auto
	MaxTokens  int
	Stream     bool
}

// Answer is what the model said.
type Answer struct {
	Text         string // without its reasoning
	Calls        []ToolCall
	Finish       string // finish_reason
	PromptTokens int
	OutputTokens int
}

// StatusError is an answer that isn't 200.
type StatusError struct {
	Code int
	Body string
}

func (e *StatusError) Error() string { return fmt.Sprintf("HTTP %d: %s", e.Code, e.Body) }

// ErrMalformed is an answer that doesn't follow the protocol.
var ErrMalformed = errors.New("malformed answer")

// Complete sends the request and reads the whole answer.
func (c *Client) Complete(ctx context.Context, r Request) (Answer, error) {
	fields := map[string]any{"model": c.Model, "messages": r.Messages, "max_completion_tokens": r.MaxTokens}
	if len(r.Tools) > 0 {
		fields["tools"] = r.Tools
	}
	if r.ToolChoice != "" {
		fields["tool_choice"] = r.ToolChoice
	}
	if r.Stream {
		fields["stream"], fields["stream_options"] = true, map[string]any{"include_usage": true}
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return Answer{}, fmt.Errorf("chat: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return Answer{}, fmt.Errorf("chat: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if c.Key != "" {
		req.Header.Set("Authorization", "Bearer "+c.Key)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Answer{}, fmt.Errorf("chat: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return Answer{}, &StatusError{Code: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	if r.Stream {
		return readStream(resp.Body)
	}
	return readWhole(resp.Body)
}

type usage struct {
	Prompt     int `json:"prompt_tokens"`
	Completion int `json:"completion_tokens"`
}

func readWhole(r io.Reader) (Answer, error) {
	data, err := io.ReadAll(io.LimitReader(r, 16<<20))
	if err != nil {
		return Answer{}, fmt.Errorf("chat: %w", err)
	}
	var body struct {
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct {
				Content   string     `json:"content"`
				ToolCalls []ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage usage `json:"usage"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return Answer{}, fmt.Errorf("chat: %w: %w", ErrMalformed, err)
	}
	if len(body.Choices) != 1 {
		return Answer{}, fmt.Errorf("chat: %w: %d choices", ErrMalformed, len(body.Choices))
	}
	c := body.Choices[0]
	a := Answer{Text: c.Message.Content, Calls: c.Message.ToolCalls, Finish: c.Finish,
		PromptTokens: body.Usage.Prompt, OutputTokens: body.Usage.Completion}
	return a, a.check()
}

// readStream puts the pieces of a streamed answer together: a call's ID and
// name come once, its arguments in pieces, and its index says which call a
// piece belongs to.
func readStream(r io.Reader) (Answer, error) {
	var a Answer
	var text strings.Builder
	args := map[int]*strings.Builder{}
	done := false
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		data, ok := strings.CutPrefix(sc.Text(), "data:")
		if data = strings.TrimSpace(data); !ok || data == "" {
			continue
		}
		if data == "[DONE]" {
			done = true
			break
		}
		var chunk struct {
			Choices []struct {
				Finish string `json:"finish_reason"`
				Delta  struct {
					Content   string `json:"content"`
					ToolCalls []struct {
						Index    int      `json:"index"`
						ID       string   `json:"id"`
						Function Function `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *usage          `json:"usage"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return a, fmt.Errorf("chat: %w: %w", ErrMalformed, err)
		}
		if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
			return a, fmt.Errorf("chat: %w: the stream ended in an error: %s", ErrMalformed, chunk.Error)
		}
		if chunk.Usage != nil {
			a.PromptTokens, a.OutputTokens = chunk.Usage.Prompt, chunk.Usage.Completion
		}
		for _, c := range chunk.Choices {
			text.WriteString(c.Delta.Content)
			if c.Finish != "" {
				a.Finish = c.Finish
			}
			for _, tc := range c.Delta.ToolCalls {
				// A call starts right after the one before it.
				if tc.Index < 0 || tc.Index > len(a.Calls) {
					return a, fmt.Errorf("chat: %w: call %d came after %d calls", ErrMalformed, tc.Index, len(a.Calls))
				}
				if tc.Index == len(a.Calls) {
					a.Calls = append(a.Calls, ToolCall{Type: "function"})
					args[tc.Index] = &strings.Builder{}
				}
				call := &a.Calls[tc.Index]
				if tc.ID != "" {
					call.ID = tc.ID
				}
				call.Function.Name += tc.Function.Name
				_, _ = args[tc.Index].WriteString(tc.Function.Arguments) // a strings.Builder never fails
			}
		}
	}
	if err := sc.Err(); err != nil {
		return a, fmt.Errorf("chat: %w", err)
	}
	a.Text = text.String()
	for i := range a.Calls {
		a.Calls[i].Function.Arguments = args[i].String()
	}
	if !done {
		return a, fmt.Errorf("chat: %w: the stream stopped before its end", ErrMalformed)
	}
	return a, a.check()
}

// check refuses calls that can't be answered: without an ID, the result can't
// name its call.
func (a Answer) check() error {
	for i, c := range a.Calls {
		if c.ID == "" || c.Function.Name == "" {
			return fmt.Errorf("chat: %w: call %d has no ID or no name", ErrMalformed, i)
		}
	}
	return nil
}
