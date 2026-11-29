// Package snapshot tracks which files changed during a session using a
// shadow git repository, leaving the project's own .git untouched.
package snapshot

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrTooLarge is returned by Start when the baseline cannot be taken in
// reasonable time: the project is $HOME or /, or git ran past baselineTimeout.
var ErrTooLarge = errors.New("project too large")

// baselineTimeout bounds every git command Start runs. Tests shorten it.
var baselineTimeout = 10 * time.Second

// FileStat is the added/removed line count for one changed file.
// Binary files report 0/0.
type FileStat struct {
	Path           string
	Added, Removed int
}

// Tracker diffs the working tree against a baseline commit held in a shadow repo.
type Tracker struct {
	mu       sync.Mutex // serialises Stats: they share one index file
	gitDir   string
	workTree string
	baseline string
}

// Start creates (or reuses) the shadow repo for projectDir under dataDir and
// commits the current state of the work tree as a fresh baseline.
func Start(projectDir, dataDir string) (*Tracker, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("git not found")
	}
	wt, err := filepath.Abs(projectDir)
	if err != nil {
		return nil, err
	}
	if isHugeRoot(wt) {
		return nil, ErrTooLarge
	}
	sum := sha1.Sum([]byte(wt))
	gd := filepath.Join(dataDir, "snapshot", hex.EncodeToString(sum[:])[:12])
	if err := os.MkdirAll(gd, 0o755); err != nil {
		return nil, err
	}
	t := &Tracker{gitDir: gd, workTree: wt}
	ctx, cancel := context.WithTimeout(context.Background(), baselineTimeout)
	defer cancel()
	git := func(args ...string) (string, error) {
		out, err := t.git(ctx, args...)
		if err != nil && ctx.Err() == context.DeadlineExceeded {
			return "", ErrTooLarge
		}
		return out, err
	}
	if _, err := os.Stat(filepath.Join(gd, "HEAD")); err != nil {
		if _, err := git("init", "-q"); err != nil {
			return nil, err
		}
	}
	// Never track the project's own repository.
	if err := os.MkdirAll(filepath.Join(gd, "info"), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(gd, "info", "exclude"), []byte(".git/\n"), 0o644); err != nil {
		return nil, err
	}
	// A new session must not inherit a stale index.
	if err := os.Remove(t.indexFile()); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	pruneOldIndexes(gd)
	if _, err := git("add", "-A"); err != nil {
		return nil, err
	}
	if _, err := git("commit", "-q", "--allow-empty", "--no-verify", "-m", "baseline"); err != nil {
		return nil, err
	}
	out, err := git("rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	t.baseline = strings.TrimSpace(out)
	return t, nil
}

// Baseline returns the baseline commit hash.
func (t *Tracker) Baseline() string { return t.baseline }

// Stats returns per-file line changes from the baseline to the current work
// tree, including untracked files, sorted by path.
func (t *Tracker) Stats() ([]FileStat, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	ctx := context.Background()
	if _, err := t.git(ctx, "add", "-A"); err != nil {
		return nil, err
	}
	out, err := t.git(ctx, "diff", "--cached", "--numstat", "--no-renames", "-z", t.baseline)
	if err != nil {
		return nil, err
	}
	stats := []FileStat{}
	for _, rec := range strings.Split(out, "\x00") {
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		a, _ := strconv.Atoi(parts[0]) // "-" (binary) -> 0
		r, _ := strconv.Atoi(parts[1])
		stats = append(stats, FileStat{Path: parts[2], Added: a, Removed: r})
	}
	sort.Slice(stats, func(i, j int) bool { return stats[i].Path < stats[j].Path })
	return stats, nil
}

// indexFile is per process, so two springcode processes in one project do
// not fight over one index lock.
func (t *Tracker) indexFile() string {
	return filepath.Join(t.gitDir, "springcode-index-"+strconv.Itoa(os.Getpid()))
}

// pruneOldIndexes removes index files left behind by processes that ended.
func pruneOldIndexes(gitDir string) {
	old, _ := filepath.Glob(filepath.Join(gitDir, "springcode-index-*"))
	for _, f := range old {
		if st, err := os.Stat(f); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
			os.Remove(f)
		}
	}
}

// isHugeRoot reports whether dir is the home directory or the filesystem
// root, where a whole-tree baseline would be unreasonable.
func isHugeRoot(dir string) bool {
	if dir == string(filepath.Separator) {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	a, b := dir, home
	if r, err := filepath.EvalSymlinks(a); err == nil {
		a = r
	}
	if r, err := filepath.EvalSymlinks(b); err == nil {
		b = r
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func (t *Tracker) git(ctx context.Context, args ...string) (string, error) {
	full := append([]string{
		"--git-dir", t.gitDir, "--work-tree", t.workTree,
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.autocrlf=false",
		"-c", "core.excludesFile=" + os.DevNull,
		"-c", "commit.gpgsign=false",
	}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Dir = t.workTree
	cmd.Env = append(os.Environ(),
		"GIT_INDEX_FILE="+t.indexFile(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_AUTHOR_NAME=springcode", "GIT_AUTHOR_EMAIL=springcode@localhost",
		"GIT_COMMITTER_NAME=springcode", "GIT_COMMITTER_EMAIL=springcode@localhost",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}
