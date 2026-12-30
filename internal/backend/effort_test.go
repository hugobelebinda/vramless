package backend

import "testing"

func TestKeepEffort(t *testing.T) {
	const medium = `{"model":"m","reasoning_effort":"medium","messages":[{"role":"user","content":"a <b> \"reasoning_effort\""}]}`
	const without = `{"messages":[{"role":"user","content":"a \u003cb\u003e \"reasoning_effort\""}],"model":"m"}`
	const quoted = `{"model":"m","messages":[{"role":"user","content":"x"}],"x":"reasoning_effort", "y":{"reasoning_effort":"medium"}}`
	for _, c := range []struct {
		name, body, want string
		efforts          []string
	}{
		{"one the model has", medium, medium, []string{"low", "medium"}},
		{"one it doesn't have", medium, without, []string{"low", "high"}},
		{"a model without any", medium, without, []string{}},
		{"an unknown model", medium, medium, nil},
		{"only inside something else", quoted, quoted, []string{}},
		{"not JSON", `"reasoning_effort"`, `"reasoning_effort"`, []string{}},
	} {
		if got := string(KeepEffort([]byte(c.body), c.efforts)); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}
