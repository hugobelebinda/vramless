package app

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/momoElbn/vramless/internal/private"
)

// delegateSkill lets a task's model lead helpers and review their work (D87).
const delegateSkill = "delegate"

//go:embed skills
var ownSkills embed.FS

// skillsOf is where the app's own skills are, apart from the person's.
func skillsOf(dir string) string { return filepath.Join(dir, "skills") }

// writeSkills puts the app's own skills in dir, as this version has them.
func writeSkills(dir string) error {
	return fs.WalkDir(ownSkills, "skills", func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		to := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(path, "skills")))
		if e.IsDir() {
			return private.MkdirAll(to)
		}
		data, err := ownSkills.ReadFile(path)
		if err != nil {
			return err
		}
		if there, err := os.ReadFile(to); err == nil && bytes.Equal(there, data) {
			return nil
		}
		f, err := os.CreateTemp(filepath.Dir(to), e.Name()+".*.tmp")
		if err != nil {
			return err
		}
		if err = writeAndRestrict(f, f.Name(), data); err == nil {
			err = os.Rename(f.Name(), to)
		}
		if err != nil {
			_ = os.Remove(f.Name())
			return fmt.Errorf("write %s: %w", to, err)
		}
		return nil
	})
}

// hasSkill says whether the person has a skill with that name, for every
// project or in one of theirs. opencode would take the app's in its place.
func hasSkill(name, home string, projects []string) bool {
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		config = filepath.Join(home, ".config")
	}
	places := []string{filepath.Join(config, "opencode")}
	for _, dir := range append([]string{home}, projects...) {
		places = append(places, filepath.Join(dir, ".claude"), filepath.Join(dir, ".agents"), filepath.Join(dir, ".opencode"))
	}
	return slices.ContainsFunc(places, func(dir string) bool {
		return isFile(filepath.Join(dir, "skills", name, skillFile)) || isFile(filepath.Join(dir, "skill", name, skillFile))
	})
}

// withSkills adds a folder of skills to the settings that opencode gets in its
// environment, next to those that the person's own settings name.
func withSkills(environ []string, dir string) []string {
	rest, inline, ok := inlineOf(environ)
	if !ok {
		return environ
	}
	if _, own := inline["skills"]; own {
		if _, ok := inline["skills"].(map[string]any); !ok {
			return environ // in a form this doesn't know
		}
	}
	skills := section(inline, "skills")
	paths, _ := skills["paths"].([]any)
	skills["paths"] = append(paths, dir)
	return withInline(environ, rest, inline)
}

// inlineOf takes the settings out of opencode's environment. ok is false for
// the person's own with comments: those are left as they are.
func inlineOf(environ []string) (rest []string, inline map[string]any, ok bool) {
	inline, rest = map[string]any{}, make([]string, 0, len(environ)+2)
	for _, kv := range environ {
		text, found := strings.CutPrefix(kv, configVar+"=")
		if !found {
			rest = append(rest, kv)
		} else if text != "" && json.Unmarshal([]byte(text), &inline) != nil {
			return nil, nil, false
		}
	}
	return rest, inline, true
}

// withInline puts them back. The keys are sorted: the same settings are the
// same text, and opencode doesn't start again for them.
func withInline(environ, rest []string, inline map[string]any) []string {
	data, err := json.Marshal(inline)
	if err != nil {
		return environ
	}
	return append(rest, configVar+"="+string(data))
}
