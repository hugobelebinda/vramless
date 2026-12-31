package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTheAppsSkillsAreWritten(t *testing.T) {
	t.Parallel()
	dir := skillsOf(filepath.Join(t.TempDir(), "vr"))
	path := filepath.Join(dir, delegateSkill, skillFile)
	want, err := ownSkills.ReadFile("skills/" + delegateSkill + "/" + skillFile)
	if err != nil {
		t.Fatal(err)
	}
	h, err := readSkillHead(want)
	if err != nil || h.Name != delegateSkill {
		t.Fatalf("%+v %v", h, err)
	}
	for _, model := range []string{"claude", "opus", "qwen", "glimmer", "gpt", "gemini"} {
		if strings.Contains(strings.ToLower(string(want)), model) {
			t.Errorf("the skill is for any model, and names %s", model)
		}
	}
	for _, before := range []string{"", "of another version"} { // the first start, and one after an update
		if before != "" {
			writeSkill(t, path, before)
		}
		if err := writeSkills(dir); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != string(want) {
			t.Errorf("after %q: %v\n%s", before, err, got)
		}
	}
	if left, err := os.ReadDir(filepath.Dir(path)); err != nil || len(left) != 1 {
		t.Errorf("something else is left there: %v %v", left, err)
	}
}

func TestASkillOfThePersonsGoesFirst(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	for _, place := range []string{"", "home/.claude/skills", "home/.agents/skills", "home/.opencode/skills", "shop/.claude/skills", "shop/.agents/skills", "shop/.opencode/skill", "shop/docs"} {
		base := t.TempDir()
		if place != "" {
			writeSkill(t, filepath.Join(base, place, delegateSkill, skillFile), skillText(delegateSkill, "Mine"))
		}
		has := hasSkill(delegateSkill, filepath.Join(base, "home"), []string{filepath.Join(base, "other"), filepath.Join(base, "shop")})
		if want := strings.Contains(place, "/."); has != want {
			t.Errorf("one in %q: %v", place, has)
		}
	}
	writeSkill(t, filepath.Join(config, "opencode", "skills", delegateSkill, skillFile), skillText(delegateSkill, "Mine"))
	if !hasSkill(delegateSkill, t.TempDir(), nil) {
		t.Error("one in opencode's own folder isn't seen")
	}
}

func TestWithSkills(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		was   string
		paths []string // nil: the environment stays as it is
	}{
		{"", []string{"/vr/skills"}},
		{`{"model":"vramless/x"}`, []string{"/vr/skills"}},
		{`{"model":"vramless/x","skills":{"paths":["/theirs"],"urls":["https://example.com"]}}`, []string{"/theirs", "/vr/skills"}},
		{`{"model":"vramless/x","skills":["/theirs"]}`, nil},
		{"// theirs\n{}", nil},
	} {
		env := []string{"PATH=/bin"}
		if c.was != "" {
			env = append(env, configVar+"="+c.was)
		}
		got := withSkills(env, "/vr/skills")
		if c.paths == nil {
			if !slices.Equal(got, env) {
				t.Errorf("%s became %q", c.was, got)
			}
			continue
		}
		var v struct {
			Model  string
			Skills struct{ Paths, URLs []string }
		}
		if len(got) != 2 || got[0] != "PATH=/bin" || json.Unmarshal([]byte(strings.TrimPrefix(got[1], configVar+"=")), &v) != nil {
			t.Fatalf("%s became %q", c.was, got)
		}
		if !slices.Equal(v.Skills.Paths, c.paths) || (c.was != "" && v.Model != "vramless/x") || strings.Contains(c.was, "urls") != (len(v.Skills.URLs) == 1) {
			t.Errorf("%s became %+v", c.was, v)
		}
		if again := withSkills(env, "/vr/skills"); !slices.Equal(again, got) {
			t.Error("the same skills make another environment, and opencode would start again")
		}
	}
}
