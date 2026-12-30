package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func call(id, name, args string) ToolCall {
	return ToolCall{ID: id, Type: "function", Function: Function{Name: name, Arguments: args}}
}

func sse(events ...string) string {
	return "data: " + strings.Join(events, "\n\ndata: ") + "\n\n"
}

func TestReadStream(t *testing.T) {
	const (
		first  = `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":""}}]}}]}`
		piece1 = `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":"}}]}}]}`
		piece2 = `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"é\"}"}}]}}]}`
		second = `{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"b","function":{"name":"glob","arguments":"{}"}}]}}]}`
		finish = `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`
		usage  = `{"choices":[],"usage":{"prompt_tokens":40,"completion_tokens":12}}`
		done   = `[DONE]`
	)
	got, err := readStream(strings.NewReader(": a comment\n\n" + sse(`{"choices":[{"delta":{"role":"assistant","content":"I'll "}}]}`,
		`{"choices":[{"delta":{"content":"look."}}]}`, first, piece1, piece2, second, finish, usage, done)))
	want := Answer{Text: "I'll look.", Calls: []ToolCall{call("a", "read", `{"path":"é"}`), call("b", "glob", "{}")},
		Finish: "tool_calls", PromptTokens: 40, OutputTokens: 12}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v\nwant %+v", got, err, want)
	}

	for name, body := range map[string]string{
		"it stops early":         sse(first, piece1),
		"an error inside":        sse(first, `{"error":{"message":"out of memory"}}`, done),
		"not JSON":               sse("hello", done),
		"a call without its ID":  sse(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"read","arguments":"{}"}}]}}]}`, done),
		"a call that skips ones": sse(`{"choices":[{"delta":{"tool_calls":[{"index":3,"id":"a","function":{"name":"read"}}]}}]}`, done),
		"nothing":                "",
	} {
		if _, err := readStream(strings.NewReader(body)); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v, want %v", name, err, ErrMalformed)
		}
	}
}

func TestComplete(t *testing.T) {
	var sent map[string]any
	answer, status := `{"choices":[{"finish_reason":"stop","message":{"content":"Hi."}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`, http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = map[string]any{"path": r.URL.Path, "auth": r.Header.Get("Authorization")}
		_ = json.NewDecoder(r.Body).Decode(&sent)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer srv.Close()
	c := Client{BaseURL: srv.URL + "/v1", Model: "m", HTTP: srv.Client()}

	got, err := c.Complete(t.Context(), Request{Messages: []Message{{Role: "user", Content: "Hi"}}, MaxTokens: 5})
	if want := (Answer{Text: "Hi.", Finish: "stop", PromptTokens: 3, OutputTokens: 2}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	if sent["path"] != "/v1/chat/completions" || sent["auth"] != "" || sent["max_completion_tokens"] != 5.0 {
		t.Errorf("sent %v", sent)
	}
	// What isn't asked for isn't sent: a server may treat it differently.
	for _, k := range []string{"tools", "tool_choice", "stream", "temperature"} {
		if v, ok := sent[k]; ok {
			t.Errorf("sent %s: %v", k, v)
		}
	}

	c.Key = "k"
	if _, err := c.Complete(t.Context(), Request{Tools: []json.RawMessage{[]byte(`{"type":"function"}`)}, ToolChoice: "required"}); err != nil {
		t.Error(err)
	}
	if sent["auth"] != "Bearer k" || sent["tool_choice"] != "required" || len(sent["tools"].([]any)) != 1 {
		t.Errorf("sent %v", sent)
	}

	answer = `{"choices":[]}`
	if _, err := c.Complete(t.Context(), Request{}); !errors.Is(err, ErrMalformed) {
		t.Errorf("no choice: err = %v", err)
	}
	answer, status = "no such model\n", http.StatusNotFound
	var refused *StatusError
	if _, err := c.Complete(t.Context(), Request{}); !errors.As(err, &refused) || refused.Code != 404 || refused.Body != "no such model" {
		t.Errorf("a refusal: err = %v", err)
	}
}
