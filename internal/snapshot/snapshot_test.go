package snapshot

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func start(t *testing.T, proj string) *Tracker {
	t.Helper()
	return startIn(t, proj, t.TempDir())
}

func TestStatsEdit(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a.go"), "one\ntwo\nthree\n")
	tr := start(t, proj)
	write(t, filepath.Join(proj, "a.go"), "one\nTWO\nthree\nfour\nfive\n")
	got, err := tr.Stats()
	if err != nil {
		t.Fatal(err)
	}
	want := []FileStat{{"a.go", 3, 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestStatsBashChange(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a.go"), "x\n")
	tr := start(t, proj)
	write(t, filepath.Join(proj, "sub", "new.txt"), "hello\nworld\n")
	got, err := tr.Stats()
	if err != nil {
		t.Fatal(err)
	}
	want := []FileStat{{"sub/new.txt", 2, 0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestNonGitDir(t *testing.T) {
	proj := t.TempDir()
	tr := start(t, proj)
	if tr.Baseline() == "" {
		t.Fatal("empty baseline")
	}
	got, err := tr.Stats()
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestIgnored(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, ".gitignore"), "*.log\nbuild/\n")
	tr := start(t, proj)
	write(t, filepath.Join(proj, "x.log"), "a\n")
	write(t, filepath.Join(proj, "build", "o.bin"), "a\n")
	write(t, filepath.Join(proj, "keep.txt"), "a\n")
	got, err := tr.Stats()
	if err != nil {
		t.Fatal(err)
	}
	want := []FileStat{{"keep.txt", 1, 0}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestUntouchedProjectGit(t *testing.T) {
	proj := t.TempDir()
	if out, err := exec.Command("git", "-C", proj, "init", "-q").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	write(t, filepath.Join(proj, "a.txt"), "a\n")
	if out, err := exec.Command("git", "-C", proj, "add", "a.txt").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	read := func() (string, string) {
		h, _ := os.ReadFile(filepath.Join(proj, ".git", "HEAD"))
		i, _ := os.ReadFile(filepath.Join(proj, ".git", "index"))
		return string(h), string(i)
	}
	h0, i0 := read()
	tr := start(t, proj)
	write(t, filepath.Join(proj, "b.txt"), "b\n")
	got, err := tr.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []FileStat{{"b.txt", 1, 0}}) {
		t.Fatalf("got %v (project .git must be excluded)", got)
	}
	h1, i1 := read()
	if h0 != h1 || i0 != i1 {
		t.Fatal("project .git modified")
	}
}

func TestBinaryListed(t *testing.T) {
	proj := t.TempDir()
	tr := start(t, proj)
	if err := os.WriteFile(filepath.Join(proj, "b.bin"), []byte{0, 1, 2, 0, 3}, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := tr.Stats()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []FileStat{{"b.bin", 0, 0}}) {
		t.Fatalf("got %v", got)
	}
}

func TestFreshBaselinePerStart(t *testing.T) {
	proj, data := t.TempDir(), t.TempDir()
	tr1, err := Start(pj(proj), data)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(proj, "a.txt"), "a\n")
	tr2, err := Start(pj(proj), data)
	if err != nil {
		t.Fatal(err)
	}
	got, err := tr2.Stats()
	if err != nil || len(got) != 0 {
		t.Fatalf("stale baseline: %v %v", got, err)
	}
	if tr1.Baseline() == tr2.Baseline() {
		t.Fatal("baseline reused")
	}
}

func TestStatsConcurrent(t *testing.T) {
	proj := t.TempDir()
	write(t, filepath.Join(proj, "a.go"), "one\n")
	tr := start(t, proj)
	write(t, filepath.Join(proj, "a.go"), "one\ntwo\n")
	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := tr.Stats()
			if err == nil && len(got) != 1 {
				err = fmt.Errorf("got %v", got)
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
}

func TestIndexFileIsPerTracker(t *testing.T) {
	proj, data := t.TempDir(), t.TempDir()
	tr := startIn(t, proj, data)
	if !strings.Contains(tr.indexFile(), "-"+strconv.Itoa(os.Getpid())+"-") {
		t.Errorf("index file %q lacks the pid", tr.indexFile())
	}
	if other := startIn(t, proj, data); other.indexFile() == tr.indexFile() {
		t.Error("two trackers share an index file")
	}
}

func TestStartRefusesHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if _, err := Start(pj(home), t.TempDir()); !errors.Is(err, ErrTooLarge) {
		t.Errorf("home: err = %v, want ErrTooLarge", err)
	}
	if _, err := Start(pj("/"), t.TempDir()); !errors.Is(err, ErrTooLarge) {
		t.Errorf("/: err = %v, want ErrTooLarge", err)
	}
	sub := filepath.Join(home, "proj")
	write(t, filepath.Join(sub, "a"), "x")
	if _, err := Start(pj(sub), t.TempDir()); err != nil {
		t.Errorf("a project under home must work: %v", err)
	}
}

func TestStartBaselineTimeout(t *testing.T) {
	old := baselineTimeout
	baselineTimeout = time.Nanosecond
	defer func() { baselineTimeout = old }()
	if _, err := Start(pj(t.TempDir()), t.TempDir()); !errors.Is(err, ErrTooLarge) {
		t.Errorf("err = %v, want ErrTooLarge", err)
	}
}
