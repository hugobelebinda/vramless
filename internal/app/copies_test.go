package app

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

type copiesAnswer struct {
	Removed int
	Bytes   int64
	Kept    []struct{ Dir, Why string }
}

func TestCopiesOfSettledTasksAreRemovedAndComeBack(t *testing.T) {
	t.Parallel()
	dir := project(t)
	s, _ := newGitServer(t, dir)
	make1 := func(name string) string {
		var made taskCopy
		decodeJSON(t, ask(t, s, http.MethodPost, "/api/app/copy", body(t, map[string]string{"folder": dir, "name": name})).Body.String(), &made)
		if made.Directory == "" {
			t.Fatalf("no copy for %s", name)
		}
		return made.Directory
	}
	commit := func(dir string) string {
		gitIn(t, dir, "add", ".")
		gitIn(t, dir, "commit", "-q", "-m", "work")
		return gitIn(t, dir, "rev-parse", "HEAD")
	}
	remove := func(dirs ...string) (got copiesAnswer) {
		decodeJSON(t, ask(t, s, http.MethodPost, "/api/app/copies", body(t, map[string][]string{"remove": dirs})).Body.String(), &got)
		return got
	}
	view := func(dir string) folderGit { return s.folderGit(t.Context(), dir) }

	branched, untouched, dirty, loose := make1("branched"), make1("untouched"), make1("dirty"), make1("loose")
	gitIn(t, branched, "switch", "-q", "-c", "fix/total")
	write(t, branched, "new.txt", "one\ntwo\n")
	head := commit(branched)
	before := view(branched)
	write(t, dirty, "notes.txt", "not committed\n")
	write(t, loose, "loose.txt", "on no branch\n")
	lost := commit(loose)

	var there []copyOnDisk
	decodeJSON(t, ask(t, s, http.MethodGet, "/api/app/copies", "").Body.String(), &there)
	if len(there) != 4 || there[0].Bytes == 0 {
		t.Fatalf("copies on the disk: %+v", there)
	}

	got := remove(branched, untouched, dirty, loose, dir, filepath.Dir(branched))
	if got.Removed != 2 || got.Bytes == 0 || len(got.Kept) != 4 {
		t.Fatalf("removed: %+v", got)
	}
	for _, d := range []string{dirty, loose, dir, filepath.Dir(branched)} {
		if _, err := os.Stat(d); err != nil {
			t.Errorf("%s had to stay: %v", d, err)
		}
	}
	if gitIn(t, loose, "rev-parse", "HEAD") != lost {
		t.Error("the commits on no branch moved")
	}
	if g := view(branched); !g.Gone || g.Branch != "fix/total" || !g.Copy {
		t.Errorf("a removed copy shows as %+v", g)
	}
	if again := remove(branched); again.Removed != 0 || len(again.Kept) != 0 {
		t.Errorf("removed twice: %+v", again)
	}
	if other := make1("branched"); other == branched {
		t.Error("a new task took the folder of a settled one")
	}

	for _, d := range []string{branched, untouched, branched} { // the last is there already
		if w := ask(t, s, http.MethodPost, "/api/app/copies", body(t, map[string]string{"restore": d})); w.Code != http.StatusNoContent {
			t.Fatalf("restore %s: %d %s", d, w.Code, w.Body)
		}
	}
	if g := view(branched); g != before || gitIn(t, branched, "rev-parse", "HEAD") != head {
		t.Errorf("it came back as %+v, was %+v", g, before)
	}
	if g := view(untouched); g.Gone || !g.Detached || g.Add != 0 {
		t.Errorf("the untouched one came back as %+v", g)
	}

	// Its branch was merged and deleted meanwhile.
	remove(branched)
	gitIn(t, dir, "merge", "-q", "fix/total")
	gitIn(t, dir, "branch", "-q", "-D", "fix/total")
	if w := ask(t, s, http.MethodPost, "/api/app/copies", body(t, map[string]string{"restore": branched})); w.Code != http.StatusNoContent {
		t.Fatalf("restore without its branch: %d %s", w.Code, w.Body)
	}
	if g := view(branched); !g.Detached || gitIn(t, branched, "rev-parse", "HEAD") != head {
		t.Errorf("without its branch it came back as %+v", g)
	}

	for _, d := range []string{dir, filepath.Join(filepath.Dir(branched), "never-was")} {
		if w := ask(t, s, http.MethodPost, "/api/app/copies", body(t, map[string]string{"restore": d})); w.Code < 400 {
			t.Errorf("restored %s: %d", d, w.Code)
		}
	}
}

// In the project's own folder the changes are those of its branch: committed or
// not. On the default branch there is nothing to compare with but the last commit.
func TestAFoldersChangesAreItsBranchs(t *testing.T) {
	t.Parallel()
	dir := project(t)
	s, _ := newGitServer(t, dir)
	lines := func() (int, int) {
		n := 0
		for _, f := range s.changes(t.Context(), dir) {
			n += f.Additions
		}
		return n, s.folderGit(t.Context(), dir).Add
	}
	want := func(what string, n int) {
		t.Helper()
		if files, count := lines(); files != n || count != n {
			t.Errorf("%s: %d lines in the panel and %d in the count, want %d", what, files, count, n)
		}
	}
	write(t, dir, "one.txt", "one\n")
	want("not committed, on the default branch", 1)
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "one")
	want("committed on the default branch", 0)
	gitIn(t, dir, "switch", "-q", "-c", "fix/tax")
	want("a new branch", 0)
	write(t, dir, "two.txt", "one\ntwo\n")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "two")
	write(t, dir, "three.txt", "one\ntwo\nthree\n")
	want("a commit and a new file", 5)
}
