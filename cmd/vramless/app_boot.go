package main

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/momoElbn/vramless/internal/agent"
	"github.com/momoElbn/vramless/internal/app"
	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/catalog"
	"github.com/momoElbn/vramless/internal/wake"
	"github.com/momoElbn/vramless/internal/wake/asg"
)

// bootStep is how far a start has got, from one look at the group and its
// agents. own says that this app's own up is under way, whose work before and
// after the copy AWS doesn't show; copied, that it has copied the weights.
func bootStep(st asg.Status, cpu []string, own, copied bool, now time.Time) *app.GPUBoot {
	since := func(t time.Time) int {
		if t.IsZero() {
			return 0
		}
		return int(max(now.Sub(t), 0).Seconds())
	}
	b := &app.GPUBoot{Step: "gpu", First: copied}
	if own && !copied && leaving(st.Group, cpu) { // up waits for it when the quota fits one
		b.Refused = "last"
		return b
	}
	if st.State != wake.Warming { // up's checks and Terraform, or the moment between the copy and the GPU
		if own && !copied {
			b.Step = "aws"
		}
		return b
	}
	i := slices.IndexFunc(st.Instances, func(i asg.Instance) bool { return i.Health != nil })
	if copying(st, cpu) {
		b.Step, b.First = "copy", true
		if i >= 0 {
			setBytes(b, st.Instances[i].Health.Mirror)
		}
		return b
	}
	if len(st.Instances) == 0 {
		return b
	}
	if i < 0 {
		b.Step, b.Seconds = "boot", since(st.Instances[0].Launch)
		return b
	}
	h := st.Instances[i].Health
	if h.EngineExits != nil {
		b.Crashes = h.EngineExits.Count
	}
	if h.Boot.Image != nil && h.Boot.Weights != nil && h.Mirror == nil && h.Copy == nil {
		b.Step, b.Seconds = "load", min(since(*h.Boot.Image), since(*h.Boot.Weights))
		return b
	}
	b.Step = "files"
	if h.Boot.Agent != nil {
		b.Seconds = since(*h.Boot.Agent)
	}
	setBytes(b, h.Mirror)
	setBytes(b, h.Copy)
	return b
}

// leaving says that the group only has GPUs on their way out.
func leaving(g awsx.Group, cpu []string) bool {
	return len(g.Live()) == 0 && slices.ContainsFunc(g.Instances, func(i awsx.Instance) bool { return !slices.Contains(cpu, i.Type) })
}

// crashing is what the card says once the engine has failed as often as makes
// `up` give up: it is no slow load, and AWS bills the machine.
func crashing(b *app.GPUBoot) string {
	if b.Crashes < engineExitLimit {
		return ""
	}
	return fmt.Sprintf("The model crashed %d times while loading. Stop the GPU, so that AWS doesn't bill it for nothing. The command vramless logs says why.", b.Crashes)
}

func setBytes(b *app.GPUBoot, p *agent.Progress) {
	if p != nil && p.Total > 0 {
		b.Copied, b.Total = p.Copied, p.Total
	}
}

// copying says that the group is on the CPU types that mirrorWeights sets
// while it fills the bucket: no GPU is asked for yet.
func copying(st asg.Status, cpu []string) bool {
	types := st.Group.InstanceTypes
	return len(types) > 0 && !slices.ContainsFunc(types, func(t string) bool { return !slices.Contains(cpu, t) })
}

// cpuTypes are the instance types the weights are copied on; none for a model
// that runs on them itself.
func cpuTypes(load catalogLoader, model string) []string {
	cat, err := load()
	if err != nil {
		return nil
	}
	if m, ok := cat.Find(model); !ok || m.Tier == catalog.TierTrial {
		return nil
	}
	for _, m := range cat.Models {
		if m.Tier == catalog.TierTrial {
			return m.Profile().InstanceTypes
		}
	}
	return nil
}

// refusal is why AWS starts no instance, from the group's last failure:
// "last" while the one before is on its way out, since it counts in the quota
// until it is gone; "quota"; or "capacity", which AWS usually has again later.
func refusal(msg string, instances []awsx.Instance) string {
	if msg != "" && slices.ContainsFunc(instances, func(i awsx.Instance) bool { return !i.Live() }) {
		return "last"
	}
	for _, s := range []string{"MaxSpotInstanceCountExceeded", "Max spot instance count exceeded", "VcpuLimitExceeded", "vCPU limit"} {
		if strings.Contains(msg, s) {
			return "quota"
		}
	}
	if msg != "" {
		return "capacity"
	}
	return ""
}
