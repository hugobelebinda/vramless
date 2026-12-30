package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/private"
	"github.com/momoElbn/vramless/internal/team"
	"github.com/momoElbn/vramless/internal/tf"
	"github.com/momoElbn/vramless/internal/ui"
	"github.com/momoElbn/vramless/internal/version"
	"github.com/momoElbn/vramless/internal/wake"
)

// holdFile, in a stack's directory, says that the person turned the GPU off and
// the gateway stays: it answers with the frontier model and doesn't wake the
// GPU, which an agent at work would otherwise turn on again at once. `up`
// removes it.
const holdFile = "gpu-off"

func holdPath(dir string) string { return filepath.Join(dir, holdFile) }

func holdGPU(dir string) error {
	if err := private.MkdirAll(dir); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	return os.WriteFile(holdPath(dir), nil, 0o600)
}

func releaseGPU(dir string) error {
	if err := os.Remove(holdPath(dir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("let the gateway wake the GPU: %w", err)
	}
	return nil
}

// appFile, in a stack's directory, says that the gateway is the desktop app's,
// which runs it while its window is open: appOpen, then appClosed, so that an
// up or a down that outlives the window doesn't bring the gateway back.
// Without the file the gateway belongs to a `vramless up` in a terminal, and
// the app leaves it running.
const (
	appFile   = "gateway-app"
	appOpen   = "open"
	appClosed = "closed"
)

func appGateway(dir string) string {
	data, _ := os.ReadFile(filepath.Join(dir, appFile)) // missing: not the app's
	return string(data)
}

func setAppGateway(dir, state string) error {
	if err := private.MkdirAll(dir); err != nil {
		return fmt.Errorf("make %s: %w", dir, err)
	}
	return os.WriteFile(filepath.Join(dir, appFile), []byte(state), 0o600)
}

// gatewayForUp starts the gateway for a `vramless up`: a terminal's, or with
// app the desktop app's.
func gatewayForUp(ctx context.Context, u *ui.UI, env cloudEnv, d deployment, app bool) error {
	if app {
		return gatewayForApp(ctx, u, env, d.stackRef)
	}
	if err := os.Remove(filepath.Join(d.dir, appFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("take the gateway over from the app: %w", err)
	}
	return startGateway(ctx, u, env, env.services(d.home), d)
}

// gatewayForApp has the gateway run if the app is open. One that is current is
// left as it is: a new start would cut off what the frontier model answers.
func gatewayForApp(ctx context.Context, u *ui.UI, env cloudEnv, r stackRef) error {
	if appGateway(r.dir) == appClosed {
		return nil
	}
	err := ensureGateway(ctx, u, env, r)
	if appGateway(r.dir) == appClosed { // the window closed meanwhile
		return env.services(r.home).Remove(ctx, r.name)
	}
	return err
}

var errHeld = errors.New("it was turned off by hand: start it in the app, or with `vramless up`")

// heldStates is the GPU's state source, whose Wake is refused while the GPU is held.
type heldStates struct {
	wake.StateSource
	hold string
}

func (s heldStates) Wake(ctx context.Context) error {
	if _, err := os.Stat(s.hold); err == nil {
		return errHeld
	}
	return s.StateSource.Wake(ctx)
}

// gatewayCurrent reports whether the stack's gateway answers, as this very
// program and with the settings as they are saved now.
func gatewayCurrent(ctx context.Context, env cloudEnv, r stackRef) bool {
	services := env.services(r.home)
	installed, err := os.Stat(services.Path(r.name))
	if err != nil {
		return false
	}
	exe, _ := env.executable()
	for _, path := range []string{exe, r.path} {
		if info, err := os.Stat(path); err == nil && info.ModTime().After(installed.ModTime()) {
			return false
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	base := gatewayBaseURL(r.stack.Gateway.Listen)
	if name, err := env.gatewayStack(ctx, base); err != nil || name != r.name {
		return false
	}
	v, err := env.gatewayVersion(ctx, base)
	return err == nil && v == version.Get().Version && services.Running(ctx, r.name)
}

// ensureGateway starts the stack's gateway, or starts it again when it is older
// than this program or the settings.
func ensureGateway(ctx context.Context, u *ui.UI, env cloudEnv, r stackRef) error {
	if gatewayCurrent(ctx, env, r) {
		return nil
	}
	return startGateway(ctx, u, env, env.services(r.home), deployment{stackRef: r})
}

// claim makes the gateway the app's, unless a terminal's is running. The caller
// holds g.gateway.
func (g *stackGPU) claim(ctx context.Context, r stackRef) error {
	if g.closed {
		return errors.New("the app is closing")
	}
	if appGateway(r.dir) == "" && gatewayCurrent(ctx, g.env, r) {
		return nil
	}
	return setAppGateway(r.dir, appOpen)
}

// closeGateway stops the app's gateway for good, as the window closes.
func (g *stackGPU) closeGateway(ctx context.Context) error {
	g.gateway.Lock()
	defer g.gateway.Unlock()
	g.closed = true
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return err
	}
	return g.stopOwn(ctx, r)
}

// leaveGateway stops the app's gateway while the person works without the stack
// (D75). keepGateway brings it back.
func (g *stackGPU) leaveGateway(ctx context.Context) error {
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return err
	}
	return g.dropGateway(ctx, r)
}

// dropGateway stops the app's gateway of a stack that the window leaves.
func (g *stackGPU) dropGateway(ctx context.Context, r stackRef) error {
	g.gateway.Lock()
	defer g.gateway.Unlock()
	return g.stopOwn(ctx, r)
}

// stopOwn stops the stack's gateway if it is the app's. The caller holds g.gateway.
func (g *stackGPU) stopOwn(ctx context.Context, r stackRef) error {
	if appGateway(r.dir) != appOpen {
		return nil
	}
	if err := setAppGateway(r.dir, appClosed); err != nil {
		return err
	}
	return g.env.services(r.home).Remove(ctx, r.name)
}

// comeBack takes a member's place on the team again, which closing the window
// gave up. It is an error when teammates have taken it meanwhile.
func (g *stackGPU) comeBack(ctx context.Context, r stackRef) error {
	mem := r.stack.Team
	if mem == nil {
		return errors.New("this computer hasn't joined the team")
	}
	clients, err := g.env.awsClients(ctx, r.stack.Region)
	if err != nil {
		return err
	}
	res, err := team.NewDynamo(clients.DynamoDB, awsx.TeamTableName(r.name)).ChangeContext(ctx, mem.User, team.Context(mem.Context), currentCapacity(r.stack.Model))
	if err != nil {
		return fmt.Errorf("connect to the team: %w", err)
	}
	if res.Admitted {
		return nil
	}
	err = errors.New("the team's GPU filled up while you were away. A place is free once a teammate disconnects")
	if res.Fits512K {
		err = errors.New("your teammates left room for 512K only. Change your context in the settings")
	}
	g.mu.Lock()
	g.failure = err.Error()
	g.mu.Unlock()
	return err
}

// keepGateway has the gateway run while the app is open, whatever the GPU does,
// so that the frontier models always answer. A member of a team is connected
// while it runs: opening the app connects them again when closing it was what
// disconnected them.
func (g *stackGPU) keepGateway(ctx context.Context, restart bool) error {
	g.gateway.Lock()
	defer g.gateway.Unlock()
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return err
	}
	env := g.env
	env.timing = env.timing.withDefaults()
	services := env.services(r.home)
	if !services.Supported() {
		return nil
	}
	if g.away(r) {
		if appGateway(r.dir) != appClosed {
			return nil // they disconnected, or join now
		}
		if err := g.comeBack(ctx, r); err != nil {
			return err
		}
	}
	if !r.stack.NoGPU() {
		if _, isUp, err := tf.Deployed(r.dir); err != nil || !isUp {
			return err
		}
		// Without a gateway, and not because the app closed: `vramless down` took
		// it away, and turned the GPU off on purpose.
		if !r.stack.IsTeam() && !services.Installed(r.name) && appGateway(r.dir) != appClosed {
			if err := holdGPU(r.dir); err != nil {
				return err
			}
		}
	}
	if err := g.claim(ctx, r); err != nil {
		return err
	}
	u := env.output(io.Discard)
	defer u.Stop()
	if restart {
		return startGateway(ctx, u, env, services, deployment{stackRef: r})
	}
	return ensureGateway(ctx, u, env, r)
}
