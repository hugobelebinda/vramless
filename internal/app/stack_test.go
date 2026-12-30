package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

type fakeStack struct {
	noStack
	saved []SetupChange
	team  []TeamChange
	fail  error
	fresh bool
}

func (f *fakeStack) Setup(context.Context) (Setup, error) { return Setup{Region: "us-west-2"}, nil }
func (f *fakeStack) Scores(_ context.Context, fresh bool) (Scores, error) {
	f.fresh = fresh
	return Scores{}, nil
}
func (f *fakeStack) Save(ctx context.Context, c SetupChange) error {
	if _, limited := ctx.Deadline(); !limited {
		return errors.New("a save must end")
	}
	f.saved = append(f.saved, c)
	return f.fail
}

func (f *fakeStack) Teams(context.Context) ([]Team, error) { return []Team{{Stack: "dev"}}, nil }
func (f *fakeStack) Join(ctx context.Context, c TeamChange) error {
	if _, limited := ctx.Deadline(); !limited {
		return errors.New("a save must end")
	}
	f.team = append(f.team, c)
	return f.fail
}

func newStackServer(t *testing.T, c serverConfig) *server {
	t.Helper()
	c.HostPort, c.Key, c.Session, c.OcURL, c.PrefsDir, c.GPU, c.UI = testHostPort, "k", "s", "http://127.0.0.1:1", t.TempDir(), noopGPU{}, fstest.MapFS{}
	return newServer(c)
}

func TestSetupRoutes(t *testing.T) {
	t.Parallel()
	f := &fakeStack{}
	s := newStackServer(t, serverConfig{Stack: f})
	for _, c := range []struct {
		method, path, body string
		want               int
	}{
		{http.MethodGet, "/api/app/setup", "", 200},
		{http.MethodPut, "/api/app/setup", `{"region":"us-west-2","gpu":true,"idle":15,"start":true}`, 200},
		{http.MethodPut, "/api/app/setup", `{"regoin":"us-west-2"}`, 400},
		{http.MethodPost, "/api/app/setup", `{}`, 405},
		{http.MethodGet, "/api/app/scores?fresh", "", 200},
		{http.MethodPost, "/api/app/scores", "", 405},
		{http.MethodGet, "/api/app/teams", "", 200},
		{http.MethodPost, "/api/app/team", `{"stack":"dev","region":"us-west-2","context":"512K","username":"bob","start":true}`, 200},
		{http.MethodPost, "/api/app/team", `{"stak":"dev"}`, 400},
		{http.MethodGet, "/api/app/team", "", 405},
		{http.MethodGet, "/api/app/usage?days=14", "", 409}, // this stack has none
		{http.MethodGet, "/api/app/usage?days=0", "", 400},
		{http.MethodGet, "/api/app/usage?days=91", "", 400},
		{http.MethodGet, "/api/app/usage", "", 400},
		{http.MethodGet, "/api/app/folder", "", 405},
		{http.MethodPost, "/api/app/folder", "", 501},
	} {
		if w := ask(t, s, c.method, c.path, c.body); w.Code != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.method, c.path, w.Code, w.Body, c.want)
		}
	}
	if len(f.saved) != 1 || !f.saved[0].Start || !f.fresh {
		t.Errorf("saved %+v, fresh %v", f.saved, f.fresh)
	}
	if len(f.team) != 1 || f.team[0].Context != "512K" || !f.team[0].Start {
		t.Errorf("joined %+v", f.team)
	}
	f.fail = errors.New("sign in to AWS")
	if w := ask(t, s, http.MethodPut, "/api/app/setup", `{"gpu":true}`); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "sign in to AWS") {
		t.Errorf("a failed save: %d %s", w.Code, w.Body)
	}
}

func TestFolderAndProfile(t *testing.T) {
	t.Parallel()
	picked, dir := "", t.TempDir()
	var profiles []string
	s := newStackServer(t, serverConfig{
		PickFolder: func(context.Context) (string, error) { return picked, nil },
		UseProfile: func(name string) { profiles = append(profiles, name) },
	})
	for _, picked = range []string{"", dir} {
		var got struct{ Folder string }
		decodeJSON(t, ask(t, s, http.MethodPost, "/api/app/folder", "").Body.String(), &got)
		if got.Folder != picked {
			t.Errorf("folder %q, want %q", got.Folder, picked)
		}
	}
	for _, name := range []string{"work", "work", ""} {
		if w := ask(t, s, http.MethodPut, "/api/app/prefs", body(t, Prefs{Access: accessAsk, Effort: "high", Profile: name})); w.Code != http.StatusOK {
			t.Fatalf("prefs: %d %s", w.Code, w.Body)
		}
	}
	if strings.Join(profiles, ",") != "work," {
		t.Errorf("profiles used: %q, want one call for each change", profiles)
	}
	for _, bad := range []Prefs{{Access: accessAsk, Effort: "high; rm"}, {Access: accessAsk, Effort: "high", Profile: "a\nb"}} {
		if w := ask(t, s, http.MethodPut, "/api/app/prefs", body(t, bad)); w.Code != http.StatusBadRequest {
			t.Errorf("%+v was saved: %d", bad, w.Code)
		}
	}
}

func TestTheProxyFollowsARestart(t *testing.T) {
	t.Parallel()
	p := newOcProxy("http://127.0.0.1:1", "old", nil)
	p.use("http://127.0.0.1:2", "new")
	if to := p.target.Load(); to.base.Host != "127.0.0.1:2" || to.password != "new" {
		t.Errorf("target %+v", to)
	}
}

func TestWaitIdleEndsWithTheApp(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	p := &opencodeProc{url: "http://127.0.0.1:1", exited: make(chan struct{})}
	if p.waitIdle(ctx) {
		t.Error("an opencode that doesn't answer counts as idle")
	}
}

func (f *fakeStack) Answered(_ context.Context, session string) ([]Answered, error) {
	if session != "ses_1" {
		return nil, nil
	}
	return []Answered{{At: 1, Until: 2, Backend: "bedrock", Model: "ergo", Reason: "cold"}}, nil
}

func TestAnsweredRoute(t *testing.T) {
	t.Parallel()
	s := newStackServer(t, serverConfig{Stack: &fakeStack{}})
	for task, want := range map[string]string{
		"ses_1": `[{"at":1,"until":2,"backend":"bedrock","model":"ergo","reason":"cold"}]`, "ses_2": "[]",
	} {
		if w := ask(t, s, http.MethodGet, "/api/app/answered?task="+task, ""); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
			t.Errorf("%s: %d %s", task, w.Code, w.Body)
		}
	}
	if w := ask(t, s, http.MethodGet, "/api/app/answered?task=a%20b", ""); w.Code != http.StatusBadRequest {
		t.Errorf("not an id: %d", w.Code)
	}
}

func TestNotifyRoute(t *testing.T) {
	t.Parallel()
	var got []string
	s := newStackServer(t, serverConfig{Notify: func(_ context.Context, title, body string) error {
		got = append(got, title+"|"+body)
		return nil
	}})
	long := strings.Repeat("é", 300)
	for in, want := range map[string]int{`{"title":"Fix","body":"` + long + `"}`: 204, `{"body":"no title"}`: 400} {
		if w := ask(t, s, http.MethodPost, "/api/app/notify", in); w.Code != want {
			t.Errorf("%.20s: %d, want %d", in, w.Code, want)
		}
	}
	if len(got) != 1 || got[0] != "Fix|"+strings.Repeat("é", maxNotice)+"…" {
		t.Errorf("shown: %q", got)
	}
	if w := ask(t, newStackServer(t, serverConfig{}), http.MethodPost, "/api/app/notify", `{"title":"x"}`); w.Code != http.StatusNotImplemented {
		t.Errorf("without notifications: %d", w.Code)
	}
}
