package project

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func mkdir(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestFindRepo(t *testing.T) {
	repo := t.TempDir()
	sub := mkdir(t, filepath.Join(repo, "a", "b"))
	mkdir(t, filepath.Join(repo, ".git"))
	if got, want := Find(sub), (Project{Dir: sub, Root: repo}); got != want {
		t.Errorf("folder: got %+v, want %+v", got, want)
	}
	if got, want := Find(repo), (Project{Dir: repo, Root: repo}); got != want {
		t.Errorf("in the root: got %+v, want %+v", got, want)
	}
	// A worktree has a .git file; the nearest one counts.
	tree := filepath.Join(repo, "a")
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, want := Find(sub), (Project{Dir: sub, Root: tree}); got != want {
		t.Errorf("file: got %+v, want %+v", got, want)
	}
}

func TestNoRepo(t *testing.T) {
	dir := t.TempDir()
	p := Find(dir)
	if want := (Project{Dir: dir, Root: dir}); p != want {
		t.Fatalf("got %+v, want %+v", p, want)
	}
	for abs, want := range map[string]string{
		dir:                                   ".",
		filepath.Join(dir, "x"):               "x",
		filepath.Join(dir, "..x"):             "..x",
		filepath.Join(dir, "s", "x"):          "s/x",
		filepath.Dir(dir):                     filepath.Dir(dir),
		dir + "x":                             dir + "x",
		filepath.Join(filepath.Dir(dir), "x"): filepath.Join(filepath.Dir(dir), "x"),
	} {
		if got := p.Resource(abs); got != want {
			t.Errorf("Resource(%s) = %s, want %s", abs, got, want)
		}
		if got := p.Inside(abs); got == filepath.IsAbs(want) {
			t.Errorf("Inside(%s) = %v", abs, got)
		}
	}
}

func TestInsideSibling(t *testing.T) {
	repo := t.TempDir()
	mkdir(t, filepath.Join(repo, ".git"))
	p := Find(mkdir(t, filepath.Join(repo, "a")))
	x := filepath.Join(repo, "b", "x")
	if !p.Inside(x) || p.Resource(x) != "../b/x" {
		t.Errorf("inside %v, resource %s", p.Inside(x), p.Resource(x))
	}
	if got := p.Resource(filepath.Join(repo, "a", "x")); got != "x" {
		t.Errorf("own file: %s", got)
	}
	if out := filepath.Join(filepath.Dir(repo), "x"); p.Inside(out) || p.Resource(out) != out {
		t.Errorf("outside: inside %v, resource %s", p.Inside(out), p.Resource(out))
	}
}

func TestRootFolderNeverCounts(t *testing.T) {
	p := Project{Dir: "/w", Root: "/"}
	if p.Inside("/etc/x") || !p.Inside("/w/x") {
		t.Error("a repository in / holds everything")
	}
	if (Project{}).Inside("/x") {
		t.Error("no project holds everything")
	}
}

func TestUp(t *testing.T) {
	got := Project{Dir: "/a/b", Root: "/a"}.Up()
	if want := []string{"/a/b", "/a", "/"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
