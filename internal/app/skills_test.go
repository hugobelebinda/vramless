package app

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func newSkillServer(t *testing.T) (s *server, dir string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), ".agents", "skills")
	return testServer(t, serverConfig{Session: "s", SkillsDir: dir}), dir
}

func writeSkill(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func skillText(name, about string) string {
	return "---\nname: " + name + "\ndescription: " + about + "\nlicense: MIT\n---\n\nDo it.\n"
}

func TestANewSkillIsWrittenAsOpencodeReadsIt(t *testing.T) {
	t.Parallel()
	s, dir := newSkillServer(t)
	about := `Use it when: "a release" is <near> & due`
	in := body(t, map[string]string{"name": "release-notes", "description": about + "\n", "text": "\nList the commits.\n"})
	if w := ask(t, s, http.MethodPost, "/api/app/skills", in); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	data, err := os.ReadFile(filepath.Join(dir, "release-notes", skillFile))
	if err != nil {
		t.Fatal(err)
	}
	h, err := readSkillHead(data)
	if err != nil || h.Name != "release-notes" || h.Description != about || !strings.HasSuffix(string(data), "---\n\nList the commits.\n") {
		t.Errorf("%v %+v\n%s", err, h, data)
	}
	// The one that is there stays.
	other := body(t, map[string]string{"name": "release-notes", "description": "x", "text": "y"})
	if w := ask(t, s, http.MethodPost, "/api/app/skills", other); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "already have") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if now, err := os.ReadFile(filepath.Join(dir, "release-notes", skillFile)); err != nil || string(now) != string(data) {
		t.Errorf("the first skill changed: %v\n%s", err, now)
	}
}

func TestASkillThatCannotBeUsedIsRefused(t *testing.T) {
	t.Parallel()
	s, dir := newSkillServer(t)
	for _, in := range []map[string]string{
		{"name": "../out", "description": "x", "text": "y"},
		{"name": "Two Words", "description": "x", "text": "y"},
		{"name": strings.Repeat("a", maxSkillName+1), "description": "x", "text": "y"},
		{"name": "", "description": "x", "text": "y"},
		{"name": "quiet", "description": " ", "text": "y"},
		{"name": "long", "description": strings.Repeat("a", maxSkillAbout+1), "text": "y"},
		{"name": "empty", "description": "x", "text": " \n"},
		{"folder": "relative"},
		{"folder": t.TempDir()},
		{"show": filepath.Join(t.TempDir(), skillFile)},
	} {
		if w := ask(t, s, http.MethodPost, "/api/app/skills", body(t, in)); w.Code != http.StatusConflict {
			t.Errorf("%v: %d %s", in, w.Code, w.Body)
		}
	}
	if left, err := os.ReadDir(dir); err == nil && len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}
}

func TestSkillsAreAddedFromAFolder(t *testing.T) {
	t.Parallel()
	s, dir := newSkillServer(t)
	add := func(folder string) (int, []string, string) {
		w := ask(t, s, http.MethodPost, "/api/app/skills", body(t, map[string]string{"folder": folder}))
		var out struct{ Names []string }
		if w.Code == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return w.Code, out.Names, w.Body.String()
	}

	// One skill, with its scripts. A folder's own name doesn't count.
	one := filepath.Join(t.TempDir(), "downloaded [1]")
	writeSkill(t, filepath.Join(one, skillFile), strings.ReplaceAll(skillText("pdf", "Reads PDFs"), "\n", "\r\n"))
	writeSkill(t, filepath.Join(one, "scripts", "read.py"), "print(1)\n")
	writeSkill(t, filepath.Join(one, ".git", "config"), "x")
	secret := filepath.Join(t.TempDir(), "secret")
	writeSkill(t, secret, "x")
	linked := os.Symlink(secret, filepath.Join(one, "link")) == nil // Windows may not let us
	if code, names, text := add(one); code != http.StatusOK || !slices.Equal(names, []string{"pdf"}) {
		t.Fatalf("%d %s", code, text)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "pdf", "scripts", "read.py")); err != nil || string(got) != "print(1)\n" {
		t.Errorf("%q %v", got, err)
	}
	for _, not := range []string{".git", "link"} {
		if _, err := os.Lstat(filepath.Join(dir, "pdf", not)); err == nil {
			t.Errorf("%s was copied (links: %v)", not, linked)
		}
	}

	// A repository of skills: the good ones are added.
	many := t.TempDir()
	writeSkill(t, filepath.Join(many, "skills", "b", skillFile), skillText("b", "B"))
	writeSkill(t, filepath.Join(many, "skills", "a", skillFile), skillText("a", "A"))
	writeSkill(t, filepath.Join(many, "skills", "bad", skillFile), "no head")
	if code, names, text := add(many); code != http.StatusOK || !slices.Equal(names, []string{"a", "b"}) {
		t.Errorf("%d %s", code, text)
	}

	// One that is too large leaves nothing.
	big := t.TempDir()
	writeSkill(t, filepath.Join(big, skillFile), skillText("big", "Big"))
	f, err := os.Create(filepath.Join(big, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxSkillBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if code, _, text := add(big); code != http.StatusConflict || !strings.Contains(text, "too large") {
		t.Errorf("%d %s", code, text)
	}
	if _, err := os.Lstat(filepath.Join(dir, "big")); err == nil {
		t.Error("a part of the large skill is left")
	}
}

func TestOnlyASkillsFileIsShown(t *testing.T) {
	t.Parallel()
	var shown []string
	s := testServer(t, serverConfig{Session: "s", SkillsDir: t.TempDir(), Reveal: func(p string) error { shown = append(shown, p); return nil }})
	dir := t.TempDir()
	mine, other := filepath.Join(dir, "x", skillFile), filepath.Join(dir, "run.sh")
	writeSkill(t, mine, skillText("x", "X"))
	writeSkill(t, other, "x")
	for path, want := range map[string]int{mine: http.StatusNoContent, other: http.StatusConflict, dir: http.StatusConflict, "skill://report/SKILL.md": http.StatusConflict} {
		if w := ask(t, s, http.MethodPost, "/api/app/skills", body(t, map[string]string{"show": path})); w.Code != want {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if !slices.Equal(shown, []string{mine}) {
		t.Errorf("shown: %q", shown)
	}
}

func TestTheFileManagerShowsTheFile(t *testing.T) {
	t.Parallel()
	args := strings.Join(revealCommand(filepath.Join("a b", skillFile)).Args, " ")
	if want := map[string]string{"darwin": "-R " + filepath.Join("a b", skillFile), "linux": "xdg-open a b"}[runtime.GOOS]; !strings.HasSuffix(args, want) {
		t.Errorf("%q", args)
	}
}
