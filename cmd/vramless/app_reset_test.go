package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/momoElbn/vramless/internal/tf"
)

func (h *harness) isNew(t *testing.T, g *stackGPU) bool {
	t.Helper()
	v, err := g.Setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return !v.Configured && !v.Deployed && !v.Team
}

// Starting over turns the GPU off, stops the gateway and forgets the stack here.
// AWS keeps it.
func TestAppReset(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	g, fs := newTestGPU(t, h)
	if err := g.use("dev"); err != nil {
		t.Fatal(err)
	}
	reloaded := 0
	g.started = func() { reloaded++ }
	done := make(chan error, 1)
	go func() { done <- g.Reset(t.Context()) }()
	runs(t, h, fs, 0)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fs.args(0), " "); got != "down --stack dev" {
		t.Errorf("ran %s", got)
	}
	if h.group().Desired != 0 || h.env.services(h.home).Installed("dev") {
		t.Errorf("desired %d, gateway %v", h.group().Desired, h.env.services(h.home).Installed("dev"))
	}
	if !h.isNew(t, g) || g.which() != "" || reloaded != 1 {
		t.Errorf("on %q, reloaded %d times, files %v", g.which(), reloaded, h.files())
	}
	if st := g.Status(t.Context()); st.State != "not_deployed" || st.Problem != "" {
		t.Errorf("status = %+v", st)
	}
	if group, key, bucket := h.deployed(); !group || !key || !bucket {
		t.Error("it deleted something from AWS")
	}
	// A second time there is nothing to do.
	if err := g.Reset(t.Context()); err != nil || fs.count() != 1 {
		t.Errorf("again: %v, ran %d programs", err, fs.count())
	}
}

func TestAppResetForgetsNothingWhenTheGPUStaysOn(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	g, fs := newTestGPU(t, h)
	before := len(h.files())
	done := make(chan error, 1)
	go func() { done <- g.Reset(t.Context()) }()
	waitGPU(t, "down", func() bool { return fs.count() == 1 })
	fs.proc(0).release <- errors.New("exit status 1")
	if err := <-done; err == nil || h.isNew(t, g) || len(h.files()) < before {
		t.Errorf("err %v, new %v", err, h.isNew(t, g))
	}
	if st := g.Status(t.Context()); st.State != "ready" {
		t.Errorf("state %q", st.State)
	}
	g.starting, g.restarting = true, true
	if err := g.Reset(t.Context()); err == nil || fs.count() != 1 || h.isNew(t, g) {
		t.Errorf("while it starts: %v", err)
	}
	g.starting, g.restarting, g.stopping = false, false, true
	if err := g.Reset(t.Context()); err == nil || fs.count() != 1 || h.isNew(t, g) {
		t.Errorf("while it turns off: %v", err)
	}
}

// Signed out, the GPU can't be turned off. It does that itself, and the person
// can start over all the same.
func TestAppResetWithoutAWS(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	g, fs := newTestGPU(t, h)
	h.cloud.Errors["DescribeAutoScalingGroups"] = errors.New("the SSO session has expired")
	if err := g.Reset(t.Context()); err != nil || fs.count() != 0 || !h.isNew(t, g) || h.env.services(h.home).Installed("dev") {
		t.Errorf("err %v, ran %d programs, new %v", err, fs.count(), h.isNew(t, g))
	}
}

func TestAppResetLeavesTheTeamItsGPU(t *testing.T) {
	_, bob, g, fs := bobsApp(t)
	if err := g.Join(t.Context(), joining(nil)); err != nil {
		t.Fatal(err)
	}
	runs(t, bob, fs, 0)
	if err := g.Reset(t.Context()); err != nil || fs.count() != 1 || !bob.isNew(t, g) {
		t.Fatalf("err %v, ran %d programs, new %v", err, fs.count(), bob.isNew(t, g))
	}
	if bob.group().Desired != 1 || bob.env.services(bob.home).Installed("dev") {
		t.Errorf("desired %d, gateway %v", bob.group().Desired, bob.env.services(bob.home).Installed("dev"))
	}
}

// A state from before Phase 11D is nowhere else.
func TestAppResetKeepsAnOldState(t *testing.T) {
	g, _ := newTestStack(t, nil)
	dir := tf.StackDir(filepath.Dir(filepath.Dir(g.log)), "dev")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{tf.LegacyStatePath(dir), tf.VarsPath(dir)} {
		if err := os.WriteFile(path, []byte(`{"stack":"dev","region":"us-east-1"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.forget(t.Context(), mustStack(t, g)); err != nil {
		t.Fatal(err)
	}
	if v, hasState, err := tf.Deployed(dir); err != nil || !hasState || v.Region != "us-east-1" {
		t.Errorf("%+v, %v, %v", v, hasState, err)
	}
}

func mustStack(t *testing.T, g *stackGPU) stackRef {
	t.Helper()
	r, err := g.env.loadStack(g.which())
	if err != nil {
		t.Fatal(err)
	}
	return r
}
