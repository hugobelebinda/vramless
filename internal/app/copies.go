package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/momoElbn/vramless/internal/private"
)

// maxCopies is how many copies one request may name.
const maxCopies = 500

// goneCopy is what is kept of a task's copy that was removed to free the disk,
// in a file beside where it was: enough to make it again.
type goneCopy struct {
	Repo   string `json:"repo"`             // the repository's git folder
	From   string `json:"from,omitempty"`   // the commit the copy was made at
	Commit string `json:"commit"`           // the one it was at
	Branch string `json:"branch,omitempty"` // empty without one
}

func goneFile(dir string) string { return dir + ".gone.json" }

// gone reads what is kept of a removed copy; ok is false when dir isn't one.
func (s *server) gone(dir string) (g goneCopy, ok bool) {
	if !s.isTaskCopy(dir) {
		return g, false
	}
	if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) { //nolint:gosec // G703: isTaskCopy says where it is
		return g, false
	}
	data, err := os.ReadFile(goneFile(dir)) //nolint:gosec // G703: as above
	return g, err == nil && json.Unmarshal(data, &g) == nil && g.Repo != "" && g.Commit != ""
}

// isTaskCopy reports whether dir is where newCopy puts one: <copies>/<project>/<name>.
func (s *server) isTaskCopy(dir string) bool {
	rel, err := filepath.Rel(s.copiesDir(), dir)
	return err == nil && filepath.IsLocal(rel) && strings.Count(rel, string(filepath.Separator)) == 1
}

// removeCopy deletes a copy whose work is safe in the repository. why says
// what is only in the copy, which then stays.
func (s *server) removeCopy(ctx context.Context, dir string) (why string, err error) {
	if !s.isTaskCopy(dir) {
		return "", errors.New("that folder isn't a task's copy")
	}
	repo, err := s.git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	if own, err := s.git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-dir"); err != nil || own == repo {
		return "", errors.Join(errors.New("that folder isn't a git worktree"), err)
	}
	changed, err := s.git(ctx, dir, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	if changed != "" {
		return "changes that aren't committed", nil
	}
	g := goneCopy{Repo: repo, From: s.copiedFrom(ctx, dir)}
	if g.Commit, err = s.git(ctx, dir, "rev-parse", "HEAD"); err != nil {
		return "", err
	}
	if g.Branch, err = s.git(ctx, dir, "symbolic-ref", "--quiet", "--short", "HEAD"); err != nil {
		g.Branch = ""
		on, err := s.git(ctx, dir, "for-each-ref", "--count=1", "--contains", g.Commit, "refs/heads", "refs/remotes", "refs/tags")
		if err != nil {
			return "", err
		}
		if on == "" {
			return "commits that are on no branch", nil
		}
	}
	data, err := json.Marshal(g)
	if err != nil {
		return "", err
	}
	if err := private.WriteFile(goneFile(dir), data); err != nil {
		return "", err
	}
	// From the repository: Windows doesn't delete a folder a program is in. git
	// itself refuses when something was changed since.
	if _, err := s.git(ctx, repo, "worktree", "remove", dir); err != nil {
		if _, stat := os.Lstat(filepath.Join(dir, ".git")); stat == nil {
			return "", errors.Join(err, os.Remove(goneFile(dir)))
		}
		// git let go of it, and a program still holds a file: what is left has no work in it.
		if err := os.RemoveAll(dir); err != nil {
			return "", err
		}
	}
	return "", nil
}

// restoreCopy makes a removed copy again, on its branch, for a task that goes
// on. A copy that is there is left as it is.
func (s *server) restoreCopy(ctx context.Context, dir string) error {
	if _, err := os.Lstat(dir); err == nil {
		return nil
	}
	g, ok := s.gone(dir)
	if !ok {
		return errors.New("this task's folder is gone")
	}
	has := func(commit string) bool {
		if commit == "" {
			return false
		}
		_, err := s.git(ctx, g.Repo, "cat-file", "-e", commit+"^{commit}")
		return err == nil
	}
	// At the commit it was first made at, so that its changes count from there.
	start := g.From
	if !has(start) {
		start = g.Commit
	}
	if !has(start) {
		return fmt.Errorf("the repository no longer has this task's last commit, %.7s", g.Commit)
	}
	if _, err := s.git(ctx, g.Repo, "worktree", "add", "--force", "--detach", dir, start); err != nil {
		return err
	}
	if g.Branch != "" {
		if _, err := s.git(ctx, dir, "switch", g.Branch); err == nil {
			return os.Remove(goneFile(dir))
		}
	}
	// It had no branch, or the branch is deleted or in use elsewhere.
	if start != g.Commit && has(g.Commit) {
		if _, err := s.git(ctx, dir, "switch", "--detach", g.Commit); err != nil {
			return err
		}
	}
	return os.Remove(goneFile(dir))
}

// folderSize is what a folder takes on the disk, as far as ctx lets it count.
func folderSize(ctx context.Context, dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil && d.Type().IsRegular() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// copyOnDisk is a task's copy and its size.
type copyOnDisk struct {
	Dir   string `json:"dir"`
	Bytes int64  `json:"bytes"`
}

// copiesHandler answers GET /api/app/copies with the copies on the disk. POST
// {"remove":[…]} deletes copies whose work is safe → {"removed","bytes","kept":[{"dir","why"}]};
// POST {"restore":"…"} makes a removed one again.
func (s *server) copiesHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		out := []copyOnDisk{}
		dirs, _ := filepath.Glob(filepath.Join(s.copiesDir(), "*", "*", ".git"))
		for _, d := range dirs {
			d = filepath.Dir(d)
			out = append(out, copyOnDisk{Dir: d, Bytes: folderSize(ctx, d)})
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	var in struct {
		Remove  []string
		Restore string
	}
	if !readJSON(w, r, &in) {
		return
	}
	// The work goes on when the window is closed meanwhile: half a copy helps nobody.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Minute)
	defer cancel()
	s.copying.Lock()
	defer s.copying.Unlock()
	if in.Restore != "" {
		dir := filepath.Clean(in.Restore)
		if !s.isTaskCopy(dir) {
			writeError(w, http.StatusBadRequest, errors.New("that folder isn't a task's copy"))
			return
		}
		if err := s.restoreCopy(ctx, dir); err != nil {
			writeError(w, http.StatusConflict, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	type kept struct {
		Dir string `json:"dir"`
		Why string `json:"why"`
	}
	out := struct {
		Removed int    `json:"removed"`
		Bytes   int64  `json:"bytes"`
		Kept    []kept `json:"kept"`
	}{Kept: []kept{}}
	for _, dir := range slices.Compact(slices.Sorted(slices.Values(in.Remove[:min(len(in.Remove), maxCopies)]))) {
		dir = filepath.Clean(dir)
		if _, ok := s.gone(dir); ok {
			continue
		}
		size := int64(0)
		if s.isTaskCopy(dir) {
			size = folderSize(ctx, dir)
		}
		why, err := s.removeCopy(ctx, dir)
		if err != nil {
			why = err.Error()
		}
		if why != "" {
			out.Kept = append(out.Kept, kept{dir, why})
			continue
		}
		out.Removed, out.Bytes = out.Removed+1, out.Bytes+size
	}
	writeJSON(w, http.StatusOK, out)
}
