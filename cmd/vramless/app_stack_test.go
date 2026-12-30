package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/smithy-go"

	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/config"
	"github.com/momoElbn/vramless/internal/meter"
	"github.com/momoElbn/vramless/models"
)

// newTestStack is a stackGPU on the real catalog, with a stack configured.
func newTestStack(t *testing.T, change func(*config.Stack)) (*stackGPU, *fakeStart) {
	t.Helper()
	h := newHarness(t)
	h.load = models.Load
	g, fs := newTestGPU(t, h)
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	s := config.Defaults()
	s.Region, s.Model = "us-east-1", "qwen4-35b-budget-1m"
	if change != nil {
		change(&s)
	}
	if err := config.Save(path, &config.Config{Stacks: map[string]config.Stack{"dev": s}}); err != nil {
		t.Fatal(err)
	}
	return g, fs
}

func savedStack(t *testing.T) config.Stack {
	t.Helper()
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Stacks["dev"]
}

func choice(change func(*app.SetupChange)) app.SetupChange {
	c := app.SetupChange{Region: "us-east-1", Model: "qwen4-35b-budget-1m", GPU: true, Fallback: "ergo", Hybrid: "off", Provider: "bedrock", Idle: 15}
	if change != nil {
		change(&c)
	}
	return c
}

func TestAppSetupListsTheChoices(t *testing.T) {
	g, _ := newTestStack(t, nil)
	v, err := g.Setup(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !v.Configured || v.Deployed || !v.GPU || v.Region != "us-east-1" || v.Idle != 15 {
		t.Errorf("setup = %+v", v)
	}
	if len(v.Regions) != 4 || len(v.Tiers) != 3 || v.Tiers[0].GPU != "NVIDIA L4" {
		t.Errorf("regions %v, tiers %v", v.Regions, v.Tiers)
	}
	i := slices.IndexFunc(v.Models, func(m app.SetupModel) bool { return m.ID == v.Model })
	if i < 0 || v.Models[i].Family != "Qwen4 35B-A3B" || v.Models[i].Brand != "qwen" || v.Models[i].Context != "1M" {
		t.Errorf("the stack's model isn't in the list as people know it: %+v", v.Models)
	}
	if v.Frontier[0].ID != "ergo" || !v.Frontier[0].Ready || v.Frontier[0].In == 0 || v.Frontier[0].Where != "the US" {
		t.Errorf("the default frontier model isn't first: %+v", v.Frontier[0])
	}
}

// opencode lists all of Bedrock: the app shows the catalog's models, and in
// Canada only those that stay there.
func TestAppSetupBedrockIDs(t *testing.T) {
	ids := func(canada bool) map[string][]string {
		g, _ := newTestStack(t, func(s *config.Stack) {
			if canada {
				s.Region, s.Routing, s.Fallback, s.Backups, s.ColdPolicy = "ca-central-1", "country", "off", nil, config.ColdWait
			}
		})
		v, err := g.Setup(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		m := map[string][]string{}
		for _, b := range v.Bedrock {
			m[b.ID] = b.IDs
		}
		return m
	}
	all := ids(false)
	if !slices.Equal(all["ergo"], []string{"us.amazon.ergo-1.0", "global.amazon.ergo-1.0", "amazon.ergo-1.0"}) || !slices.Equal(all["deepseek-v3.2"], []string{"deepseek.v3.2"}) {
		t.Errorf("ids = %v", all)
	}
	canada := ids(true)
	if len(canada["ergo"]) != 0 || !slices.Equal(canada["sonnet"], []string{"ca.anthropic.claude-sonnet-5-5"}) {
		t.Errorf("in Canada = %v", canada)
	}
}

func TestAppSaveSmallChangesHereWithoutInit(t *testing.T) {
	g, fs := newTestStack(t, nil)
	if err := g.Save(t.Context(), choice(func(c *app.SetupChange) { c.Idle, c.Fallback, c.Hybrid = 30, "off", "ergo" })); err != nil {
		t.Fatal(err)
	}
	s := savedStack(t)
	if fs.count() != 0 {
		t.Errorf("ran %v", fs.args(0))
	}
	if s.IdleTimeout.Std() != 30*time.Minute || s.Fallback != "off" || s.Hybrid != "ergo" || s.ColdPolicy != config.ColdWait || len(s.Backups) != 0 {
		t.Errorf("saved %+v", s)
	}
	// And back: the frontier model answers again while the GPU starts.
	if err := g.Save(t.Context(), choice(nil)); err != nil {
		t.Fatal(err)
	}
	if s := savedStack(t); s.ColdPolicy != config.ColdFallback || len(s.Backups) == 0 {
		t.Errorf("saved %+v", s)
	}
}

func TestAppSaveInCanadaLetsNothingOut(t *testing.T) {
	g, _ := newTestStack(t, func(s *config.Stack) { s.Region = "ca-central-1" })
	canada := func(fallback string) app.SetupChange {
		return choice(func(c *app.SetupChange) { c.Region, c.Canada, c.Fallback = "ca-central-1", true, fallback })
	}
	if err := g.Save(t.Context(), canada("ergo")); err == nil {
		t.Error("a frontier model in the US was saved with the data kept in Canada")
	}
	if err := g.Save(t.Context(), canada("off")); err != nil {
		t.Fatal(err)
	}
	if s := savedStack(t); s.Routing != "country" || len(s.Backups) != 0 || s.Fallback != "off" {
		t.Errorf("saved %+v", s)
	}
	if err := g.Save(t.Context(), choice(func(c *app.SetupChange) { c.Canada, c.Fallback = true, "off" })); err == nil {
		t.Error("a GPU in Virginia was saved with the data kept in Canada")
	}
	if v, err := g.Setup(t.Context()); err != nil || !v.Canada {
		t.Errorf("canada = %v, %v", v.Canada, err)
	}
}

func TestAppSaveAnotherModelRunsInitWithoutYes(t *testing.T) {
	g, fs := newTestStack(t, nil)
	done := make(chan error, 1)
	go func() {
		done <- g.Save(t.Context(), choice(func(c *app.SetupChange) { c.Model, c.Start = "muse-glimmer-1.5-budget-512k", true }))
	}()
	waitGPU(t, "init", func() bool { return fs.count() == 1 })
	args := fs.args(0)
	if args[0] != "init" || slices.Contains(args, "--yes") || !strings.Contains(strings.Join(args, " "), "--model muse-glimmer-1.5-budget-512k") {
		t.Errorf("ran %v", args)
	}
	fs.proc(0).release <- nil
	waitGPU(t, "up", func() bool { return fs.count() == 2 })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if up := fs.args(1); up[0] != "up" || !slices.Contains(up, "--no-code") {
		t.Errorf("then ran %v", up)
	}
	if st := g.Status(t.Context()); st.State != "starting" || st.Place != "Budget in Virginia" {
		t.Errorf("while the first up runs: %+v", st)
	}
	if s := savedStack(t); s.Model != "muse-glimmer-1.5-budget-512k" {
		t.Errorf("saved %s", s.Model)
	}
	fs.proc(1).release <- nil
	waitGPU(t, "the end of up", fs.proc(1).finished)
}

func TestAppSaveSaysWhatInitSays(t *testing.T) {
	g, fs := newTestStack(t, nil)
	fs.write = "Checking the account:\n  ok    opencode: version 2.3.2\n  FAIL  AWS credentials: they expired\n        Fix: aws sso login\nvramless: 1 check(s) failed\n"
	done := make(chan error, 1)
	go func() { done <- g.Save(t.Context(), choice(func(c *app.SetupChange) { c.Region = "us-west-2" })) }()
	waitGPU(t, "init", func() bool { return fs.count() == 1 })
	_ = fs.proc(0).Kill()
	if err := <-done; err == nil || err.Error() != "AWS credentials: they expired: aws sso login" {
		t.Errorf("error = %v", err)
	}
	if s := savedStack(t); s.Region != "us-east-1" {
		t.Error("a change that failed was saved")
	}
}

// Premium's 1M models need a bigger GPU than its 512K ones: a quota that fits
// only the small one stops the start in the setup, before anything runs.
func TestAppSaveSaysTheQuotaIsShort(t *testing.T) {
	h := newHarness(t)
	h.load = models.Load
	g, fs := newTestGPU(t, h)
	h.cloud.Quotas["L-3819A6DF"] = 8
	premium := func(model string) app.SetupChange {
		return choice(func(c *app.SetupChange) { c.Model, c.Start = model, true })
	}
	err := g.Save(t.Context(), premium("muse-glimmer-1.5-premium-1m"))
	var needs app.Needs
	if !errors.As(err, &needs) || needs.What != "quota" || needs.Text != "Your AWS quota in Virginia is 8 vCPUs and this GPU needs 16." {
		t.Errorf("error = %v", err)
	}
	if fs.count() != 0 {
		t.Errorf("ran %v", fs.args(0))
	}
	v, err := g.Scores(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	if v.VCPUs["g7.2xlarge"] != 8 || v.VCPUs["g7.4xlarge"] != 16 || *v.Quotas["us-east-1"].VCPUs != 8 {
		t.Errorf("vcpus %v, quotas %+v", v.VCPUs, v.Quotas)
	}
	// Saved for later, it can wait for AWS's answer.
	saved := make(chan error, 1)
	go func() {
		saved <- g.Save(t.Context(), choice(func(c *app.SetupChange) { c.Model = "muse-glimmer-1.5-premium-1m" }))
	}()
	waitGPU(t, "init", func() bool { return fs.count() == 1 })
	fs.proc(0).release <- nil
	if err := <-saved; err != nil || fs.count() != 1 {
		t.Fatalf("saved without a start: %v, %d commands", err, fs.count())
	}
	if err := g.Start(t.Context()); !errors.As(err, &needs) || needs.What != "quota" {
		t.Errorf("started over the quota: %v", err)
	}
	// With the quota, one click starts what was saved.
	h.cloud.Quotas["L-3819A6DF"] = 16
	if err := g.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	waitGPU(t, "up", func() bool { return fs.count() == 2 })
	if up := fs.args(1); up[0] != "up" || g.Status(t.Context()).State != "starting" {
		t.Errorf("ran %v", up)
	}
	fs.proc(1).release <- nil
	waitGPU(t, "the end of up", func() bool { return g.Status(t.Context()).State == "not_deployed" })

	h.cloud.Quotas["L-3819A6DF"] = 8
	done := make(chan error, 1)
	go func() { done <- g.Save(t.Context(), premium("muse-glimmer-1.5-premium-512k")) }()
	waitGPU(t, "init for the one that fits", func() bool { return fs.count() == 3 })
	_ = fs.proc(2).Kill()
	if err := <-done; err == nil || errors.As(err, new(app.Needs)) {
		t.Errorf("after init failed: %v", err)
	}
}

func TestAppSaveRefusesNonsense(t *testing.T) {
	g, fs := newTestStack(t, nil)
	for name, change := range map[string]func(*app.SetupChange){
		"region": func(c *app.SetupChange) { c.Region = "mars-1" }, "model": func(c *app.SetupChange) { c.Model = "--purge" },
		"provider": func(c *app.SetupChange) { c.Provider = "x" }, "idle": func(c *app.SetupChange) { c.Idle = 0 },
	} {
		if err := g.Save(t.Context(), choice(change)); err == nil {
			t.Errorf("a bad %s was saved", name)
		}
	}
	if fs.count() != 0 {
		t.Error("something ran")
	}
}

func TestAppUsageByDayAndTask(t *testing.T) {
	g, _ := newTestStack(t, nil)
	now := time.Now().UTC()
	path, err := meter.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	if v, err := g.Usage(t.Context(), 7); err != nil || len(v.Days) != 7 || *v.Days[6].GPU != 0 {
		t.Fatalf("without a database: %+v, %v", v, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	store, err := meter.OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Record(t.Context(), meter.Request{TS: now.Add(-time.Minute), Stack: "dev", Model: "vramless/ergo", Backend: meter.BackendBedrock,
		PromptTokens: 1_000_000, Status: 200, SessionID: "ses_abc", Duration: 2 * time.Second, FallbackReason: "cold"}); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	v, err := g.Usage(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	task, ok := v.Tasks["ses_abc"]
	if !ok || task.Cost == nil || *task.Cost <= 0 {
		t.Errorf("the task's cost: %+v", v.Tasks)
	}
	if a, err := g.Answered(t.Context(), "ses_abc"); err != nil || len(a) != 1 || a[0].Backend != "bedrock" || a[0].Until-a[0].At != 2000 || a[0].Reason != "cold" {
		t.Errorf("who answered: %+v, %v", a, err)
	}
	if a, err := g.Answered(t.Context(), "ses_other"); err != nil || len(a) != 0 {
		t.Errorf("another task's: %+v, %v", a, err)
	}
}

// A person who isn't signed in to AWS reads what to do, not AWS's own error.
func TestAppScoresWithoutCredentials(t *testing.T) {
	h := newHarness(t)
	h.load = models.Load
	g, _ := newTestGPU(t, h)
	h.cloud.Errors["GetSpotPlacementScores"] = errors.New("get identity: get credentials: no EC2 IMDS role found")
	if _, err := g.Scores(t.Context(), true); err == nil || strings.Contains(err.Error(), "signed in") {
		t.Errorf("with working credentials: %v, want AWS's own error", err)
	}
	h.cloud.Errors["GetCallerIdentity"] = errors.New("the SSO session has expired")
	if _, err := g.Scores(t.Context(), true); !errors.As(err, new(app.Needs)) {
		t.Errorf("without credentials: %v, want an offer to sign in", err)
	}
	h.cloud.Errors["GetCallerIdentity"] = &net.OpError{Op: "dial", Err: errors.New("no such host")}
	if _, err := g.Scores(t.Context(), true); err == nil || errors.As(err, new(app.Needs)) {
		t.Errorf("offline: %v, want no offer to sign in", err)
	}
}

func TestAppRemove(t *testing.T) {
	g, fs := newTestStack(t, nil)
	if err := g.Remove(t.Context(), false, false); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(fs.args(0), " "); got != "down --stack dev --remove --yes" {
		t.Errorf("ran %s", got)
	}
	if st := g.Status(t.Context()); st.State != "stopping" {
		t.Errorf("while it runs: %+v", st)
	}
	if err := g.Remove(t.Context(), true, false); err == nil {
		t.Error("a second one ran")
	}
	fs.proc(0).release <- nil
	waitGPU(t, "the end", func() bool { return g.Status(t.Context()).State == "not_deployed" })
	if err := g.Remove(t.Context(), true, false); err != nil || !slices.Contains(fs.args(1), "--purge") {
		t.Errorf("%v, ran %v", err, fs.args(1))
	}
	fs.proc(1).release <- nil
	waitGPU(t, "the end", func() bool { return g.Status(t.Context()).State == "not_deployed" })
}

// The choice of a GPU goes only with the GPU, and only when the person says so.
func TestAppRemoveForgetsTheChoice(t *testing.T) {
	g, fs := newTestStack(t, nil)
	g.env.isApp = true
	setup := func() app.Setup {
		t.Helper()
		v, err := g.Setup(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	remove := func(n int, forget bool, end error) {
		t.Helper()
		if err := g.Remove(t.Context(), false, forget); err != nil {
			t.Fatal(err)
		}
		fs.proc(n).release <- end
		waitGPU(t, "the end", func() bool { return g.Status(t.Context()).State != "stopping" })
	}
	remove(0, false, nil)
	if v := setup(); !v.Configured || v.Region != "us-east-1" {
		t.Errorf("saved: configured %v, in %s", v.Configured, v.Region)
	}
	remove(1, true, errors.New("exit status 1"))
	if !setup().Configured {
		t.Error("the choice went, and the GPU is still in AWS")
	}
	remove(2, true, nil)
	if v := setup(); v.Configured || g.which() != "" {
		t.Errorf("not forgotten: configured %v, on %q, %+v", v.Configured, g.which(), g.Status(t.Context()))
	}

	// A team in the config stays there, and the app still opens on the default.
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	own, other := config.Defaults(), config.Defaults()
	if err := config.Save(path, &config.Config{Stacks: map[string]config.Stack{"dev": own, "other": other}}); err != nil {
		t.Fatal(err)
	}
	remove(3, true, nil)
	if v := setup(); v.Configured || v.Stack != "dev" || !config.Configured(path, "other") {
		t.Errorf("beside another stack: %q, configured %v", v.Stack, v.Configured)
	}
}

// Without a GPU the frontier model needs a key and a gateway too: `up` makes them.
func TestAppSaveWithoutAGPURunsUp(t *testing.T) {
	g, fs := newTestStack(t, nil)
	if err := g.Save(t.Context(), choice(func(c *app.SetupChange) { c.GPU = false })); err != nil {
		t.Fatal(err)
	}
	if fs.count() != 1 || fs.args(0)[0] != "up" || !savedStack(t).NoGPU() {
		t.Fatalf("ran %d programs, saved %+v", fs.count(), savedStack(t))
	}
	fs.proc(0).release <- errors.New("exit status 1")
	waitGPU(t, "the problem", func() bool { st := g.Status(t.Context()); return st.State == "none" && st.Problem != "" })
}

// With the GPU off no `up` runs, and opencode still gets the model that plans.
// A start that was under way when they were saved doesn't leave the old ones.
func TestAppSaveReachesOpencodeWhileTheGPUIsOff(t *testing.T) {
	h := newHarness(t)
	h.env.run = func(context.Context, string, ...string) ([]byte, error) { return []byte("2.5.1\n"), nil }
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	h.mustDown("--keep-gateway")
	g, fs := newTestGPU(t, h)
	reloads := make(chan struct{}, 9)
	g.started = func() { reloads <- struct{}{} }
	plans := func() bool {
		file, err := os.ReadFile(filepath.Join(h.home, ".config", "opencode", "opencode.json"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(file), `"vramless/ergo"`)
	}
	save := func(hybrid string) {
		t.Helper()
		s := savedStack(t)
		if err := g.Save(t.Context(), choice(func(c *app.SetupChange) { c.Region, c.Model, c.Hybrid = s.Region, s.Model, hybrid })); err != nil {
			t.Fatal(err)
		}
	}
	if plans() {
		t.Fatal("it plans before the hybrid mode is on")
	}
	save("ergo")
	if fs.count() != 0 || len(reloads) != 1 || !plans() {
		t.Fatalf("ran %d programs, %d reloads, plans: %v", fs.count(), len(reloads), plans())
	}
	<-reloads
	if err := g.up(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(20 * time.Millisecond) // for a file time that differs
	save("off")
	if !plans() {
		t.Error("changed under the start")
	}
	fs.proc(0).release <- nil
	select {
	case <-reloads:
	case <-time.After(5 * time.Second):
		t.Fatal("no reload after the start")
	}
	if plans() {
		t.Error("the end of the start left the settings of before")
	}
}

// A profile chosen in the app is the one that counts, also in a terminal that
// holds keys; going back to the environment's own brings them back.
func TestAppProfileGoesBeforeKeysOfTheEnvironment(t *testing.T) {
	for _, name := range awsKeyVars {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	t.Setenv("AWS_PROFILE", "work")
	t.Setenv("AWS_ACCESS_KEY_ID", "an-old-one")
	t.Setenv("AWS_SESSION_TOKEN", "too")
	use := useProfile()
	use("vramless")
	for _, name := range awsKeyVars {
		if _, ok := os.LookupEnv(name); ok {
			t.Errorf("%s is still set", name)
		}
	}
	if got := os.Getenv("AWS_PROFILE"); got != "vramless" {
		t.Errorf("AWS_PROFILE = %q", got)
	}
	use("")
	if os.Getenv("AWS_PROFILE") != "work" || os.Getenv("AWS_ACCESS_KEY_ID") != "an-old-one" || os.Getenv("AWS_SESSION_TOKEN") != "too" {
		t.Error("the environment isn't as it was")
	}
	if _, ok := os.LookupEnv("AWS_SECRET_ACCESS_KEY"); ok {
		t.Error("a variable that wasn't set is now")
	}
}

// A key that AWS no longer takes: the window says which one it is, and the log
// says it once, not at every look.
func TestAppSaysWhichKeysAWSRefuses(t *testing.T) {
	h := newHarness(t)
	g, _ := newTestGPU(t, h)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AWS_CONFIG_FILE", "")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(home, "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_ACCESS_KEY", "")
	t.Setenv("AWS_ACCESS_KEY_ID", "an-old-one")
	var log strings.Builder
	before := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	defer slog.SetDefault(before)
	refuse := func(id string) {
		err := &smithy.GenericAPIError{Code: "InvalidClientTokenId", Message: "The security token is invalid, request " + id}
		h.cloud.Errors["GetCallerIdentity"], h.cloud.Errors["DescribeAutoScalingGroups"] = err, err
	}
	refuse("1")
	if st := g.Status(t.Context()); !st.SignIn || !strings.Contains(st.Problem, "keys set in this terminal") {
		t.Errorf("keys in the environment: %+v", st)
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	if err := os.WriteFile(filepath.Join(home, "credentials"), []byte("[default]\naws_access_key_id = an-old-one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	refuse("2")
	if st := g.Status(t.Context()); !st.SignIn || !strings.Contains(st.Problem, `profile "default"`) {
		t.Errorf("keys of a profile: %+v", st)
	}
	if n := strings.Count(log.String(), "credentials don't work"); n != 1 {
		t.Errorf("the log says it %d times:\n%s", n, log.String())
	}
	delete(h.cloud.Errors, "GetCallerIdentity")
	delete(h.cloud.Errors, "DescribeAutoScalingGroups")
	if st := g.Status(t.Context()); st.SignIn {
		t.Errorf("they work again: %+v", st)
	}
	refuse("3")
	g.Status(t.Context())
	if n := strings.Count(log.String(), "credentials don't work"); n != 2 {
		t.Errorf("after they worked again the log has it %d times, want 2", n)
	}
}
