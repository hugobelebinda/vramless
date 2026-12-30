package main

// The app's side of a team (D66): which of this computer's stacks the window
// is on, the teams in the person's account, and joining one.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode"

	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/catalog"
	"github.com/momoElbn/vramless/internal/config"
	"github.com/momoElbn/vramless/internal/private"
	"github.com/momoElbn/vramless/internal/team"
	"github.com/momoElbn/vramless/internal/tf"
)

// stackFile, in ~/.vramless, names the stack that the app is on when that isn't
// the default one: a person who joins a team may have a GPU of their own too.
const stackFile = "app-stack"

func (g *stackGPU) stackPath() string { return filepath.Join(filepath.Dir(g.log), stackFile) }

// which is the app's --stack: the one the person moved to in the window, else
// the one it was opened with, else the one it was on last time.
func (g *stackGPU) which() string {
	g.mu.Lock()
	moved := g.moved
	g.mu.Unlock()
	if moved != "" {
		return moved
	}
	if g.flag != "" || g.env.getenv(config.EnvStack) != "" {
		return g.flag
	}
	data, err := os.ReadFile(g.stackPath())
	if err != nil {
		return ""
	}
	name := strings.TrimSpace(string(data))
	if path, err := config.DefaultPath(); err != nil || !config.Configured(path, name) {
		return "" // it was taken out of the config
	}
	return name
}

// use moves the window to another stack of the config, also the next time it
// opens, unless it was opened for a stack by name.
func (g *stackGPU) use(name string) error {
	g.mu.Lock()
	g.moved = name
	g.mu.Unlock()
	if g.flag != "" || g.env.getenv(config.EnvStack) != "" {
		return nil
	}
	if err := private.MkdirAll(filepath.Dir(g.stackPath())); err != nil {
		return fmt.Errorf("remember the stack: %w", err)
	}
	if err := os.WriteFile(g.stackPath(), []byte(name+"\n"), 0o600); err != nil {
		return fmt.Errorf("remember the stack: %w", err)
	}
	return nil
}

// Teams looks for the account's teams in every region that Vramless has GPUs
// in. It only reads. A region that can't be read is left out, unless none can.
func (g *stackGPU) Teams(ctx context.Context) ([]app.Team, error) {
	if out := g.signedOut(ctx); out != nil {
		return nil, out
	}
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return nil, err
	}
	cat, err := g.load()
	if err != nil {
		return nil, err
	}
	found, errs := make([]*app.Team, len(config.Regions)), make([]error, len(config.Regions))
	var wg sync.WaitGroup
	for i, region := range config.Regions {
		wg.Go(func() { found[i], errs[i] = g.teamIn(ctx, cat, r, region) })
	}
	wg.Wait()
	teams := []app.Team{}
	for _, t := range found {
		if t != nil {
			teams = append(teams, *t)
		}
	}
	if !slices.Contains(errs, nil) {
		return nil, errs[0]
	}
	if err := errors.Join(errs...); err != nil {
		slog.Warn("not every region was looked at for a team", "error", err)
	}
	return teams, nil
}

// teamIn is the region's team, or nil.
func (g *stackGPU) teamIn(ctx context.Context, cat *catalog.Catalog, r stackRef, region string) (*app.Team, error) {
	clients, err := g.env.awsClients(ctx, region)
	if err != nil {
		return nil, err
	}
	account, err := awsx.Account(ctx, clients.STS)
	if err != nil {
		return nil, err
	}
	prefer := ""
	for name, s := range r.cfg.Stacks {
		if s.IsTeam() && s.Region == region && (prefer == "" || name == r.name) {
			prefer = name
		}
	}
	t, err := findTeam(ctx, clients, account, region, cat, prefer)
	v := app.Team{Region: region, City: city(region), Connected: []string{}, Others: []string{}, Fits: []string{}}
	var unknown teamModelError
	if errors.As(err, &unknown) {
		v.Stack, v.Name = unknown.stack, unknown.served
		v.Problem = "Your version of Vramless doesn't have this team's model. Update Vramless to join."
		return &v, nil
	}
	if err != nil || t == nil {
		return nil, err
	}
	name := families[t.model.Family]
	if name[0] == "" {
		name[0] = t.model.Family
	}
	v.Stack, v.Model, v.Name, v.Brand = t.stack, t.model.ID, name[0], name[1]
	v.GPU, v.VRAM = tierGPUs[t.model.Tier][0], tierGPUs[t.model.Tier][1]
	v.Username = defaultUsername(g.env)
	user := ""
	if s := r.cfg.Stacks[t.stack]; s.IsTeam() && s.Region == region && s.Team != nil {
		user = s.Team.User
		v.Member, v.Current, v.Username, v.Context = true, t.stack == r.name, s.Team.Username, team.Context(s.Team.Context).String()
	}
	v.Connected = append(v.Connected, t.connected(user)...)
	v.Others = others(t.members, user)
	fits := team.Fits(t.members, user, currentCapacity(t.model.ID))
	for _, c := range []team.Context{team.Context1M, team.Context512K} {
		if fits.Has(c) {
			v.Fits = append(v.Fits, c.String())
		}
	}
	if group, err := awsx.DescribeGroup(ctx, clients.ASG, awsx.GroupName(t.stack)); err == nil {
		v.On = group.Desired > 0 && len(group.Instances) > 0
	}
	return &v, nil
}

// Join puts the app on a team's GPU, or changes a member's place on it: the
// context they reserve and their frontier models, which are their own. With
// Start, or when they are connected, `vramless up` then does the rest.
func (g *stackGPU) Join(ctx context.Context, c app.TeamChange) error {
	g.saving.Lock()
	defer g.saving.Unlock()
	reserve, err := team.ParseContext(c.Context)
	if err != nil {
		return err
	}
	if err := checkRegion(c.Region); err != nil {
		return err
	}
	if out := g.signedOut(ctx); out != nil {
		return out
	}
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return err
	}
	cat, err := g.load()
	if err != nil {
		return err
	}
	clients, err := g.env.awsClients(ctx, c.Region)
	if err != nil {
		return err
	}
	account, err := awsx.Account(ctx, clients.STS)
	if err != nil {
		return err
	}
	t, err := findTeam(ctx, clients, account, c.Region, cat, c.Stack)
	if err != nil {
		return err
	}
	if t == nil || t.stack != c.Stack {
		return errors.New("this team isn't in your AWS account any more")
	}
	to := stackRef{name: t.stack, dir: tf.StackDir(r.home, t.stack), home: r.home, path: r.path, cfg: r.cfg}
	if here, _, err := tf.Deployed(to.dir); err != nil {
		return err
	} else if here.Region != "" && here.Region != c.Region {
		return fmt.Errorf("your own GPU in %s has the same name as this team (%s): delete it from AWS first, in the settings", city(here.Region), t.stack)
	}
	from := r.stack
	from.Region = c.Region
	to.stack = stackIn(r.cfg, r.path, t.stack, from)
	provider := string(to.stack.Provider)
	for _, name := range []string{to.stack.Fallback, to.stack.Hybrid} {
		if own := ownAPIName(r.cfg, name); own != "" {
			provider = own
		}
	}
	if !to.stack.IsTeam() {
		provider = string(config.ProviderBedrock) // another provider's key is kept per stack, and this one has none
	}
	want, err := changed(to, cat, app.SetupChange{
		Region: c.Region, Model: t.model.ID, GPU: true, Fallback: c.Fallback, Hybrid: c.Hybrid, Provider: provider, Canada: c.Canada,
		Idle: int(to.stack.IdleTimeout.Std().Minutes()),
	})
	if err != nil {
		return err
	}
	want = moveToTeam(want, t)
	mem, held := config.Team{}, false
	if to.stack.IsTeam() && to.stack.Team != nil {
		mem = *to.stack.Team
		held = mem.Context == int(reserve) && t.holds(mem)
	} else {
		if mem.User, err = newUserID(); err != nil {
			return err
		}
		if mem.Username, err = username(c.Username, defaultUsername(g.env)); err != nil {
			return err
		}
	}
	if fits := team.Fits(t.members, mem.User, currentCapacity(t.model.ID)); !held && !fits.Has(reserve) {
		if reserve == team.Context1M && fits.Fits512K {
			return errors.New("the team's GPU has no room for 1M now, but 512K fits")
		}
		return errors.New("the team's GPU is full now: a place is free once a teammate disconnects")
	}
	mem.Context = int(reserve)
	want.Mode, want.Team = config.ModeTeam, &mem

	g.mu.Lock()
	busy := g.starting || g.stopping || g.restarting
	g.mu.Unlock()
	if busy {
		return errors.New("your GPU is starting or stopping: try again when it's done")
	}
	was := ""
	if r.name != to.name {
		was = g.status(ctx).State
	}
	if err := g.write(to.name, want); err != nil {
		return err
	}
	if r.name == to.name {
		if err := g.use(to.name); err != nil {
			return err
		}
		if !c.Start && !g.env.services(r.home).Installed(to.name) {
			return nil // Connect uses it
		}
		return g.up()
	}
	// The person's own GPU goes off with its gateway: nothing uses it from here.
	if was != "ready" && was != "starting" {
		if err := g.dropGateway(ctx, r); err != nil {
			return err
		}
	}
	if err := g.use(to.name); err != nil {
		return err
	}
	next := g.up
	if !c.Start {
		next = g.reload
	}
	if was == "ready" || was == "starting" {
		return g.downThen(next, "--stack", r.name)
	}
	return next()
}

// reload has the app start opencode again, with the stack it is on now.
func (g *stackGPU) reload() error {
	if g.started != nil {
		g.started()
	}
	return nil
}

// username is the name teammates see.
func username(s, otherwise string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		s = otherwise
	}
	if len([]rune(s)) > 40 || strings.ContainsFunc(s, unicode.IsControl) {
		return "", errors.New("use a name of 40 characters at most")
	}
	return s, nil
}

// ownName is the stack in the config for a GPU of the person's own: the
// default one first. It is empty when they have none.
func ownName(cfg *config.Config, path string) string {
	var names []string
	for name, s := range cfg.Stacks {
		if !s.IsTeam() && config.Configured(path, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	if slices.Contains(names, config.DefaultStackName) {
		return config.DefaultStackName
	}
	return slices.Min(names)
}

// ownRef is the stack for a GPU of the person's own, when the app is on a
// team's or nothing is set up yet. A team in the account may have the default
// name, and so may a colleague's own GPU: whose says that one is the person's,
// from another computer.
func (g *stackGPU) ownRef(ctx context.Context, r stackRef, region, whose string) (stackRef, error) {
	name := ownName(r.cfg, r.path)
	if name == "" {
		clients, err := g.env.awsClients(ctx, region)
		if err != nil {
			return r, err
		}
		account, err := awsx.Account(ctx, clients.STS)
		if err != nil {
			return r, g.orSignIn(ctx, err)
		}
		base := g.env.stackName(g.flag)
		if name, err = ownStack(ctx, g.env, clients, account, region, r.cfg, base); err != nil {
			return r, err
		}
		rec, err := recordedVars(ctx, clients, account, region, name)
		if err != nil {
			return r, err
		}
		if rec != nil && whose == "" {
			return r, app.Needs{What: "whose", Text: fmt.Sprintf("Your AWS account already has a GPU in %s, set up for one person", city(region))}
		}
		if rec != nil && whose != "mine" {
			if name, err = freeStack(ctx, g.env, clients, account, region, r.cfg, soloStackName); err != nil {
				return r, err
			}
		}
	}
	own := stackRef{name: name, dir: tf.StackDir(r.home, name), home: r.home, path: r.path, cfg: r.cfg}
	if own.stack = r.cfg.Stacks[name]; !config.Configured(r.path, name) || own.stack.IsTeam() {
		from := r.stack
		from.Region = region
		if own.stack = stackIn(r.cfg, r.path, name, from); own.stack.IsTeam() { // never made in AWS
			own.stack.Mode, own.stack.Team = config.ModeSolo, nil
		}
	}
	return own, nil
}

// makeTeam makes a stack on the team's GPU one that others in the account can
// join, with the person as its first member.
func (g *stackGPU) makeTeam(ctx context.Context, cat *catalog.Catalog, s config.Stack) (config.Stack, error) {
	clients, err := g.env.awsClients(ctx, s.Region)
	if err != nil {
		return s, err
	}
	account, err := awsx.Account(ctx, clients.STS)
	if err != nil {
		return s, g.orSignIn(ctx, err)
	}
	t, err := findTeam(ctx, clients, account, s.Region, cat, "")
	if err != nil {
		return s, err
	}
	if t != nil {
		return s, fmt.Errorf("your AWS account has a team in %s already: join it instead", city(s.Region))
	}
	id, err := newUserID()
	if err != nil {
		return s, err
	}
	s.Mode, s.Team = config.ModeTeam, &config.Team{User: id, Username: defaultUsername(g.env), Context: int(team.Context1M)}
	return s, nil
}

// away reports whether the person isn't connected to their team: its GPU may
// be on for the others.
func (g *stackGPU) away(r stackRef) bool {
	services := g.env.services(r.home)
	return r.stack.IsTeam() && services.Supported() && !services.Installed(r.name)
}
