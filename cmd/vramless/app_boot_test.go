package main

import (
	"strings"
	"testing"
	"time"

	"github.com/momoElbn/vramless/internal/agent"
	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/wake"
	"github.com/momoElbn/vramless/internal/wake/asg"
)

func TestBootStep(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	ago := func(s int) *time.Time { v := now.Add(-time.Duration(s) * time.Second); return &v }
	warming := func(kind string, launch int, h *agent.Health) asg.Status {
		st := asg.Status{State: wake.Warming, Group: awsx.Group{Desired: 1, InstanceTypes: []string{kind}}}
		if launch > 0 {
			st.Instances = []asg.Instance{{Instance: awsx.Instance{ID: "i-1", Type: kind}, Launch: *ago(launch), Health: h}}
		}
		return st
	}
	bytes := &agent.Progress{Copied: 5, Total: 20}
	for name, c := range map[string]struct {
		st          asg.Status
		own, copied bool
		want        app.GPUBoot
	}{
		"up prepares AWS":              {st: asg.Status{State: wake.Cold}, own: true, want: app.GPUBoot{Step: "aws"}},
		"the group is asked for one":   {st: warming("g6.xlarge", 0, nil), own: true, want: app.GPUBoot{Step: "gpu"}},
		"the copy's machine is coming": {st: warming("c7i.large", 0, nil), own: true, want: app.GPUBoot{Step: "copy", First: true}},
		"the copy's machine boots":     {st: warming("c7i.large", 9, nil), own: true, want: app.GPUBoot{Step: "copy", First: true}},
		"the copy":                     {st: warming("c7i.large", 9, &agent.Health{Mirror: bytes}), own: true, want: app.GPUBoot{Step: "copy", First: true, Copied: 5, Total: 20}},
		"between the copy and the GPU": {st: asg.Status{State: wake.Cold}, own: true, copied: true, want: app.GPUBoot{Step: "gpu", First: true}},
		"the last GPU turns off":       {st: asg.Status{State: wake.Draining, Group: awsx.Group{Instances: []awsx.Instance{{State: "Terminating", Type: "g6.xlarge"}}}}, own: true, want: app.GPUBoot{Step: "gpu", Refused: "last"}},
		"the copy's machine turns off": {st: asg.Status{State: wake.Draining, Group: awsx.Group{Instances: []awsx.Instance{{State: "Terminating", Type: "c7i.large"}}}}, own: true, copied: true, want: app.GPUBoot{Step: "gpu", First: true}},
		"the machine boots":            {st: warming("g6.xlarge", 40, nil), copied: true, want: app.GPUBoot{Step: "boot", First: true, Seconds: 40}},
		"the image is pulled":          {st: warming("g6.xlarge", 90, &agent.Health{Boot: agent.Boot{Agent: ago(30), Weights: ago(29)}}), want: app.GPUBoot{Step: "files", Seconds: 30}},
		"the model is copied":          {st: warming("g6.xlarge", 90, &agent.Health{Boot: agent.Boot{Agent: ago(30), Image: ago(3)}, Copy: bytes}), want: app.GPUBoot{Step: "files", Seconds: 30, Copied: 5, Total: 20}},
		"the model is loaded":          {st: warming("g6.xlarge", 90, &agent.Health{Boot: agent.Boot{Agent: ago(60), Image: ago(20), Weights: ago(7)}}), want: app.GPUBoot{Step: "load", Seconds: 7}},
		"the engine crashed":           {st: warming("g6.xlarge", 90, &agent.Health{Boot: agent.Boot{Agent: ago(60), Image: ago(20), Weights: ago(7)}, EngineExits: &agent.EngineExits{Count: 2}}), want: app.GPUBoot{Step: "load", Seconds: 7, Crashes: 2}},
	} {
		if got := bootStep(c.st, []string{"c7i.large", "c7a.large"}, c.own, c.copied, now); *got != c.want {
			t.Errorf("%s: %+v, want %+v", name, *got, c.want)
		}
	}
}

func TestRefusal(t *testing.T) {
	t.Parallel()
	for msg, want := range map[string]string{
		"": "",
		"Could not launch Spot Instances. UnfulfillableCapacity - Unable to fulfill capacity due to your request configuration.": "capacity",
		"Could not launch Spot Instances. MaxSpotInstanceCountExceeded - Max spot instance count exceeded.":                      "quota",
	} {
		if got := refusal(msg, []awsx.Instance{{State: "Pending"}}); got != want {
			t.Errorf("%q: %q, want %q", msg, got, want)
		}
	}
}

func TestRefusalWhileTheLastOneTurnsOff(t *testing.T) {
	t.Parallel()
	old := []awsx.Instance{{State: "Terminating"}}
	if got := refusal("MaxSpotInstanceCountExceeded", old); got != "last" {
		t.Errorf("refused: %q", got)
	}
	if got := refusal("", old); got != "" {
		t.Errorf("not refused: %q", got)
	}
}

func TestCrashing(t *testing.T) {
	t.Parallel()
	if got := crashing(&app.GPUBoot{Step: "load", Crashes: engineExitLimit - 1}); got != "" {
		t.Errorf("it may still work: %q", got)
	}
	if got := crashing(&app.GPUBoot{Step: "load", Crashes: engineExitLimit}); !strings.Contains(got, "crashed 3 times") {
		t.Errorf("a crash loop: %q", got)
	}
}

// The weights are copied on the types of the trial model, which copies its own on its own machine.
func TestCPUTypes(t *testing.T) {
	h := newHarness(t)
	if got := cpuTypes(h.load, "dev-tiny"); got != nil {
		t.Errorf("the trial model: %v", got)
	}
	if got := cpuTypes(h.load, "qwen4-35b"); len(got) == 0 {
		t.Error("no types for a GPU model")
	}
}

func TestAppGPUStartShowsItsStep(t *testing.T) {
	h := newHarness(t)
	g, _ := newTestGPU(t, h)
	h.mustUp("--model", "dev-tiny", "--yes", "--no-code")
	if st := g.Status(t.Context()); st.State != "ready" || st.Boot != nil {
		t.Errorf("ready: %+v", st)
	}
	h.mu.Lock()
	h.agentState, h.agentMirror = agent.Starting, []agent.Progress{{Copied: 5, Total: 20}}
	h.mu.Unlock()
	if st := g.Status(t.Context()); st.State != "starting" || st.Boot == nil || st.Boot.Step != "files" || st.Boot.Copied != 5 || st.Boot.Total != 20 {
		t.Errorf("copying: %+v %+v", st, st.Boot)
	}
}
