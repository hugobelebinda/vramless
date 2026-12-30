package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/catalog"
	"github.com/momoElbn/vramless/internal/config"
	"github.com/momoElbn/vramless/internal/team"
	"github.com/momoElbn/vramless/models"
)

// bobsApp is the app on Bob's computer, where nothing is set up, in the
// account where Alice made a team on dev.
func bobsApp(t *testing.T) (alice, bob *harness, g *stackGPU, fs *fakeStart) {
	t.Helper()
	alice, bob = aliceAndBob(t)
	g, fs = newTestGPU(t, on(bob))
	return alice, bob, g, fs
}

func joining(change func(*app.TeamChange)) app.TeamChange {
	c := app.TeamChange{Stack: "dev", Region: testRegion, Context: "512K", Username: " Bob ", Fallback: "ergo", Hybrid: "off", Start: true}
	if change != nil {
		change(&c)
	}
	return c
}

// runs has the app's `vramless up` and `vramless down` do their work here.
func runs(t *testing.T, h *harness, fs *fakeStart, i int) {
	t.Helper()
	waitGPU(t, "the command", func() bool { return fs.count() > i })
	args, cmd := fs.args(i), newUpCmd(h.load, h.env)
	if args[0] == "down" {
		cmd = newDownCmd(h.env)
	}
	if out, err := h.run(cmd, "", args[1:]...); err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	fs.proc(i).release <- nil
	waitGPU(t, "its end", fs.proc(i).finished)
}

func TestAppFindsTheTeam(t *testing.T) {
	alice, _, g, _ := bobsApp(t)
	teams, err := g.Teams(t.Context())
	if err != nil || len(teams) != 1 {
		t.Fatalf("teams = %+v, %v", teams, err)
	}
	v := teams[0]
	if v.Stack != "dev" || v.Region != testRegion || v.Name != "Qwen4 35B-A3B" || v.GPU != "RTX PRO 6000" || !v.On || v.Member || v.Current || v.Username != "bob" {
		t.Errorf("team = %+v", v)
	}
	if !slices.Equal(v.Connected, []string{"alice"}) || !slices.Equal(v.Fits, []string{"1M", "512K"}) {
		t.Errorf("connected %v, fits %v", v.Connected, v.Fits)
	}

	fill(t, alice, 1)
	if teams, err = g.Teams(t.Context()); err != nil || !slices.Equal(teams[0].Fits, []string{"512K"}) {
		t.Errorf("one place left: %+v, %v", teams, err)
	}
	err = g.Join(t.Context(), joining(func(c *app.TeamChange) { c.Context = "1M" }))
	if err == nil || !strings.Contains(err.Error(), "512K fits") {
		t.Errorf("joined with 1M: %v", err)
	}
	last := team.Member{UserID: "last", Username: "last", Context: team.Context512K}
	if res, err := teamStore(alice).Join(t.Context(), last, currentCapacity("qwen4-35b-team-1m")); err != nil || !res.Admitted {
		t.Fatalf("%+v, %v", res, err)
	}
	if err := g.Join(t.Context(), joining(nil)); err == nil || !strings.Contains(err.Error(), "full now") {
		t.Errorf("joined a full team: %v", err)
	}
}

func TestAppTellsOfATeamOnANewerModel(t *testing.T) {
	_, bob, _, _ := bobsApp(t)
	cat, err := models.Load()
	if err != nil {
		t.Fatal(err)
	}
	cat.Models = slices.DeleteFunc(cat.Models, func(m catalog.Model) bool { return m.Tier == catalog.TierTeam })
	bob.load = func() (*catalog.Catalog, error) { return cat, nil }
	g, _ := newTestGPU(t, bob)
	teams, err := g.Teams(t.Context())
	if err != nil || len(teams) != 1 || !strings.Contains(teams[0].Problem, "Update Vramless") || teams[0].Stack != "dev" {
		t.Errorf("teams = %+v, %v", teams, err)
	}
}

func TestAppJoinsTheTeam(t *testing.T) {
	_, bob, g, fs := bobsApp(t)
	if err := g.Join(t.Context(), joining(func(c *app.TeamChange) { c.Hybrid = "ergo" })); err != nil {
		t.Fatal(err)
	}
	s := bob.config().Stacks["dev"]
	if !s.IsTeam() || s.Team == nil || s.Team.Username != "Bob" || s.Team.Context != int(team.Context512K) || s.Fallback != "ergo" || s.Hybrid != "ergo" || s.ColdPolicy != config.ColdFallback {
		t.Fatalf("stack = %+v, team %+v", s, s.Team)
	}
	if st := g.Status(t.Context()); st.State != "starting" {
		t.Errorf("while it connects: %+v", st)
	}
	runs(t, bob, fs, 0)
	reserves(t, bob, "Bob", team.Context512K)
	waitGPU(t, "the GPU", func() bool { st := g.Status(t.Context()); return st.State == "ready" && st.Team == "connected" })
	v, err := g.Setup(t.Context())
	if err != nil || !v.Team || v.Own != nil || !v.Deployed {
		t.Errorf("setup = %+v, %v", v, err)
	}
	teams, err := g.Teams(t.Context())
	if err != nil || !teams[0].Current || !teams[0].Member || teams[0].Context != "512K" || !slices.Equal(teams[0].Connected, []string{"alice"}) {
		t.Errorf("teams = %+v, %v", teams, err)
	}

	// Another context, and no frontier model: up does it, as the person is connected.
	user := s.Team.User
	if err := g.Join(t.Context(), joining(func(c *app.TeamChange) { c.Context, c.Fallback, c.Start = "1M", "off", false })); err != nil {
		t.Fatal(err)
	}
	runs(t, bob, fs, 1)
	reserves(t, bob, "Bob", team.Context1M)
	if s := bob.config().Stacks["dev"]; s.Team.User != user || s.Fallback != "off" || s.ColdPolicy != config.ColdWait {
		t.Errorf("stack = %+v, team %+v", s, s.Team)
	}

	// Stop disconnects: the GPU stays on for Alice, and opening the app again
	// doesn't bring this person back.
	stopped := make(chan error, 1)
	go func() { stopped <- g.Stop(t.Context()) }()
	runs(t, bob, fs, 2)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
	if st := g.Status(t.Context()); st.State != "off" || st.Team != "away" {
		t.Errorf("disconnected: %+v", st)
	}
	if err := g.keepGateway(t.Context(), false); err != nil || bob.env.services(bob.home).Installed("dev") {
		t.Errorf("connected again by itself: %v", err)
	}
	if bob.group().Desired != 1 {
		t.Error("Stop turned the team's GPU off")
	}
}

func TestAppClosingItsWindowLeavesTheTeamForAWhile(t *testing.T) {
	alice, bob, g, fs := bobsApp(t)
	if err := g.Join(t.Context(), joining(nil)); err != nil {
		t.Fatal(err)
	}
	runs(t, bob, fs, 0)
	if err := g.closeGateway(t.Context()); err != nil || bob.env.services(bob.home).Installed("dev") {
		t.Fatalf("the gateway runs without the app: %v", err)
	}
	again, _ := newTestGPU(t, bob)
	if err := again.keepGateway(t.Context(), false); err != nil || !bob.env.services(bob.home).Installed("dev") {
		t.Fatalf("not connected again: %v", err)
	}

	// Teammates may have taken the place meanwhile.
	if err := again.closeGateway(t.Context()); err != nil {
		t.Fatal(err)
	}
	goOffline(bob, team.DefaultHeartbeatAfter*2)
	fill(t, alice, -team.Context1M.Units()) // Alice is away too, and so is her 1M
	last, _ := newTestGPU(t, bob)
	if err := last.keepGateway(t.Context(), false); err == nil || bob.env.services(bob.home).Installed("dev") {
		t.Fatalf("connected to a full GPU: %v", err)
	}
	if st := last.Status(t.Context()); st.Team != "away" || !strings.Contains(st.Problem, "filled up") {
		t.Errorf("status = %+v", st)
	}
}

// With a team on dev, a GPU of one's own is another stack: the app moves to it,
// back to the team, and remembers which.
func TestAppMovesBetweenTheTeamAndOnesOwnGPU(t *testing.T) {
	_, bob, _, _ := bobsApp(t)
	bob.load = models.Load
	g, fs := newTestGPU(t, bob)
	own := choice(func(c *app.SetupChange) { c.Region = testRegion })
	saved := make(chan error, 1)
	go func() { saved <- g.Save(t.Context(), own) }()
	waitGPU(t, "init", func() bool { return fs.count() == 1 })
	if args := strings.Join(fs.args(0), " "); !strings.HasPrefix(args, "init --stack solo-bob ") {
		t.Errorf("ran %s", args)
	}
	fs.proc(0).release <- nil
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if cfg := bob.config(); len(cfg.Stacks) != 1 || cfg.Stacks["solo-bob"].IsTeam() || g.which() != "solo-bob" {
		t.Fatalf("stacks = %+v, on %q", cfg.Stacks, g.which())
	}

	if err := g.Join(t.Context(), joining(func(c *app.TeamChange) { c.Start = false })); err != nil {
		t.Fatal(err)
	}
	reopened, fs := newTestGPU(t, bob)
	v, err := reopened.Setup(t.Context())
	if err != nil || v.Stack != "dev" || !v.Team || v.Own == nil || v.Own.Model != own.Model || v.Own.Region != testRegion || v.Own.Deployed {
		t.Errorf("setup = %+v, own %+v, %v", v, v.Own, err)
	}
	if listen := bob.config().Stacks["dev"].Gateway.Listen; listen == bob.config().Stacks["solo-bob"].Gateway.Listen {
		t.Errorf("both gateways are on %s", listen)
	}

	// And back: the team is left first.
	if err := reopened.Save(t.Context(), own); err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(fs.args(0), " "); args != "down --stack dev" || reopened.which() != "solo-bob" {
		t.Errorf("ran %s, on %q", args, reopened.which())
	}
	fs.proc(0).release <- nil
	waitGPU(t, "its end", fs.proc(0).finished)
	if s := bob.config().Stacks["dev"]; s.Team == nil {
		t.Error("the membership is gone from the config")
	}
}

func TestAppAsksWhoseGPUItIs(t *testing.T) {
	alice := newHarness(t)
	alice.load, alice.env.login = gpuCatalog(t), "alice"
	copiesWeights(alice)
	on(alice).mustUp("--yes", "--no-code")
	bob := newComputer(t, alice)
	bob.load, bob.env.login = models.Load, "bob"
	g, fs := newTestGPU(t, on(bob))
	own := choice(func(c *app.SetupChange) { c.Region = testRegion })
	var needs app.Needs
	if err := g.Save(t.Context(), own); !errors.As(err, &needs) || needs.What != "whose" || fs.count() != 0 {
		t.Fatalf("took a colleague's GPU over: %v", err)
	}
	for i, c := range []struct{ whose, stack string }{{"other", "solo-bob"}, {"mine", "dev"}} {
		if err := os.RemoveAll(filepath.Join(bob.home, ".vramless")); err != nil {
			t.Fatal(err)
		}
		g, fs := newTestGPU(t, bob)
		own.Whose = c.whose
		saved := make(chan error, 1)
		go func() { saved <- g.Save(t.Context(), own) }()
		waitGPU(t, "init", func() bool { return fs.count() == 1 })
		fs.proc(0).release <- nil
		if err := <-saved; err != nil {
			t.Fatal(err)
		}
		if fs.args(0)[2] != c.stack {
			t.Errorf("%d: ran %v", i, fs.args(0))
		}
	}
}

// The team's GPU is one that others can join, also when the app makes it.
func TestAppMakesATeamOnTheTeamsGPU(t *testing.T) {
	h := newHarness(t)
	h.load, h.env.login = models.Load, "alice"
	g, fs := newTestGPU(t, h)
	saved := make(chan error, 1)
	go func() {
		saved <- g.Save(t.Context(), choice(func(c *app.SetupChange) { c.Region, c.Model = testRegion, "qwen4-35b-team-1m" }))
	}()
	waitGPU(t, "init", func() bool { return fs.count() == 1 })
	fs.proc(0).release <- nil
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if s := savedStack(t); !s.IsTeam() || s.Team == nil || s.Team.Username != "alice" || s.Team.Context != int(team.Context1M) {
		t.Errorf("saved %+v, team %+v", s, s.Team)
	}
}
