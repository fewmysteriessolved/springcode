// Package snapshot tracks which files changed during a session using a
// shadow git repository, leaving the project's own .git untouched.
package snapshot

import (
	"bytes"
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
)

// FileStat is the added/removed line count for one changed file.
// Binary files report 0/0.
type FileStat struct {
	Path           string
	Added, Removed int
}

// Tracker diffs the working tree against a baseline commit held in a shadow repo.
type Tracker struct {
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
	sum := sha1.Sum([]byte(wt))
	gd := filepath.Join(dataDir, "snapshot", hex.EncodeToString(sum[:])[:12])
	if err := os.MkdirAll(gd, 0o755); err != nil {
		return nil, err
	}
	t := &Tracker{gitDir: gd, workTree: wt}
	if _, err := os.Stat(filepath.Join(gd, "HEAD")); err != nil {
		if _, err := t.git("init", "-q"); err != nil {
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
	if _, err := t.git("add", "-A"); err != nil {
		return nil, err
	}
	if _, err := t.git("commit", "-q", "--allow-empty", "--no-verify", "-m", "baseline"); err != nil {
		return nil, err
	}
	out, err := t.git("rev-parse", "HEAD")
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
	if _, err := t.git("add", "-A"); err != nil {
		return nil, err
	}
	out, err := t.git("diff", "--cached", "--numstat", "--no-renames", "-z", t.baseline)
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

func (t *Tracker) indexFile() string { return filepath.Join(t.gitDir, "springcode-index") }

func (t *Tracker) git(args ...string) (string, error) {
	full := append([]string{
		"--git-dir", t.gitDir, "--work-tree", t.workTree,
		"-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.autocrlf=false",
		"-c", "core.excludesFile=" + os.DevNull,
		"-c", "commit.gpgsign=false",
	}, args...)
	cmd := exec.Command("git", full...)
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
