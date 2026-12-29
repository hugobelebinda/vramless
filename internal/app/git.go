package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/momoElbn/vramless/internal/private"
)

// runFunc runs a program in dir and returns its standard output; an error
// holds the last line the program wrote. The tests replace it.
type runFunc func(ctx context.Context, dir, name string, args ...string) (string, error)

// runProgram runs git and gh: with their arguments as they are, never through
// a shell, and never asking anything.
func runProgram(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: name is git or gh, from this package
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1", "GIT_OPTIONAL_LOCKS=0")
	ownConsole(cmd)
	var out, errOut strings.Builder
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("%s isn't installed: %w", name, err)
		}
		if line := lastLine(errOut.String()); line != "" {
			return out.String(), errors.New(line)
		}
		return out.String(), fmt.Errorf("%s: %w", name, err)
	}
	return out.String(), nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// folderGit is what the sidebar shows of a task's folder.
type folderGit struct {
	Branch  string `json:"branch"`  // empty when it isn't a repository
	Default string `json:"default"` // main, as origin or the repository names it
	Copy    bool   `json:"copy"`    // a task's own copy (git worktree)
	Add     int    `json:"add"`     // lines against the default branch in a copy, else uncommitted
	Del     int    `json:"del"`
	Copies  string `json:"copies,omitempty"` // for a project: the folder its tasks' copies are in
}

// copiesDir is where the tasks' own copies are.
func (s *server) copiesDir() string { return filepath.Join(s.dir, "worktrees") }

// copiesOf is where the copies of one project are.
func (s *server) copiesOf(folder string) string {
	folder = filepath.Clean(folder)
	sum := sha256.Sum256([]byte(strings.ToLower(folder)))
	return filepath.Join(s.copiesDir(), filepath.Base(folder)+"-"+hex.EncodeToString(sum[:3]))
}

// knownFolder reports whether dir is one of the person's projects or a copy
// the app made of one: git and gh run nowhere else.
func (s *server) knownFolder(dir string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	dir = filepath.Clean(dir)
	if rel, err := filepath.Rel(s.copiesDir(), dir); err == nil && rel != "." && filepath.IsLocal(rel) {
		return true
	}
	p, err := s.prefs.load()
	if err != nil {
		return false
	}
	for _, known := range p.Projects {
		if sameFolder(filepath.Clean(known), dir) {
			return true
		}
	}
	return false
}

func (s *server) git(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := s.run(ctx, dir, "git", args...)
	return strings.TrimSpace(out), err
}

// defaultBranch is the branch pull requests go into: origin's own, else main
// or master when the repository has one.
func (s *server) defaultBranch(ctx context.Context, dir string) string {
	if out, err := s.git(ctx, dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil && out != "" {
		return strings.TrimPrefix(out, "origin/")
	}
	for _, b := range []string{"main", "master"} {
		if _, err := s.git(ctx, dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+b); err == nil {
			return b
		}
	}
	return ""
}

// base is the commit a copy's changes are counted from: where its branch left
// the default one.
func (s *server) base(ctx context.Context, dir, branch string) string {
	for _, ref := range []string{"origin/" + branch, branch} {
		if out, err := s.git(ctx, dir, "merge-base", "HEAD", ref); err == nil && out != "" {
			return out
		}
	}
	return "HEAD"
}

// maxUntracked is how many new files the line count opens, and maxCounted how
// large one may be: the count is for the sidebar, not for a data folder.
const (
	maxUntracked = 200
	maxCounted   = 1 << 20
)

func (s *server) folderGit(ctx context.Context, dir string) folderGit {
	var g folderGit
	rel, err := filepath.Rel(s.copiesDir(), dir)
	if g.Copy = err == nil && filepath.IsLocal(rel); !g.Copy {
		g.Copies = s.copiesOf(dir)
	}
	branch, err := s.git(ctx, dir, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return g
	}
	g.Branch, g.Default = branch, s.defaultBranch(ctx, dir)
	from := "HEAD"
	if g.Copy && g.Default != "" {
		from = s.base(ctx, dir, g.Default)
	}
	out, err := s.git(ctx, dir, "diff", "--numstat", from)
	if err != nil {
		return g // no commit yet
	}
	for line := range strings.SplitSeq(out, "\n") {
		var a, d int
		if n, _ := fmt.Sscan(line, &a, &d); n == 2 { // "-" for a binary file
			g.Add, g.Del = g.Add+a, g.Del+d
		}
	}
	fresh, err := s.git(ctx, dir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return g
	}
	for i, name := range strings.Split(strings.Trim(fresh, "\x00"), "\x00") {
		if name == "" || i >= maxUntracked {
			break
		}
		path := filepath.Join(dir, filepath.FromSlash(name))
		if info, err := os.Lstat(path); err != nil || //nolint:gosec // G703: a name git listed in the person's project
			!info.Mode().IsRegular() || info.Size() > maxCounted {
			continue
		}
		if data, err := os.ReadFile(path); err == nil && !strings.ContainsRune(string(data), 0) { //nolint:gosec // G703: as above
			g.Add += strings.Count(string(data), "\n")
			if len(data) > 0 && data[len(data)-1] != '\n' {
				g.Add++
			}
		}
	}
	return g
}

// gitHandler answers GET /api/app/git?dir=…&dir=… with each folder's branch
// and lines changed.
func (s *server) gitHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	dirs := r.URL.Query()["dir"]
	if len(dirs) > maxProjects {
		dirs = dirs[:maxProjects]
	}
	out := map[string]folderGit{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, dir := range dirs {
		if !s.knownFolder(dir) {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			g := s.folderGit(ctx, filepath.Clean(dir))
			mu.Lock()
			out[dir] = g
			mu.Unlock()
		})
	}
	wg.Wait()
	writeJSON(w, http.StatusOK, out)
}

// slug makes a branch or folder name out of a task's first words.
func slug(text string) string {
	var b strings.Builder
	words := 0
	for _, r := range strings.ToLower(text) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			if words++; words == 5 {
				return strings.Trim(b.String(), "-")
			}
			b.WriteByte('-')
		}
		if b.Len() >= 40 {
			break
		}
	}
	if out := strings.Trim(b.String(), "-"); out != "" {
		return out
	}
	return "work"
}

// newCopy makes a git worktree of folder on a branch of its own.
func (s *server) newCopy(ctx context.Context, folder, name string) (dir, branch string, err error) {
	top, err := s.git(ctx, folder, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", "", err
	}
	if a, errA := os.Stat(top); errA == nil {
		// A project inside a larger repository would open in the wrong folder.
		if b, errB := os.Stat(folder); errB != nil || !os.SameFile(a, b) {
			return "", "", errors.New("the project isn't the top folder of its repository")
		}
	}
	if _, err := s.git(ctx, folder, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
		return "", "", errors.New("the repository has no commit yet")
	}
	root := s.copiesOf(folder)
	if err := private.MkdirAll(root); err != nil {
		return "", "", fmt.Errorf("make %s: %w", root, err)
	}
	base := slug(name)
	for i := 1; i <= 50; i++ {
		n := base
		if i > 1 {
			n += "-" + strconv.Itoa(i)
		}
		dir, branch = filepath.Join(root, n), "task/"+n
		if _, err := os.Lstat(dir); err == nil {
			continue
		}
		if _, err := s.git(ctx, folder, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
			continue
		}
		if _, err := s.git(ctx, folder, "worktree", "add", "-b", branch, dir, "HEAD"); err != nil {
			return "", "", err
		}
		return dir, branch, nil
	}
	return "", "", fmt.Errorf("too many copies named %s", base)
}

// copyHandler answers POST /api/app/copy {"folder","name"}.
func (s *server) copyHandler(w http.ResponseWriter, r *http.Request) {
	var in struct{ Folder, Name string }
	if !readJSON(w, r, &in) || !s.folderOK(w, in.Folder) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute) // a large checkout takes a while
	defer cancel()
	dir, branch, err := s.newCopy(ctx, filepath.Clean(in.Folder), in.Name)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"directory": dir, "branch": branch})
}

func (s *server) folderOK(w http.ResponseWriter, folder string) bool {
	if s.knownFolder(folder) {
		return true
	}
	writeError(w, http.StatusBadRequest, errors.New("that folder isn't one of your projects"))
	return false
}
