package backend

import (
	"bytes"
	"encoding/json"
	"regexp"
)

// yourModel is where opencode's system prompt tells the model who it is, as the
// text is in a JSON string. The names end at the line's end or the string's.
var yourModel = regexp.MustCompile(`(# Your Model\\n- Name: )(?:[^"\\]|\\[^n])*(\\n- Provider ID: (?:[^"\\]|\\[^n])*\\n- Model ID: )(?:[^"\\]|\\[^n])*`)

// NameModel returns a chat request's body with the name and ID that opencode's
// system prompt gives the model replaced: opencode writes the model it asked
// for, and another one that answers would say it is that one. Only the system
// messages at the start are looked at, and every other byte is kept. A body
// without that part is returned as it is.
func NameModel(body []byte, name, id string) []byte {
	if !bytes.Contains(body, []byte("# Your Model")) {
		return body
	}
	var req struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if json.Unmarshal(body, &req) != nil {
		return body // the backend says what is wrong with it
	}
	for _, raw := range req.Messages {
		var m struct {
			Role string `json:"role"`
		}
		if json.Unmarshal(raw, &m) != nil || m.Role != "system" && m.Role != "developer" {
			return body
		}
		at := yourModel.FindSubmatchIndex(raw)
		if at == nil {
			continue
		}
		named := bytes.Join([][]byte{raw[:at[3]], inString(name), raw[at[4]:at[5]], inString(id), raw[at[1]:]}, nil)
		return bytes.Replace(body, raw, named, 1)
	}
	return body
}

// inString is s as it is written inside a JSON string.
func inString(s string) []byte {
	b, _ := json.Marshal(s) // a string always has a JSON form
	return b[1 : len(b)-1]
}
