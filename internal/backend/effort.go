package backend

import (
	"bytes"
	"encoding/json"
	"slices"
)

// KeepEffort returns a request's body without its reasoning_effort when that
// isn't one of efforts, so that the model thinks as much as it does by itself.
// A request can carry another model's effort: opencode sets the one of the
// model it asked for, and some models fail on a word they don't know. With nil
// efforts, a model nothing is known about, the body is returned as it is.
func KeepEffort(body []byte, efforts []string) []byte {
	if efforts == nil || !bytes.Contains(body, []byte(`"reasoning_effort"`)) {
		return body
	}
	var req map[string]json.RawMessage
	if json.Unmarshal(body, &req) != nil {
		return body // the backend says what is wrong with it
	}
	raw, ok := req["reasoning_effort"]
	var effort string
	if !ok || json.Unmarshal(raw, &effort) == nil && slices.Contains(efforts, effort) {
		return body
	}
	delete(req, "reasoning_effort")
	out, err := json.Marshal(req)
	if err != nil {
		return body
	}
	return out
}
