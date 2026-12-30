package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/tf"
	"github.com/momoElbn/vramless/internal/version"
)

const gatewayRestart = "systemctl --user restart vramless-gateway-dev.service"

func (h *harness) gatewayStarts() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, c := range h.serviceCmds {
		if c == gatewayRestart {
			n++
		}
	}
	return n
}

func (h *harness) held() bool {
	_, err := os.Stat(holdPath(tf.StackDir(h.home, "dev")))
	return err == nil
}

func gatewayIsCurrent(h *harness) {
	h.env.gatewayVersion = func(context.Context, string) (string, error) { return version.Get().Version, nil }
}

// Stop in the app turns off the GPU alone: the gateway goes on, and must not
// wake it. Start brings it back without cutting off what is being answered.
func TestTheAppsStopAndStartKeepTheGateway(t *testing.T) {
	h := newHarness(t)
	gatewayIsCurrent(h)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	starts := h.gatewayStarts()

	h.mustDown("--keep-gateway")
	if h.group().Desired != 0 || !h.held() || !h.env.services(h.home).Installed("dev") {
		t.Errorf("after the stop: desired %d, held %v, gateway %v", h.group().Desired, h.held(), h.env.services(h.home).Installed("dev"))
	}
	h.mustUp("--yes", "--no-code", "--keep-gateway")
	if h.group().Desired != 1 || h.held() {
		t.Errorf("after the start: desired %d, held %v", h.group().Desired, h.held())
	}
	if n := h.gatewayStarts(); n != starts {
		t.Errorf("the gateway was started again %d times", n-starts)
	}

	// The settings changed since: that gateway has the old ones.
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(h.env.services(h.home).Path("dev"), later.Add(-2*time.Hour), later.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	h.mustUp("--yes", "--no-code", "--keep-gateway")
	if n := h.gatewayStarts(); n != starts+1 {
		t.Errorf("an outdated gateway was started again %d times, want 1", n-starts)
	}
}

// One from before this version doesn't know that it must not wake the GPU.
func TestStopReplacesAnOlderGateway(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	starts := h.gatewayStarts()
	h.env.gatewayVersion = func(context.Context, string) (string, error) { return "v0.0.1", nil }
	h.mustDown("--keep-gateway")
	if n := h.gatewayStarts(); n != starts+1 || h.group().Desired != 0 {
		t.Errorf("started again %d times, desired %d", n-starts, h.group().Desired)
	}

	// When it can't be replaced it is stopped, and the GPU is off all the same.
	h.mustUp("--yes", "--no-code")
	h.env.timing.gateway = 20 * time.Millisecond
	h.env.gatewayStack = func(context.Context, string) (string, error) { return "", errors.New("connection refused") }
	h.mustDown("--keep-gateway")
	if h.env.services(h.home).Installed("dev") || h.group().Desired != 0 {
		t.Errorf("gateway %v, desired %d", h.env.services(h.home).Installed("dev"), h.group().Desired)
	}
}

// The gateway answers before the long part of a start, and doesn't wake a GPU
// whose setup is about to change.
func TestStartInTheAppBringsTheGatewayFirst(t *testing.T) {
	h := newHarness(t)
	gatewayIsCurrent(h)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	h.mustDown() // as `vramless down`, or an app from before this version
	g, fs := newTestGPU(t, h)
	if err := g.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !h.env.services(h.home).Installed("dev") || !h.held() || h.group().Desired != 0 {
		t.Errorf("gateway %v, held %v, desired %d", h.env.services(h.home).Installed("dev"), h.held(), h.group().Desired)
	}
	if !slices.Contains(fs.args(0), "--keep-gateway") {
		t.Errorf("up %q", fs.args(0))
	}
	fs.proc(0).release <- nil
	waitGPU(t, "the start to finish", func() bool { return fs.proc(0).finished() })
}

func TestTheAppStartsNoGatewayWithoutASetup(t *testing.T) {
	h := newHarness(t)
	g, _ := newTestGPU(t, h)
	if err := g.keepGateway(t.Context(), false); err != nil || len(h.serviceCmds) != 0 || h.held() {
		t.Errorf("err %v, commands %q", err, h.serviceCmds)
	}
}

func newChat(ctx context.Context, addr string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/chat/completions", strings.NewReader(`{"model":"dev-tiny"}`))
	if err == nil {
		req.Header.Set("Authorization", "Bearer k")
	}
	return req, err
}

func TestAHeldGPUIsNotWoken(t *testing.T) {
	h := newHarness(t)
	writeConfig(t, h.home, "stacks: {dev: {model: dev-tiny, cold_policy: wait, wait_timeout: 1s, fallback: off}}\n")
	h.cloud.Deploy("dev", []string{"c7i.xlarge"}, "1")
	h.cloud.Update(func() { h.cloud.Params[awsx.APIKeyParam("dev")] = "k" })
	dir := tf.StackDir(h.home, "dev")
	if err := holdGPU(dir); err != nil {
		t.Fatal(err)
	}
	addr, stop := serveStack(t, h)
	defer stop()
	post := func(ctx context.Context) (int, error) {
		req, err := newChat(ctx, addr)
		if err != nil {
			return 0, err
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		return res.StatusCode, res.Body.Close()
	}
	if code, err := post(t.Context()); err != nil || code == http.StatusOK || h.group().Desired != 0 {
		t.Errorf("held: %d %v, desired = %d", code, err, h.group().Desired)
	}
	if err := releaseGPU(dir); err != nil {
		t.Fatal(err)
	}
	if code, err := post(t.Context()); err != nil || code != http.StatusOK || h.group().Desired != 1 {
		t.Errorf("released: %d %v, desired = %d", code, err, h.group().Desired)
	}
}

// The frontier model answers during the long first start: opencode gets it as
// soon as the gateway is there.
func TestTheFirstStartConnectsBeforeTheGPUIsReady(t *testing.T) {
	h := newHarness(t)
	gatewayIsCurrent(h)
	g, fs := newTestGPU(t, h)
	connected := make(chan struct{}, 2)
	g.started = func() { connected <- struct{}{} }
	writeConfig(t, h.home, "stacks: {dev: {model: dev-tiny}}\n")
	if err := g.up(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-connected:
		t.Fatal("connected without a gateway")
	case <-time.After(30 * time.Millisecond):
	}
	h.mustUp("--yes", "--no-code") // what the started program does
	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatal("not connected")
	}
	fs.proc(0).release <- nil
	waitGPU(t, "the start to finish", func() bool { return fs.proc(0).finished() })
}

// openApp runs the app's command, and during while its window is open.
func openApp(t *testing.T, h *harness, during func(app.Options)) {
	t.Helper()
	hasWindowProgram(t)
	out, err := h.run(appCmd(h.load, h.env, func(ctx context.Context, o app.Options) error {
		o.Environ(ctx) // as opencode starts
		during(o)
		return nil
	}), "")
	if err != nil {
		t.Fatalf("app: %v\n%s", err, out)
	}
}

func TestTheGatewayRunsWhileTheAppIsOpen(t *testing.T) {
	h := newHarness(t)
	gatewayIsCurrent(h)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	h.mustDown()
	runs := func() bool { return h.env.services(h.home).Installed("dev") }
	dir := tf.StackDir(h.home, "dev")
	for range 2 { // and again, the next day
		openApp(t, h, func(app.Options) { waitGPU(t, "the gateway", runs) })
		if runs() {
			t.Fatal("the gateway runs, and the app is closed")
		}
	}

	// An up or a down that outlives the window doesn't bring it back.
	h.mustUp("--yes", "--no-code", "--keep-gateway")
	if runs() || h.group().Desired != 1 {
		t.Errorf("after the up: gateway %v, desired %d", runs(), h.group().Desired)
	}
	h.mustDown("--keep-gateway")
	if runs() || h.group().Desired != 0 {
		t.Errorf("after the down: gateway %v, desired %d", runs(), h.group().Desired)
	}

	// One that `vramless up` started in a terminal is the terminal's.
	h.mustUp("--yes", "--no-code")
	starts := h.gatewayStarts()
	openApp(t, h, func(app.Options) {})
	if !runs() || appGateway(dir) != "" || h.gatewayStarts() != starts {
		t.Errorf("gateway %v, the app's %q, started again %d times", runs(), appGateway(dir), h.gatewayStarts()-starts)
	}
}

// Without their GPU (D75) nothing of the stack runs or is asked for, and it is all
// there when they come back.
func TestTheAppWithoutTheGPU(t *testing.T) {
	h := newHarness(t)
	gatewayIsCurrent(h)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	h.mustDown()
	runs := func() bool { return h.env.services(h.home).Installed("dev") }
	choose := func(noGPU bool) {
		data := fmt.Sprintf(`{"projects":[],"access":"commands","no_gpu":%v}`, noGPU)
		if err := os.WriteFile(filepath.Join(h.home, ".vramless", "app.json"), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key := func(environ []string) bool {
		return slices.ContainsFunc(environ, func(kv string) bool { return strings.HasPrefix(kv, envAPIKey+"=") && !strings.HasSuffix(kv, "=stale") })
	}
	openApp(t, h, func(o app.Options) {
		waitGPU(t, "the gateway", runs)
		choose(true)
		if key(o.Environ(t.Context())) {
			t.Error("opencode has the stack's key")
		}
		waitGPU(t, "the gateway to stop", func() bool { return !runs() })
		if st := o.GPU.Status(t.Context()); st.State != "none" || st.Place != "" || st.Problem != "" {
			t.Errorf("status = %+v, want none", st)
		}
		choose(false)
		if !key(o.Environ(t.Context())) {
			t.Error("opencode doesn't have the key again")
		}
		waitGPU(t, "the gateway again", runs)
		if st := o.GPU.Status(t.Context()); st.State != "off" {
			t.Errorf("back with the GPU: %+v", st)
		}
	})

	// A GPU that is on is shown all the same: AWS bills it. Signed out, there is nothing to say.
	h.mustUp("--yes", "--no-code")
	g, _ := newTestGPU(t, h)
	g.unused = func() bool { return true }
	if st := g.Status(t.Context()); st.State != "ready" {
		t.Errorf("the GPU is on: %+v", st)
	}
	h.cloud.Errors["DescribeAutoScalingGroups"] = errors.New("the SSO session has expired")
	if st := g.Status(t.Context()); st.State != "none" || st.SignIn || st.Problem != "" {
		t.Errorf("signed out: %+v", st)
	}
	g.failure, g.kept = "AWS refused to delete it", true
	if st := g.Status(t.Context()); st.Problem != g.failure {
		t.Errorf("not deleted: %+v", st)
	}
}

// Closing the app during a gateway's start ends that gateway too.
func TestClosingTheAppWhileUpStartsTheGateway(t *testing.T) {
	h := newHarness(t)
	dir := tf.StackDir(h.home, "dev")
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	h.mustDown()
	if err := setAppGateway(dir, appOpen); err != nil {
		t.Fatal(err)
	}
	h.env.gatewayStack = func(context.Context, string) (string, error) { return "dev", setAppGateway(dir, appClosed) }
	h.mustUp("--yes", "--no-code", "--keep-gateway")
	if h.env.services(h.home).Installed("dev") || h.group().Desired != 1 {
		t.Errorf("gateway %v, desired %d", h.env.services(h.home).Installed("dev"), h.group().Desired)
	}
}

func TestNothingStartsTheGatewayOnceTheAppCloses(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	h.mustDown()
	g, fs := newTestGPU(t, h)
	if err := g.closeGateway(t.Context()); err != nil {
		t.Fatal(err)
	}
	if g.keepGateway(t.Context(), false) == nil || g.up() == nil || fs.count() != 0 || h.env.services(h.home).Installed("dev") {
		t.Errorf("after the end: ran %d, gateway %v", fs.count(), h.env.services(h.home).Installed("dev"))
	}
}

// The gateway follows the stack to the region it was set up in when the config
// is gone: it reads the config too, whose default is another region.
func TestTheGatewayKnowsTheRegionWithoutTheConfig(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	unit := ".config/systemd/user/vramless-gateway-dev.service"
	if strings.Contains(h.files()[unit], "VRAMLESS_REGION") {
		t.Error("the service has a region though the config says it")
	}
	vars := filepath.Join(tf.StackDir(h.home, "dev"), "stack.tfvars.json")
	data, err := os.ReadFile(vars)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vars, bytes.ReplaceAll(data, []byte(testRegion), []byte("us-east-1")), 0o600); err != nil { //nolint:gosec // G703: the test's own directory
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(h.home, ".vramless", "config.yaml")); err != nil {
		t.Fatal(err)
	}
	g, _ := newTestGPU(t, h)
	if err := g.keepGateway(t.Context(), true); err != nil {
		t.Fatal(err)
	}
	if got := h.files()[unit]; !strings.Contains(got, "VRAMLESS_REGION=us-east-1") {
		t.Errorf("the gateway looks for the stack in the default region:\n%s", got)
	}
}
