package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/team"
)

// erase runs g.Erase, with the n commands it needs done here.
func erase(t *testing.T, h *harness, g *stackGPU, fs *fakeStart, n int) error {
	t.Helper()
	first, done := fs.count(), make(chan error, 1)
	go func() { done <- g.Erase(t.Context()) }()
	for i := range n {
		runs(t, h, fs, first+i)
	}
	return <-done
}

// left are the files in ~/.vramless.
func (h *harness) left() []string {
	out := []string{}
	for path := range h.files() {
		if strings.HasPrefix(path, ".vramless/") {
			out = append(out, path)
		}
	}
	return out
}

func isNew(t *testing.T, g *stackGPU) bool {
	t.Helper()
	v, err := g.Setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return !v.Configured && !v.Deployed && !v.Team && g.which() == ""
}

func TestAppErase(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	g, fs := newTestGPU(t, h)
	if err := g.use("dev"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Usage(t.Context(), 7); err != nil {
		t.Fatal(err)
	}
	reloaded := 0
	g.started = func() { reloaded++ }
	if err := erase(t, h, g, fs, 1); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fs.args(0), " "); got != "down --stack dev --purge --yes" {
		t.Errorf("ran %s", got)
	}
	if group, key, bucket := h.deployed(); group || key || bucket {
		t.Errorf("left in AWS: group %v, key %v, bucket %v", group, key, bucket)
	}
	if h.env.services(h.home).Installed("dev") || !isNew(t, g) || reloaded != 1 {
		t.Errorf("on %q, reloaded %d times", g.which(), reloaded)
	}
	for _, path := range h.left() {
		if path != ".vramless/app-gpu.log" {
			t.Errorf("left %s", path)
		}
	}
	if st := g.Status(t.Context()); st.State != "not_deployed" || st.Problem != "" {
		t.Errorf("status = %+v", st)
	}
	// Nothing is left to delete, so AWS isn't asked.
	h.cloud.Errors["GetCallerIdentity"] = errors.New("the SSO session has expired")
	if err := erase(t, h, g, fs, 0); err != nil || fs.count() != 1 {
		t.Errorf("again: %v, ran %d programs", err, fs.count())
	}
}

// What couldn't be deleted from AWS has to stay in the settings.
func TestAppEraseForgetsNothingBeforeAWSIsEmpty(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	g, fs := newTestGPU(t, h)
	config := filepath.Join(h.home, ".vramless", "config.yaml")

	h.cloud.Errors["GetCallerIdentity"] = errors.New("the SSO session has expired")
	var needs app.Needs
	if err := g.Erase(t.Context()); !errors.As(err, &needs) || needs.What != "aws" || fs.count() != 0 {
		t.Errorf("signed out: %v, ran %d programs", err, fs.count())
	}
	delete(h.cloud.Errors, "GetCallerIdentity")

	done := make(chan error, 1)
	go func() { done <- g.Erase(t.Context()) }()
	waitGPU(t, "down", func() bool { return fs.count() == 1 })
	if st := g.Status(t.Context()); st.State != "stopping" {
		t.Errorf("meanwhile: %+v", st)
	}
	fs.proc(0).release <- errors.New("exit status 1")
	if err := <-done; err == nil {
		t.Error("a failure wasn't said")
	}
	if _, err := os.Stat(config); err != nil || isNew(t, g) {
		t.Errorf("the settings are gone: %v", err)
	}

	for _, busy := range []*bool{&g.starting, &g.restarting, &g.stopping} {
		*busy = true
		if err := g.Erase(t.Context()); err == nil || fs.count() != 1 {
			t.Errorf("while the GPU changes: %v", err)
		}
		*busy = false
	}
	if err := erase(t, h, g, fs, 1); err != nil || !isNew(t, g) {
		t.Errorf("the second time: %v", err)
	}
}

func TestAppEraseLeavesATeamToTheOthers(t *testing.T) {
	alice, bob, g, fs := bobsApp(t)
	if err := g.Join(t.Context(), joining(nil)); err != nil {
		t.Fatal(err)
	}
	runs(t, bob, fs, 0)
	teams, err := g.Teams(t.Context())
	if err != nil || len(teams) != 1 || strings.Join(teams[0].Others, " ") != "alice" {
		t.Errorf("teams = %+v, %v", teams, err)
	}
	if err := erase(t, bob, g, fs, 0); err != nil || fs.count() != 1 || !isNew(t, g) {
		t.Fatalf("err %v, ran %d programs", err, fs.count())
	}
	members, err := teamStore(alice).ListMembers(t.Context())
	if err != nil || len(members) != 1 || members[0].Username != "alice" {
		t.Errorf("members = %+v, %v", members, err)
	}
	if group, key, bucket := alice.deployed(); !group || !key || !bucket || bob.env.services(bob.home).Installed("dev") {
		t.Errorf("group %v, key %v, bucket %v", group, key, bucket)
	}

	// Alice is alone in it now.
	last, fs := newTestGPU(t, on(alice))
	if err := erase(t, alice, last, fs, 1); err != nil {
		t.Fatal(err)
	}
	if group, key, bucket := alice.deployed(); group || key || bucket || !isNew(t, last) {
		t.Errorf("left: group %v, key %v, bucket %v", group, key, bucket)
	}
}

// This computer has the stack as one person's, and it is a team's by now.
func TestAppEraseLooksWhetherItIsATeam(t *testing.T) {
	alice, bob, _, _ := bobsApp(t)
	writeConfig(t, bob.home, "stacks: {dev: {region: "+testRegion+", model: dev-tiny}}\n")
	g, fs := newTestGPU(t, on(bob))
	if err := erase(t, bob, g, fs, 0); err != nil || fs.count() != 0 {
		t.Errorf("err %v, ran %d programs", err, fs.count())
	}
	if group, _, _ := alice.deployed(); !group {
		t.Error("a colleague's team is gone")
	}
}

func TestOthers(t *testing.T) {
	t.Parallel()
	members := []team.Member{{UserID: "1", Username: "ann"}, {UserID: "2", Username: "bo"}}
	if got := others(members, "1"); len(got) != 1 || got[0] != "bo" {
		t.Errorf("others = %v", got)
	}
	if got := others(members[:1], "1"); got == nil || len(got) != 0 {
		t.Errorf("alone: %v", got)
	}
}
