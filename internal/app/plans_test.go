package app

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
)

const claudeSaid = `{"type":"control_response","response":{"subtype":"success","request_id":"hello","response":{}}}
{"type":"control_response","response":{"subtype":"success","request_id":"usage","response":{"subscription_type":"pro","rate_limits_available":true,"rate_limits":{"five_hour":{"utilization":56,"resets_at":"2026-12-31T22:40:00+00:00"},"seven_day":{"utilization":72,"resets_at":"2027-01-05T10:00:00+00:00"},"seven_day_opus":null}}}}
`

func TestPlanUsage(t *testing.T) {
	asked := 0
	s := testServer(t, serverConfig{
		Session: "s",
		Has:     func(context.Context, string) bool { return true },
		Run:     func(context.Context, string, string, ...string) (string, error) { return `{"loggedIn":true}`, nil },
		AskClaude: func(context.Context, string) ([]byte, error) {
			asked++
			return []byte(claudeSaid), nil
		},
	})
	var got struct{ Claude *planUsage }
	for range 2 {
		w := ask(t, s, http.MethodGet, "/api/app/plans", "")
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err, w.Body)
		}
	}
	p := got.Claude
	if p == nil || p.Plan != "pro" || len(p.Limits) != 2 || p.Limits[0] != (planLimit{"session", 56, "2026-12-31T22:40:00+00:00"}) || p.Limits[1].ID != "week" || p.Limits[1].Used != 72 {
		t.Fatalf("%+v", p)
	}
	if asked != 1 {
		t.Errorf("Claude Code ran %d times in a moment", asked)
	}
}

func TestPlanUsageThatIsntThere(t *testing.T) {
	for name, out := range map[string]string{
		"an older Claude Code": `{"type":"control_response","response":{"subtype":"error","request_id":"usage","error":"unsupported"}}`,
		"an API key":           `{"type":"control_response","response":{"request_id":"usage","response":{"rate_limits_available":false}}}`,
		"nothing":              "",
	} {
		if p, err := claudePlan([]byte(out)); err == nil {
			t.Errorf("%s: %+v", name, p)
		}
	}
}
