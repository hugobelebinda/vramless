package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/momoElbn/vramless/internal/antigravity"
)

// taskHandler answers DELETE /api/app/task {"id","force"}: the task goes, with
// its conversation, its subagents and its copy of the project. 204 says it is
// gone. When work is only in the copy the answer is {"why"} and all of it stays,
// until the person says that it may go too (force).
func (s *server) taskHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID    string
		Force bool
	}
	if !readJSON(w, r, &in) {
		return
	}
	if !ocID.MatchString(in.ID) {
		writeError(w, http.StatusBadRequest, errors.New("that isn't a task"))
		return
	}
	// The work goes on when the window is closed meanwhile, as for the copies.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Minute)
	defer cancel()
	s.copying.Lock()
	defer s.copying.Unlock()
	why, err := s.deleteTask(ctx, in.ID, in.Force)
	switch {
	case err != nil:
		writeError(w, http.StatusConflict, err)
	case why != "":
		writeJSON(w, http.StatusOK, map[string]string{"why": why})
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *server) deleteTask(ctx context.Context, id string, force bool) (why string, err error) {
	mine := antigravity.Mine(id)
	var dir string
	if mine {
		t, err := s.agy.Get(id)
		if err != nil {
			return "", err
		}
		dir = t.Location.Directory
	} else {
		var t ocTask
		if err := s.askOpencode(ctx, "session/"+id, nil, &t); err != nil {
			return "", err
		}
		if t.ParentID != "" {
			return "", errors.New("that is a subagent, not a task")
		}
		dir = t.Location.Directory
	}
	if busy, err := s.worksFor(ctx, id); err != nil {
		return "", err
	} else if busy {
		return "", errors.New("the task is working. Stop it first")
	}
	// The copy first: when it can't go, the task is still there to try again.
	own := false
	if dir = filepath.Clean(dir); s.isTaskCopy(dir) {
		if own, err = s.onlyIn(ctx, dir, id); err != nil {
			return "", err
		}
	}
	if own {
		if why, err := s.dropCopy(ctx, dir, force); why != "" || err != nil {
			return why, err
		}
	}
	if mine {
		err = s.agy.Delete(id)
	} else {
		err = s.oc(ctx, http.MethodDelete, "/api/session/"+id, nil, nil) // and its subagents'
	}
	if err != nil {
		return "", fmt.Errorf("delete the conversation: %w", err)
	}
	if own { // nobody takes it up again
		if err := os.Remove(goneFile(dir)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			s.log.Debug("a deleted task's copy leaves its note", "error", err.Error())
		}
	}
	return "", nil
}

// worksFor reports whether the task or one of its subagents is at work: those go
// on after the task's own turn has ended.
func (s *server) worksFor(ctx context.Context, id string) (bool, error) {
	if slices.Contains(s.agy.Active(), id) {
		return true, nil
	}
	var active map[string]any
	if err := s.askOpencode(ctx, "session/active", nil, &active); err != nil {
		return false, err
	}
	for one := range active {
		for range 8 { // a subagent can have its own
			if one == id {
				return true, nil
			}
			var up ocTask
			if !ocID.MatchString(one) || s.askOpencode(ctx, "session/"+one, nil, &up) != nil || up.ParentID == "" {
				break
			}
			one = up.ParentID
		}
	}
	return false, nil
}

// onlyIn reports whether no task but this one is in dir.
func (s *server) onlyIn(ctx context.Context, dir, id string) (bool, error) {
	for _, archived := range []string{"false", "true"} {
		var there []ocTask
		if err := s.askOpencode(ctx, "session", url.Values{"location[directory]": {dir}, "parentID": {"null"}, "archived": {archived}}, &there); err != nil {
			return false, err
		}
		for _, t := range there {
			if t.ID != id && filepath.Clean(t.Location.Directory) == dir {
				return false, nil
			}
		}
		for _, t := range s.agy.List(archived == "true") {
			if t.ID != id && filepath.Clean(t.Location.Directory) == dir {
				return false, nil
			}
		}
	}
	return true, nil
}

// dropCopy removes a task's copy for good. why says what is only in it, unless
// force lets that go.
func (s *server) dropCopy(ctx context.Context, dir string, force bool) (why string, err error) {
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return "", nil // it was removed before
	}
	why, err = s.removeCopy(ctx, dir)
	if !force {
		if err != nil { // the project is gone, for example, and git has nothing to say about its copy
			s.log.Debug("a copy that git can't remove", "error", err.Error())
			return "files that git can't check", nil
		}
		return why, nil
	}
	if why == "" && err == nil {
		return "", nil
	}
	if repo, err := s.git(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil {
		// From the repository: Windows doesn't delete a folder a program is in.
		if _, err := s.git(ctx, repo, "worktree", "remove", "--force", dir); err == nil {
			return "", nil
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("delete the task's copy: %w", err)
	}
	return "", nil
}
