package snapshot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/project"
)

// pj is the project whose folder and root are both dir.
func pj(dir string) project.Project { return project.Project{Dir: dir, Root: dir} }

// mustBeTemp fails unless dir lies inside the system temp directory and is
// not the test's own folder: nothing in this file may touch a real project.
func mustBeTemp(t *testing.T, dir string) {
	t.Helper()
	d, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(d) {
		t.Fatalf("project dir %q: %v", dir, err)
	}
	tmp, _ := filepath.EvalSymlinks(os.TempDir())
	rel, err := filepath.Rel(tmp, d)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		t.Fatalf("refusing to use %q: not inside the temp dir %q", dir, tmp)
	}
	if wd, _ := os.Getwd(); wd != "" {
		if r, err := filepath.Rel(d, wd); err == nil && !strings.HasPrefix(r, "..") {
			t.Fatalf("refusing to use %q: it holds the working directory", dir)
		}
	}
}

func startIn(t *testing.T, proj, data string) *Tracker {
	t.Helper()
	mustBeTemp(t, proj)
	mustBeTemp(t, data)
	t.Setenv("HOME", t.TempDir())
	tr, err := Start(pj(proj), data)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func take(t *testing.T, tr *Tracker, label string) string {
	t.Helper()
	h, err := tr.Take(context.Background(), label)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func changed(t *testing.T, tr *Tracker, a, b string) []string {
	t.Helper()
	got, err := tr.Changed(a, b)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func restoreAll(t *testing.T, tr *Tracker, paths []string, tree string) {
	t.Helper()
	m := map[string]string{}
	for _, p := range paths {
		m[p] = tree
	}
	errs, err := tr.Restore(context.Background(), m)
	if err != nil || len(errs) != 0 {
		t.Fatalf("restore: %v %v", err, errs)
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func TestTakeAndChanged(t *testing.T) {
	proj := t.TempDir()
	for _, n := range []string{"edit.txt", "gone.txt", "old name.txt", "mode.sh", "a/b/deep.txt"} {
		write(t, filepath.Join(proj, n), "content of "+n+"\n")
	}
	tr := startIn(t, proj, t.TempDir())
	t0 := take(t, tr, "before")
	if got := take(t, tr, "again"); got != t0 {
		t.Fatalf("unchanged tree gave %s, want %s", got, t0)
	}
	write(t, filepath.Join(proj, "edit.txt"), "edited\n")
	os.Remove(filepath.Join(proj, "gone.txt"))
	os.Rename(filepath.Join(proj, "old name.txt"), filepath.Join(proj, "new name.txt"))
	os.Chmod(filepath.Join(proj, "mode.sh"), 0o755)
	os.Symlink("edit.txt", filepath.Join(proj, "link"))
	os.WriteFile(filepath.Join(proj, "bin.dat"), []byte{0, 1, 2, 0xff, 0xfe, 0}, 0o644)
	newNames := []string{"sp ace.txt", "new\nline.txt", "co:lon.txt", "-leading.txt", "tab\tname", `quo"te`, "ünï.txt"}
	for _, n := range newNames {
		write(t, filepath.Join(proj, n), "x")
	}
	bad := "bad\xffbyte.txt" // not UTF-8; some filesystems refuse it
	if err := os.WriteFile(filepath.Join(proj, bad), []byte("x"), 0o644); err == nil {
		newNames = append(newNames, bad)
	}
	t1 := take(t, tr, "after")
	if t1 == t0 {
		t.Fatal("tree did not change")
	}
	want := append([]string{"edit.txt", "gone.txt", "old name.txt", "new name.txt", "mode.sh", "link", "bin.dat"}, newNames...)
	sort.Strings(want)
	if got := changed(t, tr, t0, t1); !reflect.DeepEqual(got, want) {
		t.Fatalf("changed\n got %q\nwant %q", got, want)
	}
	if got := changed(t, tr, t1, t1); len(got) != 0 {
		t.Fatalf("same tree: %q", got)
	}
	// Refs keep both trees.
	out, err := exec.Command("git", "--git-dir", tr.gitDir, "for-each-ref", "refs/springcode/").Output()
	if err != nil || strings.Count(string(out), "\n") < 1 {
		t.Fatalf("refs: %q %v", out, err)
	}
	for _, bad := range []string{"", "-p", "HEAD", "zz", t0 + "x"} {
		if _, err := tr.Changed(bad, t1); err == nil {
			t.Errorf("Changed(%q) must fail", bad)
		}
	}
}

func TestRestore(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "edit.txt"), "orig\n")
	write(t, filepath.Join(proj, "gone.txt"), "gone\n")
	write(t, filepath.Join(proj, "dir", "gone2.txt"), "gone2\n")
	write(t, filepath.Join(proj, "mode.sh"), "#!/bin/sh\n")
	os.Chmod(filepath.Join(proj, "mode.sh"), 0o755)
	os.Symlink("edit.txt", filepath.Join(proj, "link"))
	bin := []byte{0, 1, 2, 0xff, '\r', '\n', 0}
	os.WriteFile(filepath.Join(proj, "bin.dat"), bin, 0o644)
	write(t, filepath.Join(proj, "-dash name\n.txt"), "odd\n")
	tr := startIn(t, proj, t.TempDir())
	t0 := take(t, tr, "before")

	write(t, filepath.Join(proj, "edit.txt"), "edited\n")
	os.Remove(filepath.Join(proj, "gone.txt"))
	os.RemoveAll(filepath.Join(proj, "dir"))
	os.Chmod(filepath.Join(proj, "mode.sh"), 0o644)
	os.Remove(filepath.Join(proj, "link"))
	write(t, filepath.Join(proj, "link"), "now a file\n")
	os.WriteFile(filepath.Join(proj, "bin.dat"), []byte("text now"), 0o644)
	os.Remove(filepath.Join(proj, "-dash name\n.txt"))
	write(t, filepath.Join(proj, "new", "sub", "added.txt"), "added\n")
	write(t, filepath.Join(proj, "added2.txt"), "added\n")
	t1 := take(t, tr, "after")
	ch := changed(t, tr, t0, t1)
	if len(ch) != 9 {
		t.Fatalf("changed %q", ch)
	}
	restoreAll(t, tr, ch, t0)

	if read(t, filepath.Join(proj, "edit.txt")) != "orig\n" || read(t, filepath.Join(proj, "gone.txt")) != "gone\n" ||
		read(t, filepath.Join(proj, "dir", "gone2.txt")) != "gone2\n" || read(t, filepath.Join(proj, "-dash name\n.txt")) != "odd\n" {
		t.Fatal("content not restored")
	}
	if st, _ := os.Stat(filepath.Join(proj, "mode.sh")); st.Mode().Perm()&0o111 == 0 {
		t.Errorf("exec bit lost: %v", st.Mode())
	}
	if l, err := os.Readlink(filepath.Join(proj, "link")); err != nil || l != "edit.txt" {
		t.Errorf("link: %q %v", l, err)
	}
	if got, _ := os.ReadFile(filepath.Join(proj, "bin.dat")); !bytes.Equal(got, bin) {
		t.Errorf("binary: %q", got)
	}
	if exists(filepath.Join(proj, "new")) || exists(filepath.Join(proj, "added2.txt")) {
		t.Error("added files and their empty folders must be gone")
	}
	if !exists(proj) {
		t.Fatal("the root must stay")
	}
	// The restored tree is the old one.
	if got := take(t, tr, "check"); got != t0 {
		t.Errorf("after restore tree %s, want %s", got, t0)
	}
}

func TestRestoreKeepsNonEmptyFolders(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "keep.txt"), "k")
	tr := startIn(t, proj, t.TempDir())
	t0 := take(t, tr, "b")
	write(t, filepath.Join(proj, "d", "new.txt"), "n")
	write(t, filepath.Join(proj, "d", "other.txt"), "o") // not named
	take(t, tr, "a")
	restoreAll(t, tr, []string{"d/new.txt"}, t0)
	if exists(filepath.Join(proj, "d", "new.txt")) || !exists(filepath.Join(proj, "d", "other.txt")) {
		t.Error("only the named file goes; the folder stays while it holds something")
	}
}

func TestRestoreFileToDirAndBack(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a"), "file a\n")
	write(t, filepath.Join(proj, "b", "x"), "x\n")
	tr := startIn(t, proj, t.TempDir())
	t0 := take(t, tr, "b")
	os.Remove(filepath.Join(proj, "a"))
	write(t, filepath.Join(proj, "a", "inner"), "dir now\n")
	os.RemoveAll(filepath.Join(proj, "b"))
	write(t, filepath.Join(proj, "b"), "file now\n")
	t1 := take(t, tr, "a")
	restoreAll(t, tr, changed(t, tr, t0, t1), t0)
	if take(t, tr, "c") != t0 {
		t.Fatal("not restored")
	}
}

func TestRestoreDirectoryLeftAlone(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a.txt"), "a\n")
	write(t, filepath.Join(proj, "ok.txt"), "ok\n")
	tr := startIn(t, proj, t.TempDir())
	t0 := take(t, tr, "b")
	// a.txt is now a folder with a file in it; ok.txt changed.
	os.Remove(filepath.Join(proj, "a.txt"))
	write(t, filepath.Join(proj, "a.txt", "keep"), "precious\n")
	write(t, filepath.Join(proj, "ok.txt"), "changed\n")
	// And a path absent from the tree that is a directory now.
	write(t, filepath.Join(proj, "newdir", "f"), "f\n")
	errs, err := tr.Restore(context.Background(), map[string]string{"a.txt": t0, "ok.txt": t0, "newdir": t0})
	if err == nil {
		t.Fatal("want an overall error")
	}
	if errs["a.txt"] == nil || errs["newdir"] == nil || errs["ok.txt"] != nil {
		t.Fatalf("errors %v", errs)
	}
	if read(t, filepath.Join(proj, "a.txt", "keep")) != "precious\n" || read(t, filepath.Join(proj, "newdir", "f")) != "f\n" {
		t.Error("a folder must be left alone")
	}
	if read(t, filepath.Join(proj, "ok.txt")) != "ok\n" {
		t.Error("paths that succeed stay restored")
	}
}

func TestRestoreRefusesOutside(t *testing.T) {
	base := t.TempDir()
	proj, outside := filepath.Join(base, "proj"), filepath.Join(base, "outside")
	write(t, filepath.Join(proj, "d", "f"), "inside f\n")
	write(t, filepath.Join(proj, "ok.txt"), "ok\n")
	write(t, filepath.Join(outside, "f"), "OUTSIDE\n")
	write(t, filepath.Join(outside, "g"), "OUTSIDE g\n")
	write(t, filepath.Join(base, "sibling"), "SIBLING\n")
	tr := startIn(t, proj, t.TempDir())
	t0 := take(t, tr, "b")
	write(t, filepath.Join(proj, "ok.txt"), "changed\n")

	t.Run("bad paths refuse the whole call", func(t *testing.T) {
		for _, bad := range []string{
			"../sibling", "d/../../sibling", "/etc/passwd", filepath.Join(proj, "d", "f"), ".git", ".git/config", "a/.git/hooks/x", "a/.GIT/x",
			"", ".", "./ok.txt", "d//f", "d/", "nul\x00byte", "d/./f",
		} {
			errs, err := tr.Restore(context.Background(), map[string]string{bad: t0, "ok.txt": t0})
			if err == nil || errs[bad] == nil {
				t.Errorf("%q: err %v errs %v", bad, err, errs)
			}
			if read(t, filepath.Join(proj, "ok.txt")) != "changed\n" {
				t.Fatalf("%q: a bad path must stop the whole call", bad)
			}
		}
		if _, err := tr.Restore(context.Background(), map[string]string{"ok.txt": "nothex"}); err == nil {
			t.Error("a bad tree must be refused")
		}
		if read(t, filepath.Join(base, "sibling")) != "SIBLING\n" {
			t.Fatal("sibling touched")
		}
	})

	t.Run("link parent", func(t *testing.T) {
		os.RemoveAll(filepath.Join(proj, "d"))
		if err := os.Symlink(outside, filepath.Join(proj, "d")); err != nil {
			t.Fatal(err)
		}
		// d/f is in the tree (write through the link would hit outside/f); d/g is
		// absent from it (a delete through the link would remove outside/g).
		errs, err := tr.Restore(context.Background(), map[string]string{"d/f": t0, "d/g": t0})
		if err == nil || errs["d/f"] == nil || errs["d/g"] == nil {
			t.Fatalf("err %v errs %v", err, errs)
		}
		if read(t, filepath.Join(outside, "f")) != "OUTSIDE\n" || read(t, filepath.Join(outside, "g")) != "OUTSIDE g\n" {
			t.Fatal("outside written or deleted through a link")
		}
		// An inside link is refused too.
		os.Remove(filepath.Join(proj, "d"))
		os.MkdirAll(filepath.Join(proj, "real"), 0o755)
		write(t, filepath.Join(proj, "real", "g"), "real g\n")
		os.Symlink("real", filepath.Join(proj, "d"))
		errs, _ = tr.Restore(context.Background(), map[string]string{"d/g": t0})
		if errs["d/g"] == nil || !exists(filepath.Join(proj, "real", "g")) {
			t.Errorf("link parent inside the root: %v", errs)
		}
	})

	t.Run("deeper link and file parent", func(t *testing.T) {
		os.RemoveAll(filepath.Join(proj, "d"))
		os.MkdirAll(filepath.Join(proj, "d"), 0o755)
		os.Symlink(outside, filepath.Join(proj, "d", "x"))
		errs, _ := tr.Restore(context.Background(), map[string]string{"d/x/f": t0, "d/x/g": t0})
		if errs["d/x/f"] == nil || errs["d/x/g"] == nil || read(t, filepath.Join(outside, "g")) != "OUTSIDE g\n" {
			t.Errorf("errs %v", errs)
		}
	})

	t.Run("link as the target is removed, not followed", func(t *testing.T) {
		os.Symlink(outside, filepath.Join(proj, "lnk"))
		errs, err := tr.Restore(context.Background(), map[string]string{"lnk": t0})
		if err != nil || len(errs) != 0 {
			t.Fatalf("%v %v", err, errs)
		}
		if exists(filepath.Join(proj, "lnk")) || read(t, filepath.Join(outside, "f")) != "OUTSIDE\n" {
			t.Fatal("the link goes, its target stays")
		}
	})
}

func TestIgnoredUntouched(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, ".gitignore"), "*.log\nbuild/\n")
	write(t, filepath.Join(proj, "a.txt"), "a\n")
	tr := startIn(t, proj, t.TempDir())
	t0 := take(t, tr, "b")
	write(t, filepath.Join(proj, "x.log"), "log\n")
	write(t, filepath.Join(proj, "build", "o.bin"), "bin\n")
	write(t, filepath.Join(proj, "a.txt"), "changed\n")
	t1 := take(t, tr, "a")
	if got := changed(t, tr, t0, t1); !reflect.DeepEqual(got, []string{"a.txt"}) {
		t.Fatalf("changed %q", got)
	}
	errs, err := tr.Restore(context.Background(), map[string]string{"x.log": t0, "build/o.bin": t0, "a.txt": t0})
	if err != nil || len(errs) != 0 {
		t.Fatalf("%v %v", err, errs)
	}
	if read(t, filepath.Join(proj, "x.log")) != "log\n" || read(t, filepath.Join(proj, "build", "o.bin")) != "bin\n" {
		t.Error("ignored files must never be touched")
	}
	if read(t, filepath.Join(proj, "a.txt")) != "a\n" {
		t.Error("a.txt")
	}
}

func TestGlobalExcludesNotRead(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	write(t, filepath.Join(home, ".config", "git", "ignore"), "secret.txt\n")
	write(t, filepath.Join(home, ".gitconfig"), "[core]\n\texcludesFile = "+filepath.Join(home, "ex")+"\n")
	write(t, filepath.Join(home, "ex"), "other.txt\n")
	proj := t.TempDir()
	mustBeTemp(t, proj)
	data := t.TempDir()
	tr, err := Start(pj(proj), data)
	if err != nil {
		t.Fatal(err)
	}
	t0 := take(t, tr, "b")
	write(t, filepath.Join(proj, "secret.txt"), "s")
	write(t, filepath.Join(proj, "other.txt"), "o")
	t1 := take(t, tr, "a")
	if got := changed(t, tr, t0, t1); !reflect.DeepEqual(got, []string{"other.txt", "secret.txt"}) {
		t.Fatalf("the user's global excludes must not apply: %q", got)
	}
}

func TestAttributesDoNotConvert(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, ".gitattributes"), "* text eol=crlf\n*.dat filter=lfs\n")
	os.WriteFile(filepath.Join(proj, "unix.txt"), []byte("a\nb\n"), 0o644)
	os.WriteFile(filepath.Join(proj, "dos.txt"), []byte("a\r\nb\r\n"), 0o644)
	tr := startIn(t, proj, t.TempDir())
	t0 := take(t, tr, "b")
	os.WriteFile(filepath.Join(proj, "unix.txt"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(proj, "dos.txt"), []byte("x"), 0o644)
	t1 := take(t, tr, "a")
	restoreAll(t, tr, changed(t, tr, t0, t1), t0)
	if read(t, filepath.Join(proj, "unix.txt")) != "a\nb\n" || read(t, filepath.Join(proj, "dos.txt")) != "a\r\nb\r\n" {
		t.Fatal("line endings must come back byte for byte")
	}
}

// digest hashes every file, link and folder under dir.
func digest(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		info, _ := d.Info()
		fmt.Fprintf(h, "%s %v %d\n", rel, info.Mode(), info.Size())
		if d.Type().IsRegular() {
			b, _ := os.ReadFile(p)
			h.Write(b)
		}
		return nil
	})
	return fmt.Sprintf("%x", h.Sum(nil))
}

func TestUserRepoUntouched(t *testing.T) {
	proj := t.TempDir()
	mustBeTemp(t, proj)
	gitc := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", proj, "-c", "user.name=u", "-c", "user.email=u@u"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	gitc("init", "-q")
	write(t, filepath.Join(proj, "a.txt"), "a\n")
	write(t, filepath.Join(proj, "sub", "b.txt"), "b\n")
	gitc("add", "a.txt")
	gitc("commit", "-qm", "one")
	gdir := filepath.Join(proj, ".git")
	d0 := digest(t, gdir)
	tr := startIn(t, proj, t.TempDir())
	step := func(name string) {
		t.Helper()
		if d := digest(t, gdir); d != d0 {
			t.Fatalf(".git changed after %s", name)
		}
	}
	step("Start")
	t0 := take(t, tr, "b")
	step("Take")
	write(t, filepath.Join(proj, "a.txt"), "changed\n")
	write(t, filepath.Join(proj, "new.txt"), "n\n")
	os.Remove(filepath.Join(proj, "sub", "b.txt"))
	t1 := take(t, tr, "a")
	step("Take 2")
	ch := changed(t, tr, t0, t1)
	step("Changed")
	tr.Stats()
	step("Stats")
	restoreAll(t, tr, ch, t0)
	step("Restore")
	if err := tr.Prune(time.Now().Add(100 * 24 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	step("Prune")
	if read(t, filepath.Join(proj, "a.txt")) != "a\n" || read(t, filepath.Join(proj, "sub", "b.txt")) != "b\n" {
		t.Fatal("restore did not work in a git project")
	}
}

func TestNothingOutsideRoot(t *testing.T) {
	base := t.TempDir()
	proj := filepath.Join(base, "proj")
	write(t, filepath.Join(proj, "a.txt"), "a\n")
	write(t, filepath.Join(base, "neighbour.txt"), "n\n")
	data := t.TempDir()
	tr := startIn(t, proj, data)
	d0 := digest(t, base)
	t0 := take(t, tr, "b")
	write(t, filepath.Join(proj, "a.txt"), "b\n")
	t1 := take(t, tr, "a")
	restoreAll(t, tr, changed(t, tr, t0, t1), t0)
	// The project is back; the neighbours never moved.
	if d := digest(t, base); d != d0 {
		t.Fatal("something outside the root changed")
	}
}

func setAge(t *testing.T, gitDir string, age time.Duration) {
	t.Helper()
	old := time.Now().Add(-age)
	filepath.WalkDir(filepath.Join(gitDir, "objects"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			os.Chtimes(p, old, old)
		}
		return nil
	})
}

func gitOut(t *testing.T, tr *Tracker, args ...string) string {
	t.Helper()
	out, err := tr.git(context.Background(), args...)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPrune(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a.txt"), "a\n")
	tr := startIn(t, proj, t.TempDir())
	write(t, filepath.Join(proj, "old.txt"), "this content is only in the old tree\n")
	oldTree := take(t, tr, "old")
	write(t, filepath.Join(proj, "new.txt"), "this content is only in the new tree\n")
	newTree := take(t, tr, "new")
	// Age the first ref past 30 days: its name carries the time.
	refs := strings.Fields(gitOut(t, tr, "for-each-ref", "--format=%(refname)", "refs/springcode/"))
	if len(refs) != 2 {
		t.Fatalf("refs %v", refs)
	}
	sort.Strings(refs)
	oldRef := refs[0]
	oldCommit := strings.TrimSpace(gitOut(t, tr, "rev-parse", oldRef))
	gitOut(t, tr, "update-ref", "-d", oldRef)
	aged := fmt.Sprintf("refs/springcode/%d-old", time.Now().Add(-31*24*time.Hour).UnixNano())
	gitOut(t, tr, "update-ref", aged, oldCommit)
	// The second tree's commit has the first as its parent: cut that link by
	// re-making it without a parent so only the ref holds the old tree.
	newCommit := strings.TrimSpace(gitOut(t, tr, "commit-tree", newTree, "-m", "x"))
	for _, r := range strings.Fields(gitOut(t, tr, "for-each-ref", "--format=%(refname)", "refs/springcode/")) {
		if r != aged {
			gitOut(t, tr, "update-ref", r, newCommit)
		}
	}
	setAge(t, tr.gitDir, 40*24*time.Hour)
	if err := tr.Prune(time.Now()); err != nil {
		t.Fatal(err)
	}
	left := strings.Fields(gitOut(t, tr, "for-each-ref", "--format=%(refname)", "refs/springcode/"))
	if len(left) != 1 || left[0] == aged {
		t.Fatalf("refs after prune: %v", left)
	}
	if _, err := tr.git(context.Background(), "cat-file", "-e", oldTree); err == nil {
		t.Error("the old tree's objects must be pruned")
	}
	if _, err := tr.git(context.Background(), "cat-file", "-e", newTree); err != nil {
		t.Errorf("the recent tree must stay: %v", err)
	}
	// Once per 24 hours.
	gitOut(t, tr, "update-ref", aged, newCommit)
	if err := tr.Prune(time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(strings.Fields(gitOut(t, tr, "for-each-ref", "refs/springcode/"))) < 6 { // 2 refs, 3 fields each
		t.Error("a second prune within 24 h must do nothing")
	}
	if err := tr.Prune(time.Now().Add(25 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gitOut(t, tr, "for-each-ref", "refs/springcode/"), aged) {
		t.Error("prune after 24 h must run")
	}
}

func TestRootFallsBack(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	sub := filepath.Join(root, "sub")
	write(t, filepath.Join(root, "top.txt"), "t\n")
	write(t, filepath.Join(sub, "in.txt"), "i\n")
	mustBeTemp(t, root)
	data := t.TempDir()
	t.Setenv("HOME", t.TempDir())

	tr, err := Start(project.Project{Dir: sub, Root: root}, data)
	if err != nil {
		t.Fatal(err)
	}
	rr, _ := filepath.EvalSymlinks(root)
	if tr.Root() != rr {
		t.Fatalf("root %q want %q", tr.Root(), rr)
	}
	t0 := take(t, tr, "b")
	write(t, filepath.Join(root, "top.txt"), "changed\n")
	if got := changed(t, tr, t0, take(t, tr, "a")); !reflect.DeepEqual(got, []string{"top.txt"}) {
		t.Fatalf("paths are root-relative: %q", got)
	}
	// A second Start from the sub folder shares the repo of the root.
	tr2, err := Start(project.Project{Dir: sub, Root: root}, data)
	if err != nil || tr2.gitDir != tr.gitDir {
		t.Fatalf("keyed by root: %v %v", err, tr2)
	}
	// The old key (working directory) is not used or touched.
	if entries, _ := os.ReadDir(filepath.Join(data, "snapshot")); len(entries) != 1 {
		t.Errorf("repos %v", entries)
	}

	// Root too large (the home folder): fall back to the working directory.
	t.Setenv("HOME", root)
	tr3, err := Start(project.Project{Dir: sub, Root: root}, data)
	if err != nil {
		t.Fatal(err)
	}
	rs, _ := filepath.EvalSymlinks(sub)
	if tr3.Root() != rs {
		t.Fatalf("fallback root %q want %q", tr3.Root(), rs)
	}
	// Both too large: today's error.
	if _, err := Start(project.Project{Dir: root, Root: root}, data); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err %v", err)
	}
}

func TestDisplayPath(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "repo")
	write(t, filepath.Join(root, "a", "x.txt"), "x")
	write(t, filepath.Join(root, "b", "y.txt"), "y")
	mustBeTemp(t, root)
	t.Setenv("HOME", t.TempDir())
	tr, err := Start(project.Project{Dir: filepath.Join(root, "a"), Root: root}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"a/x.txt": "x.txt", "b/y.txt": "../b/y.txt", "top.txt": "../top.txt"} {
		if got := tr.DisplayPath(in); got != want {
			t.Errorf("DisplayPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestConcurrentTakeAndStats(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a.go"), "one\n")
	tr := startIn(t, proj, t.TempDir())
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := 0; i < 8; i++ {
		wg.Add(3)
		go func() {
			defer wg.Done()
			_, err := tr.Take(context.Background(), "c")
			errs <- err
		}()
		go func() {
			defer wg.Done()
			_, err := tr.Stats()
			errs <- err
		}()
		go func(i int) {
			defer wg.Done()
			write(t, filepath.Join(proj, fmt.Sprintf("f%d.txt", i)), "x")
			errs <- nil
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

func TestTwoTrackersOneProject(t *testing.T) {
	proj, data := t.TempDir(), t.TempDir()
	write(t, filepath.Join(proj, "a.go"), "one\n")
	a := startIn(t, proj, data)
	b := startIn(t, proj, data)
	var wg sync.WaitGroup
	for _, tr := range []*Tracker{a, b} {
		for i := 0; i < 5; i++ {
			wg.Add(1)
			go func(tr *Tracker) {
				defer wg.Done()
				if _, err := tr.Take(context.Background(), "c"); err != nil {
					t.Error(err)
				}
			}(tr)
		}
	}
	wg.Wait()
}

func TestLockTimesOut(t *testing.T) {
	proj, data := t.TempDir(), t.TempDir()
	tr := startIn(t, proj, data)
	old := lockWait
	lockWait = 50 * time.Millisecond
	defer func() { lockWait = old }()
	unlock, err := tr.lockFile()
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	// A second holder in the same process (another open file) must wait and fail.
	if _, err := tr.lockFile(); err == nil {
		t.Fatal("want a lock error")
	}
}

func TestSlowSnapshotTurnsOff(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a.txt"), "a")
	tr := startIn(t, proj, t.TempDir())
	var notes []string
	tr.SetNotify(func(s string) { notes = append(notes, s) })
	old := takeTimeout
	takeTimeout = time.Nanosecond
	_, err := tr.Take(context.Background(), "x")
	takeTimeout = old
	if err == nil {
		t.Fatal("want a timeout error")
	}
	if _, err2 := tr.Take(context.Background(), "y"); !errors.Is(err2, ErrOff) {
		t.Fatalf("after a failure snapshots stay off: %v", err2)
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "snapshots") {
		t.Fatalf("one note, got %q", notes)
	}
	// Stats keeps working: the sidebar does not depend on the switch.
	if _, err := tr.Stats(); err != nil {
		t.Fatal(err)
	}
}

func TestCancelledCallerDoesNotTurnOff(t *testing.T) {
	proj := t.TempDir()
	tr := startIn(t, proj, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tr.Take(ctx, "x"); err == nil {
		t.Fatal("want an error")
	}
	if _, err := tr.Take(context.Background(), "y"); err != nil {
		t.Fatalf("a cancelled caller must not turn snapshots off: %v", err)
	}
}

func TestNestedRepoExcluded(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a.txt"), "a")
	tr := startIn(t, proj, t.TempDir())
	var notes []string
	tr.SetNotify(func(s string) { notes = append(notes, s) })
	t0 := take(t, tr, "b")
	nested := filepath.Join(proj, "vendor", "lib")
	if out, err := exec.Command("git", "-C", filepath.Join(proj), "init", "-q", nested).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	write(t, filepath.Join(nested, "inner.txt"), "inner")
	write(t, filepath.Join(proj, "a.txt"), "changed")
	t1 := take(t, tr, "a")
	if got := changed(t, tr, t0, t1); !reflect.DeepEqual(got, []string{"a.txt"}) {
		t.Fatalf("nested repository must be excluded as a whole: %q", got)
	}
	write(t, filepath.Join(nested, "inner2.txt"), "inner")
	t2 := take(t, tr, "c")
	if t2 != t1 {
		t.Error("changes in a nested repository are not tracked")
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "vendor/lib") {
		t.Fatalf("one note per tracker: %q", notes)
	}
	// Restore never writes into it.
	errs, err := tr.Restore(context.Background(), map[string]string{"vendor/lib/inner.txt": t0})
	if err != nil || len(errs) != 0 || !exists(filepath.Join(nested, "inner.txt")) {
		t.Errorf("restore into a nested repository: %v %v", err, errs)
	}
}

func TestShadowRepoInsideProjectExcluded(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a.txt"), "a")
	os.MkdirAll(filepath.Join(proj, "data"), 0o755)
	tr := startIn(t, proj, filepath.Join(proj, "data"))
	t0 := take(t, tr, "b")
	write(t, filepath.Join(proj, "a.txt"), "b")
	t1 := take(t, tr, "a")
	if got := changed(t, tr, t0, t1); !reflect.DeepEqual(got, []string{"a.txt"}) {
		t.Fatalf("%q", got)
	}
}

func TestPerformance(t *testing.T) {
	if os.Getenv("SPRING_SNAP_PERF") == "" {
		t.Skip("set SPRING_SNAP_PERF=1 to measure")
	}
	proj := t.TempDir()
	for i := 0; i < 5000; i++ {
		write(t, filepath.Join(proj, fmt.Sprintf("d%02d", i%50), fmt.Sprintf("f%04d.txt", i)), fmt.Sprintf("file %d\n", i))
	}
	tr := startIn(t, proj, t.TempDir())
	take(t, tr, "warm")
	for i := 0; i < 3; i++ {
		s := time.Now()
		take(t, tr, "same")
		t.Logf("Take, no change:    %v", time.Since(s))
	}
	for i := 0; i < 3; i++ {
		write(t, filepath.Join(proj, "d00", "f0000.txt"), fmt.Sprintf("changed %d\n", i))
		s := time.Now()
		take(t, tr, "one")
		t.Logf("Take, one changed:  %v", time.Since(s))
	}
}
