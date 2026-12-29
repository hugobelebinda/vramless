package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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
	r, err := g.env.loadStack(g.flag)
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
		Regions: []app.SetupRegion{}, Tiers: []app.SetupTier{}, Models: []app.SetupModel{}, Frontier: []app.SetupFrontier{},
		Providers: []app.SetupProvider{
			{ID: string(config.ProviderBedrock), Name: "Amazon Bedrock", Line: "In your own AWS account, on your AWS bill"},
			{ID: string(config.ProviderOpenRouter), Name: "OpenRouter", Line: "One key for many models. Only zero-retention providers"},
		},
	}
	if m, ok := cat.Find(r.stack.Model); ok {
		v.Model = m.ID // the config may hold an older name of it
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
		if r.stack.Provider == config.ProviderOpenRouter && !f.OnOpenRouter() || r.stack.Provider == config.ProviderBedrock && !f.OnBedrock() {
			continue
		}
		row := app.SetupFrontier{ID: n, Served: hybridServedName(n), Name: f.Name, Ready: f.OutOfBox(), Canada: f.Profiles["ca"] != "" || f.CallIn["ca"] != ""}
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
		v.Frontier = append(v.Frontier, app.SetupFrontier{ID: n, Served: hybridServedName(n), Name: a.Model, Where: a.Location, Ready: true})
		if v.Fallback == n || v.Hybrid == n {
			v.Provider = n
		}
	}
	return v, nil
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
		if age := g.env.now().Sub(kept.At); age >= 0 && age < scoresAge && !fresh {
			return kept, nil
		}
	}
	cat, err := g.load()
	if err != nil {
		return kept, err
	}
	v, err := readRegions(ctx, g.env, cat)
	if err != nil {
		return app.Scores{}, g.signIn(ctx, err)
	}
	out := app.Scores{At: g.env.now().UTC(), Types: map[string]map[string]app.Score{}, Quotas: map[string]app.Quota{}}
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
		out.Quotas[q.Region] = app.Quota{VCPUs: q.VCPUs, Asked: q.Asked, EnoughFor: q.EnoughFor, URL: q.URL}
	}
	if data, err := json.Marshal(out); err == nil && private.MkdirAll(filepath.Dir(path)) == nil {
		_ = os.WriteFile(path, data, 0o600) // only a copy: the next question asks AWS again
	}
	return out, nil
}

// signIn says what to do when err comes from missing or expired credentials:
// it is the first thing a new person meets, and AWS's own text is long.
func (g *stackGPU) signIn(ctx context.Context, err error) error {
	clients, cerr := g.env.awsClients(ctx, config.Regions[0])
	if cerr == nil {
		if _, cerr = awsx.Account(ctx, clients.STS); cerr == nil {
			return err // the credentials work: it is something else
		}
	}
	slog.Warn("the AWS credentials don't work", slog.String("error", cerr.Error()))
	return errors.New("You aren't signed in to AWS. In a terminal, run `aws sso login`, or `aws configure` the first time.") //nolint:staticcheck,revive // ST1005: a sentence on the screen
}

// Save changes the stack's settings. Another GPU, region or model, and the
// first setup, go through `vramless init`, which checks the account; it is run
// without --yes, so it makes no billed request. The rest is saved here as `up`
// saves its flags. With Start, or when the GPU runs, `vramless up` applies it.
func (g *stackGPU) Save(ctx context.Context, c app.SetupChange) error {
	g.saving.Lock()
	defer g.saving.Unlock()
	r, err := g.env.loadStack(g.flag)
	if err != nil {
		return err
	}
	if r.stack.IsTeam() {
		return errors.New("this GPU is your team's: change it with `vramless up --team-update` in a terminal")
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
	deployed, _, err := tf.Deployed(r.dir)
	if err != nil {
		return err
	}
	if deployed.Region != "" && deployed.Region != c.Region {
		return fmt.Errorf("your GPU is set up in %s and can't move: delete it first with `vramless down --remove` in a terminal", city(deployed.Region))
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
	if moved {
		if err := g.runInit(ctx, r, want); err != nil {
			return err
		}
	}
	if err := g.write(r.name, want); err != nil {
		return err
	}
	switch state := g.Status(ctx).State; {
	case !c.GPU:
		return nil
	case state == "ready" && moved:
		return g.restart(ctx)
	case state == "ready", c.Start && (state == "off" || state == "not_deployed"):
		return g.up()
	}
	return nil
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
			return errors.New("connect OpenRouter first: run `vramless init --provider openrouter` in a terminal")
		}
		return err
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
	if why := initProblem(data); why != "" {
		return errors.New(why)
	}
	return fmt.Errorf("check your account: %w", err)
}

// initProblem is what init's plain output says is wrong: the failed checks,
// each with its fix, else its last line.
func initProblem(out []byte) string {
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
	r, err := g.env.loadStack(g.flag)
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
	v := app.Account{Profile: os.Getenv("AWS_PROFILE"), Profiles: awsProfiles()}
	if v.Profile == "" {
		v.Profile = "default"
	}
	if !slices.Contains(v.Profiles, v.Profile) {
		v.Profiles = append([]string{v.Profile}, v.Profiles...)
	}
	r, err := g.env.loadStack(g.flag)
	if err != nil {
		return v, err
	}
	clients, err := g.env.awsClients(ctx, r.stack.Region)
	if err != nil {
		v.Problem = err.Error()
		return v, nil
	}
	account, check := awsx.Credentials(ctx, clients, false)
	if account == "" {
		v.Problem = strings.TrimSuffix(check.Problem+": "+check.Fix, ": ")
		return v, nil
	}
	v.Account = account[max(0, len(account)-4):]
	return v, nil
}

// awsProfiles are the names in the AWS config files, without reading a key.
func awsProfiles() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return []string{}
	}
	names := []string{}
	for env, file := range map[string]string{"AWS_CONFIG_FILE": "config", "AWS_SHARED_CREDENTIALS_FILE": "credentials"} {
		path := os.Getenv(env)
		if path == "" {
			path = filepath.Join(home, ".aws", file)
		}
		data, err := os.ReadFile(path) //nolint:gosec // G703: the AWS CLI's own files, where its variables say
		if err != nil {
			continue
		}
		for line := range strings.SplitSeq(string(data), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "[") || !strings.HasSuffix(line, "]") {
				continue
			}
			name := strings.TrimSpace(line[1 : len(line)-1])
			profile, ok := strings.CutPrefix(name, "profile ")
			if !ok && name != "default" && file == "config" {
				continue // an sso-session or services section
			}
			if profile = strings.TrimSpace(profile); !slices.Contains(names, profile) {
				names = append(names, profile)
			}
		}
	}
	slices.Sort(names)
	return names
}

// useProfile makes every AWS call and every command the app runs use the
// profile; empty goes back to the environment the app was started with.
func useProfile(original string, wasSet bool) func(string) {
	return func(name string) {
		switch {
		case name != "":
			_ = os.Setenv("AWS_PROFILE", name)
		case wasSet:
			_ = os.Setenv("AWS_PROFILE", original)
		default:
			_ = os.Unsetenv("AWS_PROFILE")
		}
	}
}
