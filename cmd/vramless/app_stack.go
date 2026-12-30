package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/catalog"
	"github.com/momoElbn/vramless/internal/config"
	"github.com/momoElbn/vramless/internal/meter"
	"github.com/momoElbn/vramless/internal/private"
	"github.com/momoElbn/vramless/internal/tf"
)

var _ app.Stack = (*stackGPU)(nil)

// regionCities are the regions as the app names them.
var regionCities = map[string]string{
	"ca-central-1": "Montreal", "us-east-1": "Virginia", "us-east-2": "Ohio", "us-west-2": "Oregon",
}

func city(region string) string {
	if c := regionCities[region]; c != "" {
		return c
	}
	return region
}

// tierGPUs are the graphics cards of the tiers' instance types (g6, g7, g7e).
var tierGPUs = map[catalog.Tier][2]string{
	catalog.TierBudget:  {"NVIDIA L4", "24 GB"},
	catalog.TierPremium: {"RTX PRO 4500", "32 GB"},
	catalog.TierTeam:    {"RTX PRO 6000", "96 GB"},
}

// families are the models' names as their makers write them, and their logo
// (internal/app/ui/logos). A family that isn't here shows its catalog name.
var families = map[string][2]string{
	"qwen4-35b":        {"Qwen4 35B-A3B", "qwen"},
	"muse-glimmer-1.5": {"Muse Glimmer 1.5 30B", "muse"},
}

// Setup reads the config and the catalog; it asks AWS nothing.
func (g *stackGPU) Setup(context.Context) (app.Setup, error) {
	var v app.Setup
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return v, err
	}
	cat, err := g.load()
	if err != nil {
		return v, err
	}
	deployed, _, err := tf.Deployed(r.dir)
	if err != nil {
		return v, err
	}
	v = app.Setup{
		Stack: r.name, Configured: config.Configured(r.path, r.name), Deployed: deployed.Region != "", Team: r.stack.IsTeam(), GPU: !r.stack.NoGPU(),
		Region: r.stack.Region, Model: r.stack.Model, Fallback: r.stack.Fallback, Hybrid: r.stack.Hybrid, Provider: string(r.stack.Provider),
		Canada: catalog.Country(r.stack.Region) == "ca" && r.stack.Routing == catalog.RoutingCountry,
		Idle:   int(r.stack.IdleTimeout.Std().Minutes()), Default: cat.DefaultFallback(),
		Regions: []app.SetupRegion{}, Tiers: []app.SetupTier{}, Models: []app.SetupModel{}, Frontier: []app.SetupFrontier{}, Bedrock: []app.SetupBedrock{},
		Providers: []app.SetupProvider{
			{ID: string(config.ProviderBedrock), Name: "Amazon Bedrock", Line: "In your own AWS account, on your AWS bill"},
			{ID: string(config.ProviderOpenRouter), Name: "OpenRouter", Line: "One key for many models. Only zero-retention providers"},
		},
	}
	if m, ok := cat.Find(r.stack.Model); ok {
		v.Model = m.ID // the config may hold an older name of it
	}
	if own := ownName(r.cfg, r.path); v.Team && own != "" {
		if v.Own, err = ownSetup(r, own); err != nil {
			return v, err
		}
	}
	for _, id := range config.Regions {
		v.Regions = append(v.Regions, app.SetupRegion{ID: id, City: city(id)})
	}
	scores := map[string]*float64{}
	if g.coding != nil {
		if cs, err := g.coding(); err == nil && cs != nil {
			v.Bench = cs.Benchmark
			for name, s := range cs.Models {
				scores[name] = s.Score
			}
		}
	}
	for _, t := range catalog.Tiers {
		models := tierModels(cat, t)
		if len(models) == 0 {
			continue
		}
		v.Tiers = append(v.Tiers, app.SetupTier{ID: string(t), Name: capitalize(string(t)), GPU: tierGPUs[t][0], VRAM: tierGPUs[t][1]})
		for _, m := range models {
			name := families[m.Family]
			if name[0] == "" {
				name[0] = m.Family
			}
			v.Models = append(v.Models, app.SetupModel{ID: m.ID, Served: servedName(m), Tier: string(t), Family: name[0], Brand: name[1],
				Context: m.Variant, Score: scores[m.Family], Types: m.InstanceTypes, Notice: strings.TrimSpace(m.Notice)})
		}
	}
	names := slices.Collect(func(yield func(string) bool) {
		for n := range cat.Fallbacks {
			if !yield(n) {
				return
			}
		}
	})
	slices.SortFunc(names, func(a, b string) int {
		fa, fb := cat.Fallbacks[a], cat.Fallbacks[b]
		rank := func(f catalog.Fallback) int {
			switch {
			case f.Default:
				return 0
			case f.OutOfBox():
				return 1
			}
			return 2
		}
		if d := rank(fa) - rank(fb); d != 0 {
			return d
		}
		return strings.Compare(fa.Name, fb.Name)
	})
	for _, n := range names {
		f := cat.Fallbacks[n]
		if ids := bedrockIDs(f, r.stack.Region, v.Canada); len(ids) > 0 {
			v.Bedrock = append(v.Bedrock, app.SetupBedrock{ID: n, Name: f.Name, IDs: ids, Ready: f.OutOfBox()})
		}
		if r.stack.Provider == config.ProviderOpenRouter && !f.OnOpenRouter() || r.stack.Provider == config.ProviderBedrock && !f.OnBedrock() {
			continue
		}
		row := app.SetupFrontier{ID: n, Served: hybridServedName(n), Name: f.Name, Ready: f.OutOfBox(), Canada: f.Profiles["ca"] != "" || f.CallIn["ca"] != "", Images: !f.NoImages, Efforts: effortsOf(f.Efforts)}
		if route, err := f.Route(r.stack.Region, catalog.RoutingAuto); err == nil && f.OnBedrock() {
			row.In, row.Out = route.Prices.In, route.Prices.Out
			switch {
			case route.OnDemand:
				row.Where = city(route.Region)
			case route.Geo == "ca":
				row.Where = "Canada"
			case route.Geo == catalog.GeoUS:
				row.Where = "the US"
			default:
				row.Where = "any region"
			}
		}
		v.Frontier = append(v.Frontier, row)
	}
	for n, a := range r.cfg.APIs {
		v.Providers = append(v.Providers, app.SetupProvider{ID: n, Name: "Your API " + n, Line: a.Model + ", in " + a.Location})
		v.Frontier = append(v.Frontier, app.SetupFrontier{ID: n, Served: hybridServedName(n), Name: a.Model, Where: a.Location, Ready: true, Images: true})
		if v.Fallback == n || v.Hybrid == n {
			v.Provider = n
		}
	}
	return v, nil
}

// ownSetup is the person's own GPU, which waits while the app is on a team's.
func ownSetup(r stackRef, name string) (*app.SetupOwn, error) {
	deployed, _, err := tf.Deployed(tf.StackDir(r.home, name))
	if err != nil {
		return nil, err
	}
	s := r.cfg.Stacks[name]
	v := &app.SetupOwn{Deployed: deployed.Region != "", SetupChange: app.SetupChange{
		Region: cmp.Or(deployed.Region, s.Region), Model: s.Model, GPU: !s.NoGPU(), Fallback: s.Fallback, Hybrid: s.Hybrid, Provider: string(s.Provider),
		Canada: catalog.Country(s.Region) == "ca" && s.Routing == catalog.RoutingCountry, Idle: int(s.IdleTimeout.Std().Minutes()),
	}}
	for _, name := range []string{s.Fallback, s.Hybrid} {
		if own := ownAPIName(r.cfg, name); own != "" {
			v.Provider = own
		}
	}
	return v, nil
}

// bedrockIDs are the model's IDs on Bedrock, the one of the region's route first.
// canada: only one that keeps requests in Canada.
func bedrockIDs(f catalog.Fallback, region string, canada bool) []string {
	if !f.OnBedrock() {
		return nil
	}
	if canada {
		if route, err := f.Route(region, catalog.RoutingCountry); err == nil {
			return []string{route.ProfileID}
		}
		return nil
	}
	var ids []string
	if route, err := f.Route(region, catalog.RoutingAuto); err == nil {
		ids = append(ids, route.ProfileID)
	}
	for _, id := range append([]string{f.Profiles[catalog.GeoUS], f.Profiles[catalog.GeoGlobal]}, f.BedrockModelID) {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

// scoresAge is how long the app shows the same scores: AWS limits how often an
// account may ask, and they change over hours.
const scoresAge = 30 * time.Minute

// Scores are those of `vramless scores`, kept in ~/.vramless/app-scores.json.
func (g *stackGPU) Scores(ctx context.Context, fresh bool) (app.Scores, error) {
	g.scoring.Lock() // two questions at once would ask AWS twice
	defer g.scoring.Unlock()
	path := filepath.Join(filepath.Dir(g.log), "app-scores.json")
	var kept app.Scores
	if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &kept) == nil {
		if age := g.env.now().Sub(kept.At); age >= 0 && age < scoresAge && !fresh && kept.VCPUs != nil {
			return kept, nil
		}
	}
	cat, err := g.load()
	if err != nil {
		return kept, err
	}
	v, err := readRegions(ctx, g.env, cat)
	if err != nil {
		return app.Scores{}, g.orSignIn(ctx, err)
	}
	out := app.Scores{At: g.env.now().UTC(), Types: map[string]map[string]app.Score{}, Quotas: map[string]app.Quota{}, VCPUs: map[string]int32{}}
	for _, t := range v.Tiers {
		for _, gpu := range t.GPUs {
			row := map[string]app.Score{}
			for _, s := range gpu.Regions {
				cell := app.Score{Score: s.Score}
				if s.SpotHigh != nil {
					cell.Price = *s.SpotHigh
				}
				row[s.Region] = cell
			}
			out.Types[gpu.InstanceType] = row
		}
	}
	for _, q := range v.Quotas {
		out.Quotas[q.Region] = app.Quota{VCPUs: q.VCPUs, Asked: q.Asked, URL: q.URL}
	}
	// By type: a tier's models don't all run on its smallest one.
	if clients, err := g.env.awsClients(ctx, config.Regions[0]); err == nil {
		if vcpus, err := awsx.VCPUs(ctx, clients.EC2, slices.Sorted(maps.Keys(out.Types))); err == nil {
			out.VCPUs = vcpus
		}
	}
	if data, err := json.Marshal(out); err == nil && private.MkdirAll(filepath.Dir(path)) == nil {
		_ = os.WriteFile(path, data, 0o600) // only a copy: the next question asks AWS again
	}
	return out, nil
}

// Save changes the stack's settings. Another GPU, region or model, and the
// first setup, go through `vramless init`, which checks the account; it is run
// without --yes, so it makes no billed request. The rest is saved here as `up`
// saves its flags. With Start, or when the GPU runs, `vramless up` applies it.
func (g *stackGPU) Save(ctx context.Context, c app.SetupChange) error {
	g.saving.Lock()
	defer g.saving.Unlock()
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return err
	}
	cat, err := g.load()
	if err != nil {
		return err
	}
	if c.Idle < 1 || c.Idle > 24*60 {
		return errors.New("the idle time must be 1 minute to 24 hours")
	}
	if err := checkRegion(c.Region); err != nil {
		return err
	}
	left := "" // the team the person leaves for a GPU of their own
	if r.stack.IsTeam() || !config.Configured(r.path, r.name) {
		if out := g.signedOut(ctx); out != nil {
			return out
		}
		own, err := g.ownRef(ctx, r, c.Region, c.Whose)
		if err != nil {
			return err
		}
		if r.stack.IsTeam() && own.name != r.name {
			left = r.name
		}
		r = own
	}
	deployed, _, err := tf.Deployed(r.dir)
	if err != nil {
		return err
	}
	if deployed.Region != "" && deployed.Region != c.Region {
		return fmt.Errorf("your GPU is set up in %s and can't move: delete it from AWS first, in the settings", city(deployed.Region))
	}
	want, err := changed(r, cat, c)
	if err != nil {
		return err
	}
	if want.Provider == config.ProviderOpenRouter && r.stack.Provider != config.ProviderOpenRouter {
		if err := g.openRouterConnected(ctx, r); err != nil {
			return err
		}
	}
	current := r.stack.Model
	if m, ok := cat.Find(current); ok {
		current = m.ID
	}
	first := !config.Configured(r.path, r.name)
	moved := first || c.GPU && (r.stack.NoGPU() || current != c.Model || r.stack.Region != c.Region)
	if moved || c.Start {
		if out := g.signedOut(ctx); out != nil {
			return out
		}
		if m, _ := cat.Find(want.Model); moved && c.GPU && m.Tier == catalog.TierTeam {
			if want, err = g.makeTeam(ctx, cat, want); err != nil {
				return err
			}
		}
		// Saved without a start, a GPU can wait for its quota.
		if c.GPU && (c.Start || deployed.Region != "" && g.status(ctx).State == "ready") {
			if err := g.enoughQuota(ctx, cat, want); err != nil {
				return err
			}
		}
	}
	was := ""
	if !c.GPU && left == "" {
		was = g.status(ctx).State
	}
	if moved {
		if err := g.runInit(ctx, r, want); err != nil {
			return err
		}
	}
	if err := g.write(r.name, want); err != nil {
		return err
	}
	if g.env.stackName(g.which()) != r.name {
		if err := g.use(r.name); err != nil {
			return err
		}
	}
	apply := func(ctx context.Context) error { return g.apply(ctx, r.name, c, deployed.Region != "", moved, was) }
	if left == "" {
		return apply(ctx)
	}
	return g.downThen(func() error {
		if err := g.reload(); err != nil {
			return err
		}
		return apply(context.WithoutCancel(ctx))
	}, "--stack", left)
}

// apply has the GPU, or without one the gateway, do what was saved.
func (g *stackGPU) apply(ctx context.Context, name string, c app.SetupChange, deployed, moved bool, was string) error {
	switch state := g.status(ctx).State; {
	case !c.GPU:
		return g.withoutGPU(name, was)
	case state == "ready" && moved:
		return g.restart(ctx)
	case state == "ready", c.Start && (state == "off" || state == "not_deployed"):
		return g.up()
	case deployed && state != "starting": // else the end of the start does it
		g.applySaved(ctx)
	}
	return nil
}

// applySaved gives opencode the models of the settings as they are now, and has
// the app start opencode and the gateway again with them: with the GPU off, no
// `vramless up` does it. The settings are saved whatever comes of it, and the
// next Start does the same.
func (g *stackGPU) applySaved(ctx context.Context) {
	if r, err := g.env.loadStack(g.which()); err == nil && !r.stack.NoGPU() && !r.stack.IsTeam() {
		if _, err := configureStack(ctx, g.env.opencodeEnv, g.load, r.cfg, r.name, r.stack, false, io.Discard, io.Discard); err != nil {
			slog.Warn("opencode doesn't have the new settings yet", "error", err)
		}
	}
	if g.started != nil {
		g.started()
	}
}

// withoutGPU runs `vramless up` for a stack that has no GPU any more, or never
// had one: it makes the key and the gateway that the frontier model answers
// through. A GPU that is on, as was says, is turned off first.
func (g *stackGPU) withoutGPU(name, was string) error {
	if was != "ready" && was != "starting" {
		return g.up()
	}
	return g.downThen(g.up, "--stack", name, "--keep-gateway")
}

// downThen runs `vramless down` with args in the background, and next after it.
func (g *stackGPU) downThen(next func() error, args ...string) error {
	ended, err := g.down(args...)
	if err != nil {
		return err
	}
	go func() {
		err := <-ended
		g.mu.Lock()
		g.stopping = false
		g.mu.Unlock()
		if err == nil {
			err = next()
		}
		if err != nil {
			g.mu.Lock()
			g.failure = err.Error()
			g.mu.Unlock()
		}
	}()
	return nil
}

// enoughQuota says when the account's Spot quota doesn't cover the stack's GPU:
// init lets that pass and up refuses it, by when the person has left the setup,
// and a GPU that ran is off. A quota that can't be read is left to up.
func (g *stackGPU) enoughQuota(ctx context.Context, cat *catalog.Catalog, s config.Stack) error {
	m, ok := cat.Find(s.Model)
	if !ok || !slices.Contains(catalog.Tiers, m.Tier) { // a trial on a CPU has another quota
		return nil
	}
	clients, err := g.env.awsClients(ctx, s.Region)
	if err != nil {
		return nil //nolint:nilerr // up says it
	}
	need, err := awsx.SmallestVCPUs(ctx, clients.EC2, m.InstanceTypes)
	if err != nil {
		return nil //nolint:nilerr // up says it
	}
	have, asked, err := awsx.GPUSpotQuota(ctx, clients)
	if err != nil || have >= need {
		return nil //nolint:nilerr // up says it
	}
	text := fmt.Sprintf("Your AWS quota in %s is %d vCPUs and this GPU needs %d.", city(s.Region), have, need)
	if asked > 0 {
		text += fmt.Sprintf(" AWS is still looking at your request for %d.", asked)
	}
	return app.Needs{What: "quota", Text: text}
}

// changed is the stack with the person's choices, checked against the catalog.
func changed(r stackRef, cat *catalog.Catalog, c app.SetupChange) (config.Stack, error) {
	s := r.stack
	s.Region, s.IdleTimeout = c.Region, config.Duration(time.Duration(c.Idle)*time.Minute)
	s.GPU = ""
	if c.GPU {
		m, ok := cat.Find(c.Model)
		if !ok || !m.Enabled() {
			return s, fmt.Errorf("there is no model %q", c.Model)
		}
		s.Model = m.ID
	} else {
		s.GPU, c.Hybrid = config.GPUOff, config.HybridOff
		if c.Fallback == config.FallbackOff {
			c.Fallback = cat.DefaultFallback()
		}
	}
	s.Fallback, s.Hybrid = c.Fallback, c.Hybrid
	switch _, api := r.cfg.APIs[c.Provider]; {
	case api:
		for _, name := range []*string{&s.Fallback, &s.Hybrid} {
			if *name != config.FallbackOff {
				*name = c.Provider
			}
		}
	case c.Provider == string(config.ProviderBedrock) || c.Provider == string(config.ProviderOpenRouter):
		s.Provider = config.Provider(c.Provider)
		for _, name := range []*string{&s.Fallback, &s.Hybrid} {
			f, known := cat.Fallbacks[*name]
			offered := known && (s.Provider == config.ProviderBedrock && f.OnBedrock() || s.Provider == config.ProviderOpenRouter && f.OnOpenRouter())
			if *name != config.FallbackOff && !offered {
				*name = cat.DefaultFallback() // from another provider, or one's own API
			}
		}
	default:
		return s, fmt.Errorf("there is no provider %q", c.Provider)
	}
	// Requests are answered while the GPU starts by whoever can.
	switch {
	case s.Fallback == config.FallbackOff:
		s.ColdPolicy = config.ColdWait
	case r.stack.Fallback == config.FallbackOff || !config.Configured(r.path, r.name):
		s.ColdPolicy = config.ColdFallback
	}
	if c.Canada {
		if catalog.Country(s.Region) != "ca" || s.Provider != config.ProviderBedrock {
			return s, errors.New("to keep your data in Canada, the GPU must be in Montreal and frontier models on Bedrock")
		}
		// The backups run in Virginia.
		s.Routing, s.Backups = catalog.RoutingCountry, nil
	} else {
		s.Routing = catalog.RoutingAuto
		if r.stack.Routing == catalog.RoutingGlobal && s.Provider == config.ProviderBedrock {
			s.Routing = catalog.RoutingGlobal
		}
		var err error
		if s.Backups, err = chooseBackups(cat, s, frontierPlan{apiName: ownAPIName(r.cfg, s.Fallback)}, ""); err != nil {
			return s, err
		}
	}
	if _, _, _, _, err := resolveFallback(cat, r.cfg, s); err != nil {
		return s, err
	}
	if s.Hybrid != config.HybridOff {
		if _, err := resolveHybrid(cat, r.cfg, s); err != nil {
			return s, err
		}
	}
	return s, nil
}

func ownAPIName(cfg *config.Config, name string) string {
	if _, ok := cfg.APIs[name]; ok {
		return name
	}
	return ""
}

func (g *stackGPU) openRouterConnected(ctx context.Context, r stackRef) error {
	clients, err := g.env.awsClients(ctx, r.stack.Region)
	if err != nil {
		return err
	}
	if _, err := awsx.ReadSecret(ctx, clients.SSM, awsx.OpenRouterKeyParam(r.name)); err != nil {
		if errors.Is(err, awsx.ErrNotFound) {
			return app.Needs{What: "openrouter", Text: "Connect OpenRouter first"}
		}
		return g.orSignIn(ctx, err)
	}
	return nil
}

// write saves the stack as the person wants it: after init, which knows
// nothing of a routing, and alone when only small things changed.
func (g *stackGPU) write(name string, want config.Stack) error {
	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if cfg.Stacks == nil {
		cfg.Stacks = map[string]config.Stack{}
	}
	dropDefault(cfg, path)
	cfg.Stacks[name] = want
	if err := cfg.Validate(); err != nil {
		return err
	}
	return config.Save(path, cfg)
}

// runInit runs `vramless init` with an answer to every question and waits for
// it. Its first problem is the error.
func (g *stackGPU) runInit(ctx context.Context, r stackRef, want config.Stack) error {
	args := []string{"init", "--stack", r.name, "--region", want.Region, "--fallback", want.Fallback, "--idle-timeout", want.IdleTimeout.String()}
	if want.NoGPU() {
		args = append(args, "--gpu", "off")
	} else {
		args = append(args, "--gpu", "on", "--model", want.Model, "--hybrid", want.Hybrid)
	}
	if ownAPIName(r.cfg, want.Fallback) == "" && ownAPIName(r.cfg, want.Hybrid) == "" {
		args = append(args, "--provider", string(want.Provider))
	}
	path := filepath.Join(filepath.Dir(g.log), "app-init.log")
	if err := private.MkdirAll(filepath.Dir(path)); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(path), err)
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	p, err := g.start(args, out)
	if err != nil {
		_ = out.Close()
		return fmt.Errorf("check your account: %w", err)
	}
	done := make(chan error, 1)
	go func() { done <- p.Wait() }()
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = p.Kill()
		err = errors.Join(ctx.Err(), <-done)
	}
	_ = out.Close()
	if err == nil {
		return nil
	}
	data, _ := os.ReadFile(path)
	if why := logProblem(data); why != "" {
		return errors.New(why)
	}
	return fmt.Errorf("check your account: %w", err)
}

// logProblem is what the plain output of init, up or down says is wrong: the
// failed checks, each with its fix, else its last line.
func logProblem(out []byte) string {
	var problems []string
	last := ""
	sc := bufio.NewScanner(bytes.NewReader(out))
	fix := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		last = strings.TrimPrefix(line, "vramless: ")
		switch after, failed := strings.CutPrefix(line, "FAIL "); {
		case failed:
			problems, fix = append(problems, strings.TrimSpace(after)), true
		case fix && strings.HasPrefix(line, "Fix: "):
			problems[len(problems)-1] += ": " + strings.TrimPrefix(line, "Fix: ")
			fix = false
		}
	}
	if len(problems) > 0 {
		return strings.Join(problems, ". ")
	}
	return last
}

// restart turns the GPU off and on again with the new settings, in the
// background: turning it off takes a while.
func (g *stackGPU) restart(ctx context.Context) error {
	g.mu.Lock()
	if g.starting || g.stopping || g.restarting {
		g.mu.Unlock()
		return errors.New("saved; the GPU is starting or stopping already, so restart it when it's done")
	}
	g.restarting = true
	g.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		defer cancel()
		err := g.Stop(ctx)
		if err == nil {
			err = g.up()
		}
		g.mu.Lock()
		g.restarting = false
		if err != nil {
			g.failure = err.Error()
		}
		g.mu.Unlock()
	}()
	return nil
}

// Usage is the usage database's, by day and by opencode session.
func (g *stackGPU) Usage(ctx context.Context, days int) (app.Usage, error) {
	v := app.Usage{Days: []app.UsageDay{}, Tasks: map[string]app.UsageTask{}}
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return v, err
	}
	v.NoGPU = r.stack.NoGPU()
	now := g.env.now().UTC()
	since := now.Truncate(24*time.Hour).AddDate(0, 0, 1-days)
	reqs, ups, err := usageRows(ctx, meter.Filter{Stack: r.name, Since: since, Until: now})
	if err != nil {
		return v, err
	}
	var prices meter.Prices
	if len(reqs) > 0 {
		// Without prices the costs are null, which the screen says.
		if prices, err = frontierPrices(ctx, g.load, r.cfg, r.stack, g.env.frontier.openRouter); err != nil {
			prices = meter.Prices{}
		}
	}
	byDay := map[string]meter.Group{}
	for _, gr := range meter.Summarize(r.name, since, now, meter.ByDay, prices, reqs, ups).Groups {
		byDay[gr.Key] = gr
	}
	zero := 0.0
	for i := range days {
		key := since.AddDate(0, 0, i).Format(time.DateOnly)
		d := app.UsageDay{Day: key, GPU: &zero, Frontier: &zero}
		if gr, ok := byDay[key]; ok {
			d.Requests = gr.Requests
			d.Frontier = frontierCost(gr)
			if gr.GPU != nil {
				d.Hours, d.GPU = gr.GPU.Hours, gpuCost(gr.GPU)
			}
		}
		v.Days = append(v.Days, d)
	}
	for _, gr := range meter.Summarize(r.name, since, now, meter.BySession, prices, reqs, ups).Groups {
		t := app.UsageTask{Frontier: frontierCost(gr), Cost: gr.TotalCostUSD}
		if gr.GPU != nil {
			t.Minutes = gr.GPU.Hours * 60
		} else if gr.GPURequests == 0 {
			t.Cost = t.Frontier
		}
		v.Tasks[gr.Key] = t
	}
	return v, nil
}

// Answered reads the gateway's rows of one opencode session.
func (g *stackGPU) Answered(ctx context.Context, session string) ([]app.Answered, error) {
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return nil, err
	}
	rows, _, err := usageRows(ctx, meter.Filter{Stack: r.name, Session: session})
	if err != nil {
		return nil, err
	}
	var out []app.Answered
	for _, q := range rows {
		if q.Status != 200 || q.Backend == meter.BackendNone {
			continue
		}
		out = append(out, app.Answered{At: q.TS.UnixMilli(), Until: q.TS.Add(q.Duration).UnixMilli(), Backend: q.Backend, Model: q.FrontierModel, Reason: q.FallbackReason})
	}
	return out, nil
}

// frontierCost is a group's frontier cost: 0 when no frontier model answered,
// nil when one did at a price that isn't known.
func frontierCost(gr meter.Group) *float64 {
	if gr.FrontierRequests == 0 {
		zero := 0.0
		return &zero
	}
	return gr.FrontierCostUSD
}

func gpuCost(gpu *meter.GPU) *float64 {
	if gpu.UnpricedHours > 0 {
		return nil
	}
	return &gpu.CostUSD
}

// Account is who the credentials belong to, and the profiles there are.
func (g *stackGPU) Account(ctx context.Context) (app.Account, error) {
	files := awsFiles()
	v := app.Account{Profile: awsProfile(), Profiles: files.Profiles()}
	v.Style = string(files.Style(v.Profile))
	if !slices.Contains(v.Profiles, v.Profile) {
		v.Profiles = append([]string{v.Profile}, v.Profiles...)
	}
	r, err := g.env.loadStack(g.which())
	if err != nil {
		return v, err
	}
	if out := g.signedOut(ctx); out != nil {
		v.Problem = out.Error()
		return v, nil
	}
	clients, err := g.env.awsClients(ctx, r.stack.Region)
	if err != nil {
		v.Problem = err.Error()
		return v, nil
	}
	account, err := awsx.Account(ctx, clients.STS)
	if err != nil {
		v.Problem = "AWS doesn't answer: are you online?"
		return v, nil
	}
	v.Account = account[max(0, len(account)-4):]
	return v, nil
}

// awsKeyVars are the credentials an environment can hold. AWS's SDKs and
// Terraform take them before any profile.
var awsKeyVars = []string{"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY", "AWS_SESSION_TOKEN", "AWS_WEB_IDENTITY_TOKEN_FILE"}

// useProfile makes every AWS call and every command the app runs use the
// profile, also where the environment holds keys; empty goes back to the
// environment the app was started with.
func useProfile() func(string) {
	original := map[string]string{}
	for _, name := range append([]string{"AWS_PROFILE"}, awsKeyVars...) {
		if v, ok := os.LookupEnv(name); ok {
			original[name] = v
		}
	}
	return func(profile string) {
		if profile != "" {
			_ = os.Setenv("AWS_PROFILE", profile)
			for _, name := range awsKeyVars {
				_ = os.Unsetenv(name)
			}
			return
		}
		_ = os.Unsetenv("AWS_PROFILE")
		for name, v := range original {
			_ = os.Setenv(name, v)
		}
	}
}
