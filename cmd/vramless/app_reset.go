package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/momoElbn/vramless/internal/tf"
)

// Reset forgets the stacks on this computer, so that the app starts as on its
// first day (D79). A GPU that is on is turned off first: afterwards the app
// doesn't know it any more. Nothing is deleted from AWS, where the setup finds
// the stack again.
func (g *stackGPU) Reset(ctx context.Context) error {
	g.saving.Lock()
	defer g.saving.Unlock()
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return err
	}
	switch g.status(ctx).State {
	case "starting":
		return errors.New("your GPU is starting: stop it, or wait until it's ready")
	case "stopping":
		return errors.New("your GPU is turning off: try again when it's off")
	case "ready":
		if r.stack.IsTeam() {
			break // it stays on for the others
		}
		ended, err := g.down("--stack", r.name)
		if err != nil {
			return err
		}
		defer func() {
			g.mu.Lock()
			g.stopping = false
			g.mu.Unlock()
		}()
		select {
		case err := <-ended:
			if err != nil {
				return fmt.Errorf("the GPU didn't stop: %w", err)
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := g.forget(ctx, r); err != nil {
		return err
	}
	return g.reload()
}

// forget stops the gateways of every stack in the config, a terminal's too, and
// deletes the config and what this computer noted about the stacks.
func (g *stackGPU) forget(ctx context.Context, r stackRef) error {
	g.gateway.Lock()
	defer g.gateway.Unlock()
	names := slices.Collect(maps.Keys(r.cfg.Stacks))
	if !slices.Contains(names, r.name) {
		names = append(names, r.name)
	}
	services := g.env.services(r.home)
	for _, name := range names {
		if !services.Installed(name) {
			continue
		}
		if err := services.Remove(ctx, name); err != nil {
			return fmt.Errorf("stop the gateway: %w", err)
		}
	}
	gone := []string{r.path, g.stackPath(), filepath.Join(filepath.Dir(g.log), "app-scores.json")}
	for _, name := range names {
		dir := tf.StackDir(r.home, name)
		if _, err := os.Stat(tf.LegacyStatePath(dir)); !errors.Is(err, fs.ErrNotExist) {
			continue // the only copy of what is in AWS: `vramless down --remove` needs it
		}
		for _, file := range []string{"stack.tfvars.json", "plan.tfvars.json", "vramless.tfplan", accountFile, appFile, holdFile} {
			gone = append(gone, filepath.Join(dir, file))
		}
	}
	for _, path := range gone {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("forget the settings: %w", err)
		}
	}
	g.mu.Lock()
	g.moved, g.failure, g.kept = "", "", false
	g.mu.Unlock()
	return nil
}
