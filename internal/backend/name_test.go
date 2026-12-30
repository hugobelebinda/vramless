package backend

import (
	"encoding/json"
	"strings"
	"testing"
)

// As opencode 2.5.1 and 2.6.7 write it.
const prompt = "Be brief.\n\n# Your Model\n- Name: muse-glimmer-1.5-premium-512k\n- Provider ID: vramless\n- Model ID: muse-glimmer-1.5-premium\n# Code Mode\n\nThe \"tools\" <below>."

func chat(t *testing.T, messages ...map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"model": "muse-glimmer-1.5-premium", "messages": messages, "temperature": 0.10})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestNameModel(t *testing.T) {
	system := map[string]any{"role": "system", "content": prompt}
	parts := map[string]any{"role": "system", "content": []map[string]any{{"type": "text", "text": prompt}}}
	quoted := map[string]any{"role": "user", "content": prompt}
	for name, messages := range map[string][]map[string]any{
		"text":          {system, quoted},
		"parts":         {parts, quoted},
		"second system": {{"role": "system", "content": "Hello."}, system, quoted},
	} {
		body := chat(t, messages...)
		got := string(NameModel(body, `Amazon "Ergo" $1`, "ergo"))
		// The first occurrence alone: what the person quotes stays.
		want := strings.Replace(string(body), "- Name: muse-glimmer-1.5-premium-512k", `- Name: Amazon \"Ergo\" $1`, 1)
		want = strings.Replace(want, "- Model ID: muse-glimmer-1.5-premium", "- Model ID: ergo", 1)
		if got != want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, want)
		}
	}
	for name, body := range map[string][]byte{
		"only quoted":    chat(t, map[string]any{"role": "system", "content": "Hello."}, quoted),
		"another prompt": chat(t, map[string]any{"role": "system", "content": "# Your Model\nIs good."}),
		"not JSON":       []byte("# Your Model"),
	} {
		if got := NameModel(body, "Ergo", "ergo"); string(got) != string(body) {
			t.Errorf("%s: changed to %s", name, got)
		}
	}
}
