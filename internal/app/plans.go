package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// ---- how much of a subscription is used (D89). Claude Code says it when it is
// asked, without a question to a model, and with its own sign-in, which the app
// never sees. The other services tell this to their own programs only.

const (
	planFresh = time.Minute
	planWait  = 20 * time.Second
)

// planLimit is one window of a plan.
type planLimit struct {
	ID     string  `json:"id"`   // session, week, week-opus, week-sonnet
	Used   float64 `json:"used"` // percent
	Resets string  `json:"resets,omitempty"`
}

type planUsage struct {
	Plan   string      `json:"plan"` // pro, max, team
	Limits []planLimit `json:"limits"`
}

type plansCache struct {
	mu   sync.Mutex
	at   time.Time
	last *planUsage
}

// claudeAsk is what Claude Code is asked, in its own protocol: no message, so
// no model answers.
const claudeAsk = `{"type":"control_request","request_id":"hello","request":{"subtype":"initialize"}}
{"type":"control_request","request_id":"usage","request":{"subtype":"get_usage"}}
`

// askClaude runs Claude Code and gives it what it is asked. The person's hooks
// don't run for this.
func askClaude(ctx context.Context, dir string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--no-session-persistence", "--strict-mcp-config", "--settings", `{"disableAllHooks":true}`)
	cmd.Dir, cmd.Stdin = dir, strings.NewReader(claudeAsk)
	ownConsole(cmd)
	cmd.WaitDelay = 2 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	err := cmd.Run()
	return out.Bytes(), err //nolint:wrapcheck // never shown
}

// claudePlan reads the usage from what Claude Code wrote.
func claudePlan(out []byte) (*planUsage, error) {
	type window struct {
		Utilization *float64 `json:"utilization"`
		Resets      string   `json:"resets_at"`
	}
	for _, line := range bytes.Split(out, []byte("\n")) {
		var m struct {
			Type     string `json:"type"`
			Response struct {
				ID       string `json:"request_id"`
				Response struct {
					Plan      string `json:"subscription_type"`
					Available bool   `json:"rate_limits_available"`
					Limits    struct {
						Session *window `json:"five_hour"`
						Week    *window `json:"seven_day"`
						Opus    *window `json:"seven_day_opus"`
						Sonnet  *window `json:"seven_day_sonnet"`
					} `json:"rate_limits"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(line, &m) != nil || m.Type != "control_response" || m.Response.ID != "usage" {
			continue
		}
		v := m.Response.Response
		if !v.Available {
			return nil, errors.New("this sign-in has no plan limits")
		}
		p := &planUsage{Plan: v.Plan, Limits: []planLimit{}}
		for _, l := range []struct {
			id string
			w  *window
		}{{"session", v.Limits.Session}, {"week", v.Limits.Week}, {"week-opus", v.Limits.Opus}, {"week-sonnet", v.Limits.Sonnet}} {
			if l.w != nil && l.w.Utilization != nil {
				p.Limits = append(p.Limits, planLimit{ID: l.id, Used: *l.w.Utilization, Resets: l.w.Resets})
			}
		}
		if len(p.Limits) == 0 {
			return nil, errors.New("Claude Code gave no usage") //nolint:staticcheck,revive // ST1005: a name
		}
		return p, nil
	}
	return nil, errors.New("this Claude Code doesn't say: update it")
}

// plansHandler says how much of each plan is used. A plan that can't say is left out.
func (s *server) plansHandler(w http.ResponseWriter, r *http.Request) {
	c := &s.plans
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) > planFresh || r.URL.Query().Has("fresh") {
		ctx, cancel := context.WithTimeout(r.Context(), planWait)
		defer cancel()
		if s.has(ctx, "claude") && s.claudeSignedIn(ctx) {
			out, _ := s.askClaude(ctx, s.dir) // what it wrote says whether it answered
			p, err := claudePlan(out)
			if err == nil {
				c.last = p
			} else if ctx.Err() == nil {
				c.last = nil
			}
		} else {
			c.last = nil
		}
		c.at = time.Now()
	}
	writeJSON(w, http.StatusOK, map[string]*planUsage{"claude": c.last})
}
