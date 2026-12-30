package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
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
	cmd.WaitDelay = 2 * time.Second // what it started (ssh) may outlive it, and would be waited for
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
	Branch   string `json:"branch"`             // empty when it isn't a repository, or detached
	Detached bool   `json:"detached,omitempty"` // no branch yet: a task that changed nothing
	Default  string `json:"default"`            // main, as origin or the repository names it
	Copy     bool   `json:"copy"`               // a task's own copy (git worktree)
	Add      int    `json:"add"`                // lines since the task started in a copy, else uncommitted
	Del      int    `json:"del"`
	Gone     bool   `json:"gone,omitempty"`   // a copy removed to free the disk; Branch is the one it had
	Copies   string `json:"copies,omitempty"` // for a project: the folder its tasks' copies are in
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

// base is the commit a folder's changes are counted from: start, where a copy's
// task started (empty for no copy), or where its branch left the default one
// when that is later (the agent rebased it). The project may itself be on a
// branch with work of its own, which isn't the task's.
func (s *server) base(ctx context.Context, dir, start, branch string) string {
	refs := []string{start}
	if branch != "" {
		refs = append(refs, "origin/"+branch, branch) // either may be behind the other
	}
	var from []string
	for _, ref := range refs {
		if ref == "" {
			continue
		}
		if out, err := s.git(ctx, dir, "merge-base", "HEAD", ref); err == nil && out != "" && !slices.Contains(from, out) {
			from = append(from, out)
		}
	}
	if len(from) == 0 {
		return "HEAD"
	}
	if len(from) > 1 {
		// Leaves out a commit that another one already contains.
		if out, err := s.git(ctx, dir, append([]string{"merge-base", "--independent"}, from...)...); err == nil && out != "" {
			if last := strings.Fields(out); !slices.Contains(last, from[0]) {
				return last[0]
			}
		}
	}
	return from[0]
}

// copiedFrom is the commit a copy was made at: the first line of the copy's
// own log of HEAD, which git writes with the copy. Empty once git has dropped
// that line (after 90 days).
func (s *server) copiedFrom(ctx context.Context, dir string) string {
	path, err := s.git(ctx, dir, "rev-parse", "--git-path", "logs/HEAD")
	if err != nil {
		return ""
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	f, err := os.Open(path) //nolint:gosec // G304: git's own file of the person's project
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	line, _ := bufio.NewReader(io.LimitReader(f, 4096)).ReadString('\n')
	if part := strings.Fields(line); len(part) > 1 && strings.Trim(part[0], "0") == "" && strings.Trim(part[1], "0123456789abcdef") == "" {
		return part[1]
	}
	return ""
}

// from is the commit a folder's changes are counted from: a copy's base. In the
// project's own folder it is where its branch left the default one, and on the
// default branch the last commit.
func (s *server) from(ctx context.Context, dir string, copied bool, branch string) string {
	if copied {
		return s.base(ctx, dir, s.copiedFrom(ctx, dir), branch)
	}
	if on, err := s.git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD"); err != nil || on == branch {
		return "HEAD"
	}
	return s.base(ctx, dir, "", branch)
}

func (s *server) isCopy(dir string) bool {
	rel, err := filepath.Rel(s.copiesDir(), dir)
	return err == nil && filepath.IsLocal(rel)
}

// maxUntracked is how many new files the line count opens, and maxCounted how
// large one may be: the count is for the sidebar, not for a data folder.
const (
	maxUntracked = 200
	maxCounted   = 1 << 20
)

func (s *server) folderGit(ctx context.Context, dir string) folderGit {
	var g folderGit
	if g.Copy = s.isCopy(dir); !g.Copy {
		g.Copies = s.copiesOf(dir)
	}
	if was, ok := s.gone(dir); ok {
		g.Gone, g.Branch = true, was.Branch
		return g
	}
	branch, err := s.git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		if _, err := s.git(ctx, dir, "rev-parse", "--verify", "--quiet", "HEAD"); err != nil {
			return g
		}
		g.Detached = true
	}
	g.Branch, g.Default = branch, s.defaultBranch(ctx, dir)
	out, err := s.git(ctx, dir, "diff", "--numstat", s.from(ctx, dir, g.Copy, g.Default))
	if err != nil {
		return g // no commit yet
	}
	for line := range strings.SplitSeq(out, "\n") {
		var a, d int
		if n, _ := fmt.Sscan(line, &a, &d); n == 2 { // "-" for a binary file
			g.Add, g.Del = g.Add+a, g.Del+d
		}
	}
	s.eachNew(ctx, dir, func(_ string, data []byte) { g.Add += countLines(data) })
	return g
}

// eachNew calls do with each new text file that git doesn't know yet.
func (s *server) eachNew(ctx context.Context, dir string, do func(name string, data []byte)) {
	fresh, err := s.git(ctx, dir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return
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
		if data, err := os.ReadFile(path); err == nil && !bytes.ContainsRune(data, 0) { //nolint:gosec // G703: as above
			do(name, data)
		}
	}
}

func countLines(data []byte) int {
	n := bytes.Count(data, []byte("\n"))
	if len(data) > 0 && data[len(data)-1] != '\n' {
		n++
	}
	return n
}

// fileChange is one file in the Changes panel. A patch that is too long is
// left out, and the counts stay.
type fileChange struct {
	File      string `json:"file"`
	Patch     string `json:"patch"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
}

// maxPatch is how long one file's patch may be, and maxPatches all of them.
const (
	maxPatch   = 256 << 10
	maxPatches = 4 << 20
)

// changes lists what folderGit counts, file by file.
func (s *server) changes(ctx context.Context, dir string) []fileChange {
	out := []fileChange{}
	from := s.from(ctx, dir, s.isCopy(dir), s.defaultBranch(ctx, dir))
	diff := func(how string) (string, error) {
		return s.run(ctx, dir, "git", "-c", "core.quotePath=false", "diff", "--no-ext-diff", "--no-color", "--no-renames", how, from)
	}
	left := maxPatches
	add := func(f fileChange) {
		if len(f.Patch) > min(maxPatch, left) {
			f.Patch = ""
		}
		left -= len(f.Patch)
		out = append(out, f)
	}
	if stat, err := diff("--numstat"); err == nil && stat != "" {
		var patches []string
		if text, err := diff("--patch"); err == nil {
			// Inside a patch every line starts with a sign, so this starts a file.
			patches = strings.Split("\n"+text, "\ndiff --git ")[1:]
		}
		rows := strings.Split(strings.TrimSpace(stat), "\n")
		for i, row := range rows {
			part := strings.SplitN(row, "\t", 3)
			if len(part) < 3 {
				continue
			}
			f := fileChange{File: part[2]}
			f.Additions, _ = strconv.Atoi(part[0]) // "-" for a binary file
			f.Deletions, _ = strconv.Atoi(part[1])
			if len(patches) == len(rows) {
				f.Patch = "diff --git " + patches[i]
			}
			add(f)
		}
	}
	s.eachNew(ctx, dir, func(name string, data []byte) {
		n := countLines(data)
		text := strings.TrimSuffix(string(data), "\n")
		add(fileChange{File: name, Additions: n, Patch: fmt.Sprintf("@@ -0,0 +1,%d @@\n+%s\n", n, strings.ReplaceAll(text, "\n", "\n+"))})
	})
	return out
}

// changesHandler answers GET /api/app/changes?dir=… with the folder's changes.
func (s *server) changesHandler(w http.ResponseWriter, r *http.Request) {
	dir := r.URL.Query().Get("dir")
	if !s.folderOK(w, dir) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.changes(ctx, filepath.Clean(dir)))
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

// fetches keeps the projects' view of origin fresh, one fetch per project at a time.
type fetches struct {
	mu sync.Mutex
	of map[string]*fetching
}

type fetching struct {
	at   time.Time // when it began: what was pushed later isn't in it
	done chan struct{}
	err  error // read after done
}

// How old origin's default branch may be when a task starts from it, and how
// long a new task waits for it.
const (
	freshFor    = time.Minute
	fetchWait   = 10 * time.Second
	fetchAtMost = 2 * time.Minute
)

// fetch gets origin's default branch, unless that was done less than within
// ago. It goes on when nobody waits for it any more.
func (s *server) fetch(folder string, within time.Duration) *fetching {
	s.fetches.mu.Lock()
	defer s.fetches.mu.Unlock()
	last := s.fetches.of[folder]
	if last != nil && time.Since(last.at) < within {
		select {
		case <-last.done:
			if last.err == nil {
				return last
			}
		default:
			return last
		}
	}
	f := &fetching{at: time.Now(), done: make(chan struct{})}
	if s.fetches.of == nil {
		s.fetches.of = map[string]*fetching{}
	}
	s.fetches.of[folder] = f
	go func() {
		defer close(f.done)
		if last != nil {
			<-last.done // two at once would lock each other out
		}
		ctx, cancel := context.WithTimeout(s.life, fetchAtMost)
		defer cancel()
		f.err = s.fetchOrigin(ctx, folder)
	}()
	return f
}

func (s *server) fetchOrigin(ctx context.Context, folder string) error {
	// Never a question in a window or a terminal: it runs by itself.
	args := []string{"-c", "credential.interactive=false", "-c", "credential.https://github.com.helper=!gh auth git-credential",
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-auto-gc", "--no-write-fetch-head", "origin"}
	_, err := s.git(ctx, folder, "symbolic-ref", "--quiet", "refs/remotes/origin/HEAD")
	if known := err == nil; known {
		branch := s.defaultBranch(ctx, folder)
		_, err := s.git(ctx, folder, append(args, "+refs/heads/"+branch+":refs/remotes/origin/"+branch)...)
		return err
	}
	if _, err := s.git(ctx, folder, args...); err != nil {
		return err
	}
	// Which branch is the default one is asked once, and git remembers it.
	_, _ = s.git(ctx, folder, "remote", "set-head", "origin", "--auto")
	return nil
}

// start is the commit a new task starts from: origin's default branch as it is
// now, without an origin the project's own, else the last commit. stale says
// why it may not be the latest.
func (s *server) start(ctx context.Context, folder string) (commit, from, stale string, err error) {
	var refs []string
	if _, err := s.git(ctx, folder, "remote", "get-url", "origin"); err == nil {
		f := s.fetch(folder, freshFor)
		slow := time.NewTimer(fetchWait)
		defer slow.Stop()
		select {
		case <-f.done:
			if f.err != nil {
				stale = f.err.Error()
			}
		case <-slow.C:
			stale = "origin takes long to answer"
		case <-ctx.Done():
			return "", "", "", ctx.Err()
		}
		if branch := s.defaultBranch(ctx, folder); branch != "" {
			refs = append(refs, "origin/"+branch)
		}
	}
	if branch := s.defaultBranch(ctx, folder); branch != "" {
		refs = append(refs, branch)
	}
	for _, ref := range append(refs, "HEAD") {
		if out, err := s.git(ctx, folder, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err == nil && out != "" {
			return out, ref, stale, nil
		}
	}
	return "", "", "", errors.New("the repository has no commit yet")
}

// taskCopy is a task's own git worktree. It has no branch: the agent makes one
// when it changes something, and names it after the work.
type taskCopy struct {
	Directory string `json:"directory"`
	From      string `json:"from"`            // origin/main
	Stale     string `json:"stale,omitempty"` // why From may not be the latest
}

func (s *server) newCopy(ctx context.Context, folder, name string) (taskCopy, error) {
	top, err := s.git(ctx, folder, "rev-parse", "--show-toplevel")
	if err != nil {
		return taskCopy{}, err
	}
	if a, errA := os.Stat(top); errA == nil {
		// A project inside a larger repository would open in the wrong folder.
		if b, errB := os.Stat(folder); errB != nil || !os.SameFile(a, b) {
			return taskCopy{}, errors.New("the project isn't the top folder of its repository")
		}
	}
	commit, from, stale, err := s.start(ctx, folder)
	if err != nil {
		return taskCopy{}, err
	}
	root := s.copiesOf(folder)
	if err := private.MkdirAll(root); err != nil {
		return taskCopy{}, fmt.Errorf("make %s: %w", root, err)
	}
	base := slug(name)
	for i := 1; i <= 200; i++ {
		dir := filepath.Join(root, base)
		if i > 1 {
			dir += "-" + strconv.Itoa(i)
		}
		if _, err := os.Lstat(dir); err == nil {
			continue
		}
		if _, err := os.Lstat(goneFile(dir)); err == nil { // a settled task's, which may come back
			continue
		}
		if _, err := s.git(ctx, folder, "worktree", "add", "--detach", dir, commit); err != nil {
			return taskCopy{}, err
		}
		return taskCopy{Directory: dir, From: from, Stale: stale}, nil
	}
	return taskCopy{}, fmt.Errorf("too many copies named %s", base)
}

// newBranch puts the folder on a new branch named after title.
func (s *server) newBranch(ctx context.Context, folder, title string) (string, error) {
	base := "task/" + slug(title)
	for i := 1; i <= 50; i++ {
		branch := base
		if i > 1 {
			branch += "-" + strconv.Itoa(i)
		}
		if _, err := s.git(ctx, folder, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
			continue
		}
		_, err := s.git(ctx, folder, "switch", "-c", branch)
		return branch, err
	}
	return "", fmt.Errorf("too many branches named %s", base)
}

// branchCommand is a command that makes a branch and does nothing else: one
// plain name, and at most the default branch to start from.
var branchCommand = regexp.MustCompile(`^git (?:switch -c|checkout -b) [A-Za-z0-9][A-Za-z0-9._/-]*(?: (?:origin/)?(?:main|master))?$`)

// mayBranch reports whether the agent may run command without asking: it only
// makes the first branch of a copy in which nothing was touched. After an edit
// git could run a hook that the agent wrote, so then the person is asked.
func (s *server) mayBranch(ctx context.Context, dir, command string) bool {
	if !s.isCopy(dir) || !branchCommand.MatchString(command) {
		return false
	}
	if _, err := s.git(ctx, dir, "symbolic-ref", "--quiet", "HEAD"); err == nil {
		return false // it has a branch
	}
	head, err := s.git(ctx, dir, "rev-parse", "HEAD")
	if err != nil || head != s.copiedFrom(ctx, dir) {
		return false
	}
	out, err := s.git(ctx, dir, "status", "--porcelain", "--ignored", "--untracked-files=all")
	return err == nil && out == ""
}

// branchHandler answers POST /api/app/branch. {"folder","command"} asks whether
// the agent may run a command that makes its branch → {"ok"}. {"folder","name"}
// gives a copy with changes and no branch one → {"branch"}.
func (s *server) branchHandler(w http.ResponseWriter, r *http.Request) {
	var in struct{ Folder, Command, Name string }
	if !readJSON(w, r, &in) || !s.folderOK(w, in.Folder) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 20*time.Second)
	defer cancel()
	dir := filepath.Clean(in.Folder)
	if in.Command != "" {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": s.mayBranch(ctx, dir, in.Command)})
		return
	}
	if g := s.folderGit(ctx, dir); !g.Copy || !g.Detached {
		writeJSON(w, http.StatusOK, map[string]string{"branch": g.Branch})
		return
	}
	branch, err := s.newBranch(ctx, dir, in.Name)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"branch": branch})
}

// fetchHandler answers POST /api/app/fetch {"folder"} at once, and gets
// origin's default branch meanwhile, so that a new task needn't wait for it.
func (s *server) fetchHandler(w http.ResponseWriter, r *http.Request) {
	var in struct{ Folder string }
	if !readJSON(w, r, &in) || !s.folderOK(w, in.Folder) {
		return
	}
	folder := filepath.Clean(in.Folder)
	if _, err := s.git(r.Context(), folder, "remote", "get-url", "origin"); err == nil {
		s.fetch(folder, 5*time.Second)
	}
	w.WriteHeader(http.StatusNoContent)
}

// copyHandler answers POST /api/app/copy {"folder","name"}.
func (s *server) copyHandler(w http.ResponseWriter, r *http.Request) {
	var in struct{ Folder, Name string }
	if !readJSON(w, r, &in) || !s.folderOK(w, in.Folder) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute) // a large checkout takes a while
	defer cancel()
	made, err := s.newCopy(ctx, filepath.Clean(in.Folder), in.Name)
	if err != nil {
		writeError(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, made)
}

func (s *server) folderOK(w http.ResponseWriter, folder string) bool {
	if s.knownFolder(folder) {
		return true
	}
	writeError(w, http.StatusBadRequest, errors.New("that folder isn't one of your projects"))
	return false
}
