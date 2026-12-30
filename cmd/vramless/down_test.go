package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/momoElbn/vramless/internal/awsx"
	"github.com/momoElbn/vramless/internal/awsx/awsfake"
)

func (h *harness) down(args ...string) (string, error) {
	h.t.Helper()
	return h.run(newDownCmd(h.env), "", args...)
}

func (h *harness) mustDown(args ...string) string {
	h.t.Helper()
	out, err := h.down(args...)
	if err != nil {
		h.t.Fatalf("down %v: %v\n%s", args, err, out)
	}
	return out
}

// deployed reports whether the stack's group, API key and bucket exist.
func (h *harness) deployed() (group, key, bucket bool) {
	_, group = h.cloud.Group(awsx.GroupName("dev"))
	h.cloud.Update(func() {
		_, key = h.cloud.Params[awsx.APIKeyParam("dev")]
		_, bucket = h.cloud.Buckets[testBucket]
	})
	return group, key, bucket
}

func TestDown(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes")

	out := h.mustDown()
	contains(t, out, "The gateway is stopped.", "The instance is off", "Nothing was deleted")
	if g := h.group(); g.Desired != 0 || len(g.Instances) != 0 {
		t.Errorf("group = %+v", g)
	}
	if !slices.Contains(h.serviceCmds, "systemctl --user disable --now vramless-gateway-dev.service") {
		t.Errorf("service commands: %v", h.serviceCmds)
	}
	if _, ok := h.files()[".config/systemd/user/vramless-gateway-dev.service"]; ok {
		t.Error("the service file is still there: it would start again at login")
	}
	if group, key, bucket := h.deployed(); !group || !key || !bucket {
		t.Error("down deleted something")
	}
	// And up brings it back without applying.
	h.mustUp("--yes")
	if h.applies != 1 || h.group().Desired != 1 {
		t.Errorf("applies = %d, desired = %d", h.applies, h.group().Desired)
	}
}

func TestDownRemoveKeepsTheBucket(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes")

	// Asked first, and nothing happens without an answer.
	if out, err := h.down("--remove"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("%v\n%s", err, out)
	}
	if h.destroys != 0 || h.group().Desired != 1 {
		t.Fatal("something was done without a confirmation")
	}

	h.cloud.Params[awsx.OpenRouterKeyParam("dev")] = "sk-or-v1-x"
	out := h.mustDown("--remove", "--yes")
	contains(t, out, "is deleted", "is kept, with the weights", "The OpenRouter key is deleted from SSM. It still works at OpenRouter")
	if _, ok := h.cloud.Params[awsx.OpenRouterKeyParam("dev")]; ok {
		t.Error("the OpenRouter key is still in SSM")
	}
	group, key, bucket := h.deployed()
	if group || key || !bucket || h.destroys != 1 {
		t.Errorf("group %v, key %v, bucket %v, destroys %d", group, key, bucket, h.destroys)
	}

	// Run again, it finds nothing left to destroy, and says so.
	contains(t, h.mustDown("--remove", "--yes"), "Nothing to delete: stack dev isn't set up in ca-central-1.")

	// The next up reuses the bucket instead of creating it.
	h.mustUp("--yes")
	contains(t, h.files()[".vramless/stacks/dev/stack.tfvars.json"], `"create_bucket":false`)

	// --purge after an earlier --remove still deletes it.
	h.mustDown("--remove", "--yes")
	out = h.mustDown("--purge", "--yes")
	if _, _, bucket := h.deployed(); bucket {
		t.Errorf("the bucket is still there:\n%s", out)
	}
	contains(t, out, "is deleted, with the weights")
}

func TestDownPurge(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes")
	out := h.mustDown("--purge", "--yes")
	contains(t, out, "Emptying "+testBucket, "is deleted")
	if group, key, bucket := h.deployed(); group || key || bucket {
		t.Errorf("group %v, key %v, bucket %v", group, key, bucket)
	}
}

func TestDownPurgeKeepsASharedBucket(t *testing.T) {
	h := newHarness(t)
	h.mustUp("--model", "dev-tiny", "--yes")
	h.cloud.Deploy("work", []string{"c7i.xlarge"}, "1")
	out := h.mustDown("--purge", "--yes")
	contains(t, out, "stack work uses it too")
	if group, _, bucket := h.deployed(); group || !bucket {
		t.Errorf("group %v, bucket %v", group, bucket)
	}
}

func TestDownNothingDeployed(t *testing.T) {
	h := newHarness(t)
	contains(t, h.mustDown(), "Nothing is deployed")
	if m := h.cloud.Mutations(); len(m) != 0 {
		t.Errorf("changed %v", m)
	}
}

// A stack an older Vramless set up, with its state on that computer, can be
// turned off from here, not deleted: there is no state in S3 yet.
func TestDownWithoutTheState(t *testing.T) {
	h := newHarness(t)
	h.cloud.Deploy("dev", []string{"c7i.xlarge"}, "1")
	h.mustDown()
	if out, err := h.down("--remove", "--yes"); err == nil || !strings.Contains(err.Error(), "no Terraform state for it in S3") {
		t.Errorf("%v\n%s", err, out)
	}
}

// A stack that this computer's config doesn't have, as after starting the
// config over, is found in AWS and deleted.
func TestDownRemovesAForgottenStack(t *testing.T) {
	alice, bob := aliceAndBob(t)
	on(bob)
	bob.env.aws = func(_ context.Context, region string) (*awsx.Clients, error) {
		if region != testRegion {
			return awsfake.New(region).Clients(), nil
		}
		return bob.cloud.Clients(), nil
	}
	path := filepath.Join(bob.home, ".vramless", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("stacks:\n  mine:\n    region: us-east-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A plain down says what the config has.
	if out, err := bob.down("--stack", "dev"); err == nil || !strings.Contains(err.Error(), "the config has: mine") {
		t.Errorf("%v\n%s", err, out)
	}
	if out, err := bob.down("--remove", "--yes", "--stack", "nothere"); err == nil || !strings.Contains(err.Error(), "AWS has none by that name") {
		t.Errorf("%v\n%s", err, out)
	}
	bob.env.terminal = func(io.Reader) bool { return true }
	out, err := bob.run(newDownCmd(bob.env), "n\n", "--remove", "--stack", "dev")
	if err == nil || bob.destroys != 0 {
		t.Fatalf("removed after a no\n%s", out)
	}
	contains(t, out, "this deletes the team")
	out = bob.mustDown("--remove", "--yes", "--stack", "dev")
	contains(t, out, "The AWS setup of stack dev is deleted.")
	if group, key, bucket := alice.deployed(); group || key || !bucket || bob.destroys != 1 {
		t.Errorf("group %v, key %v, bucket %v, destroys %d", group, key, bucket, bob.destroys)
	}
}
