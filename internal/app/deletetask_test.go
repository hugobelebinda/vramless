package app

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/momoElbn/vramless/internal/antigravity"
)

// ocWithTasks is an opencode with sessions: id -> its folder, or its parent.
type ocWithTasks struct {
	folders, parents map[string]string
	active           []string
}

func (o *ocWithTasks) serve(w http.ResponseWriter, r *http.Request) {
	one := func(id string) map[string]any {
		return map[string]any{"id": id, "parentID": o.parents[id], "location": map[string]string{"directory": o.folders[id]}}
	}
	var data any
	switch id := strings.TrimPrefix(r.URL.Path, "/api/session/"); {
	case id == "active":
		on := map[string]any{}
		for _, a := range o.active {
			on[a] = map[string]any{}
		}
		data = on
	case id == r.URL.Path: // the list
		list := []any{}
		for _, id := range slices.Sorted(maps.Keys(o.folders)) {
			if o.folders[id] == r.URL.Query().Get("location[directory]") && r.URL.Query().Get("archived") == "true" {
				list = append(list, one(id))
			}
		}
		data = list
	case o.folders[id] == "" && o.parents[id] == "":
		http.Error(w, `{"message":"Session not found"}`, http.StatusNotFound)
		return
	case r.Method == http.MethodDelete:
		delete(o.folders, id)
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		data = one(id)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func TestDeletingATask(t *testing.T) {
	shop := project(t)
	oc := &ocWithTasks{folders: map[string]string{}, parents: map[string]string{"ses_child": "ses_busy"}, active: []string{"ses_child"}}
	c := newComputer(t, oc.serve)
	c.projects(t, shop)
	task := func(id string) string {
		var made taskCopy
		c.ask(t, http.MethodPost, "/api/app/copy", body(t, map[string]string{"folder": shop, "name": id}), &made)
		if made.Directory == "" {
			t.Fatalf("no copy for %s", id)
		}
		oc.folders[id] = made.Directory
		return made.Directory
	}
	// remove says how it went: "" when the task is gone.
	remove := func(id string, force bool) string {
		code, text := c.window(t, http.MethodDelete, "/api/app/task", body(t, map[string]any{"id": id, "force": force}))
		if code == http.StatusNoContent {
			return ""
		}
		var v struct{ Why, Error string }
		decodeJSON(t, text, &v)
		return v.Why + v.Error
	}
	there := func(path string) bool { _, err := os.Lstat(path); return !errors.Is(err, fs.ErrNotExist) }

	clean, dirty, loose, freed, shared, busy := task("ses_clean"), task("ses_dirty"), task("ses_loose"), task("ses_freed"), task("ses_shared"), task("ses_busy")
	oc.folders["ses_other"], oc.folders["ses_inplace"] = shared, shop
	gitIn(t, clean, "switch", "-q", "-c", "fix/total")
	write(t, clean, "new.txt", "one\n")
	gitIn(t, clean, "add", ".")
	gitIn(t, clean, "commit", "-q", "-m", "work")
	write(t, dirty, "notes.txt", "not committed\n")
	write(t, loose, "loose.txt", "on no branch\n")
	gitIn(t, loose, "add", ".")
	gitIn(t, loose, "commit", "-q", "-m", "work")
	c.ask(t, http.MethodPost, "/api/app/copies", body(t, map[string][]string{"remove": {freed}}), nil)
	if there(freed) || !there(goneFile(freed)) {
		t.Fatal("the freed copy is still there")
	}

	if why := remove("ses_clean", false); why != "" || there(clean) || there(goneFile(clean)) || oc.folders["ses_clean"] != "" {
		t.Errorf("a task whose work is committed: %q", why)
	}
	if gitIn(t, shop, "branch", "--list", "fix/total") == "" {
		t.Error("its branch went with it")
	}
	for id, what := range map[string]string{"ses_dirty": "changes that aren't committed", "ses_loose": "commits that are on no branch"} {
		dir := oc.folders[id]
		if why := remove(id, false); why != what || !there(dir) || oc.folders[id] == "" {
			t.Errorf("%s: %q, and it had to stay", id, why)
		}
		if why := remove(id, true); why != "" || there(dir) || oc.folders[id] != "" {
			t.Errorf("%s, with a yes: %q", id, why)
		}
	}
	if why := remove("ses_freed", false); why != "" || there(goneFile(freed)) {
		t.Errorf("a task whose copy was removed before: %q", why)
	}
	if why := remove("ses_shared", true); why != "" || !there(shared) || oc.folders["ses_shared"] != "" {
		t.Errorf("another task is in this copy: %q", why)
	}
	if why := remove("ses_inplace", true); why != "" || !there(filepath.Join(shop, "a.txt")) {
		t.Errorf("a task in the project's own folder: %q", why)
	}
	for id, says := range map[string]string{"ses_busy": "working", "ses_child": "subagent", "ses_never": "404", "../active": "isn't a task"} {
		if why := remove(id, true); !strings.Contains(why, says) {
			t.Errorf("%s: %q, want %q", id, why, says)
		}
	}
	if !there(busy) || oc.folders["ses_busy"] == "" {
		t.Error("a working task was touched")
	}

	// The project's repository is gone: git can't say what is in the copy.
	if err := os.RemoveAll(filepath.Join(shop, ".git")); err != nil {
		t.Fatal(err)
	}
	oc.active = nil
	if why := remove("ses_busy", false); why == "" || !there(busy) {
		t.Errorf("a copy that git can't check: %q", why)
	}
	if why := remove("ses_busy", true); why != "" || there(busy) {
		t.Errorf("a copy that git can't check, with a yes: %q", why)
	}

	// A Google account's task is Antigravity's.
	a, err := c.s.agy.Create(antigravity.Draft{Location: antigravity.Location{Directory: shop}, Model: antigravity.ModelRef{Provider: antigravity.Provider, ID: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if why := remove(a.ID, false); why != "" {
		t.Errorf("Antigravity's: %q", why)
	}
	if _, err := c.s.agy.Get(a.ID); err == nil {
		t.Error("Antigravity's task is still there")
	}
}
