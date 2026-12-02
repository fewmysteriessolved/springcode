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
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/project"
)

// ErrTooLarge is returned by Start when the baseline cannot be taken in
// reasonable time: the project is $HOME or /, or git ran past baselineTimeout.
var ErrTooLarge = errors.New("project too large")

// ErrOff is returned by Take once snapshots were turned off for this tracker.
var ErrOff = errors.New("snapshots are off")

// baselineTimeout bounds every git command Start runs. Tests shorten it.
var baselineTimeout = 10 * time.Second

// takeTimeout bounds one Take. A Take that fails or runs past it turns
// snapshots off for the tracker.
var takeTimeout = 5 * time.Second

// FileStat is the added/removed line count for one changed file.
// Binary files report 0/0.
type FileStat struct {
	Path           string
	Added, Removed int
}

// Tracker diffs the working tree against a baseline commit held in a shadow
// repo, and keeps a tree per model step in it. The shadow repo has its own
// git directory and index; the project's own .git is never touched.
type Tracker struct {
	mu       sync.Mutex // serialises everything that uses the index file
	gitDir   string
	workTree string // the resolved root the repo covers
	dir      string // the resolved working directory, for DisplayPath
	index    string // this tracker's own index file
	baseline string

	seq      int64  // Takes made so far (guarded by mu)
	lastTree string // what the next Take is compared with
	off      error  // set when snapshots were turned off (guarded by noteMu)

	noteMu  sync.Mutex
	notify  func(string)
	pending []string
	nested  bool // the nested-repository note was given
}

var indexSeq atomic.Int64

// Start creates (or reuses) the shadow repo of the project's root under
// dataDir and commits the current state of the root as a fresh baseline.
// When the root is too large the working directory is used instead.
func Start(p project.Project, dataDir string) (*Tracker, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("git not found")
	}
	root := p.Root
	if root == "" {
		root = p.Dir
	}
	t, err := startAt(root, p.Dir, dataDir)
	if errors.Is(err, ErrTooLarge) && p.Dir != "" && resolve(p.Dir) != resolve(root) {
		t, err = startAt(p.Dir, p.Dir, dataDir)
	}
	return t, err
}

// resolve is dir made absolute with its links resolved, when it can be.
func resolve(dir string) string {
	if a, err := filepath.Abs(dir); err == nil {
		dir = a
	}
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	return filepath.Clean(dir)
}

func startAt(root, dir, dataDir string) (*Tracker, error) {
	wt := resolve(root)
	if isHugeRoot(wt) {
		return nil, ErrTooLarge
	}
	sum := sha1.Sum([]byte(wt))
	gd := filepath.Join(dataDir, "snapshot", hex.EncodeToString(sum[:])[:12])
	if err := os.MkdirAll(gd, 0o755); err != nil {
		return nil, err
	}
	gd = resolve(gd)
	t := &Tracker{gitDir: gd, workTree: wt, dir: resolve(dir)}
	t.index = filepath.Join(gd, "springcode-index-"+strconv.Itoa(os.Getpid())+"-"+strconv.FormatInt(indexSeq.Add(1), 10))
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
	if err := t.writeInfo(); err != nil {
		return nil, err
	}
	pruneOldIndexes(gd)
	if err := t.add(ctx); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return nil, ErrTooLarge
		}
		return nil, err
	}
	// The baseline is a root commit under its own ref; HEAD is not used.
	out, err := git("write-tree")
	if err != nil {
		return nil, err
	}
	tree := strings.TrimSpace(out)
	out, err = git("commit-tree", tree, "-m", "baseline")
	if err != nil {
		return nil, err
	}
	commit := strings.TrimSpace(out)
	if _, err := git("update-ref", fmt.Sprintf("refs/springcode/base/%d", time.Now().UnixNano()), commit); err != nil {
		return nil, err
	}
	t.baseline, t.lastTree = commit, tree
	return t, nil
}

// writeInfo writes the shadow repo's own exclude and attributes files. The
// project's .gitignore files still apply; the user's global ones are not read.
func (t *Tracker) writeInfo() error {
	info := filepath.Join(t.gitDir, "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		return err
	}
	// Never track a .git (the project's own, nested ones, link files) nor the
	// shadow repo itself when it lies inside the project.
	ex := ".git\n"
	if rel, err := filepath.Rel(t.workTree, t.gitDir); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		ex += "/" + escapePattern(filepath.ToSlash(rel)) + "/\n"
	}
	if err := os.WriteFile(filepath.Join(info, "exclude"), []byte(ex), 0o644); err != nil {
		return err
	}
	// The project's .gitattributes must not convert anything: a restored file
	// is the saved bytes.
	return os.WriteFile(filepath.Join(info, "attributes"), []byte("* -text -eol -ident -filter -working-tree-encoding\n"), 0o644)
}

// escapePattern makes p a literal exclude pattern.
func escapePattern(p string) string {
	var b strings.Builder
	for i, r := range p {
		switch {
		case r == '\\' || r == '*' || r == '?' || r == '[' || r == ' ' && i == len(p)-1:
			b.WriteByte('\\')
		case (r == '#' || r == '!') && i == 0:
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SetNotify sets where the tracker's notes go (snapshots turned off, a nested
// repository left out). Notes made before it was set are delivered at once.
func (t *Tracker) SetNotify(f func(string)) {
	t.noteMu.Lock()
	t.notify = f
	pend := t.pending
	t.pending = nil
	t.noteMu.Unlock()
	if f != nil {
		for _, n := range pend {
			f(n)
		}
	}
}

func (t *Tracker) note(s string) {
	t.noteMu.Lock()
	f := t.notify
	if f == nil {
		t.pending = append(t.pending, s)
	}
	t.noteMu.Unlock()
	if f != nil {
		f(s)
	}
}

// Baseline returns the baseline commit hash.
func (t *Tracker) Baseline() string { return t.baseline }

// Root is the folder the tracker covers: the paths of Changed and Restore
// are relative to it.
func (t *Tracker) Root() string { return t.workTree }

// DisplayPath is the root-relative slash path p as seen from the working
// directory: ../b/x for a sibling folder.
func (t *Tracker) DisplayPath(p string) string {
	if t.dir == "" || t.workTree == "" {
		return p
	}
	rel, err := filepath.Rel(t.dir, filepath.Join(t.workTree, filepath.FromSlash(p)))
	if err != nil {
		return p
	}
	return filepath.ToSlash(rel)
}

// Stats returns per-file line changes from the baseline to the current work
// tree, including untracked files, sorted by path.
func (t *Tracker) Stats() ([]FileStat, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	unlock, err := t.lockFile(context.Background())
	if err != nil {
		return nil, err
	}
	defer unlock()
	ctx := context.Background()
	if err := t.add(ctx); err != nil {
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

// add stages the whole work tree into the tracker's index. Nested git
// repositories, which git would add as links, are taken out again and left
// out of later runs.
func (t *Tracker) add(ctx context.Context) error {
	var stderr string
	for try := 0; ; try++ {
		var err error
		_, stderr, err = t.run(ctx, nil, t.index, "add", "-A")
		if err == nil {
			break
		}
		// A nested repository without a commit stops git add altogether.
		bare := noCommitRE.FindAllStringSubmatch(err.Error(), -1)
		if len(bare) == 0 || try >= 20 {
			return err
		}
		var links []string
		for _, m := range bare {
			links = append(links, m[1])
		}
		t.exclude(links)
		t.noteNested(links)
	}
	if !strings.Contains(stderr, "embedded git repository") {
		return nil
	}
	out, err := t.git(ctx, "ls-files", "-s", "-z")
	if err != nil {
		return err
	}
	var links []string
	for _, rec := range strings.Split(out, "\x00") {
		if strings.HasPrefix(rec, "160000 ") {
			if i := strings.IndexByte(rec, '\t'); i >= 0 {
				links = append(links, rec[i+1:])
			}
		}
	}
	if len(links) == 0 {
		return nil
	}
	if _, _, err := t.run(ctx, []byte(strings.Join(links, "\x00")+"\x00"), t.index, "update-index", "--force-remove", "-z", "--stdin"); err != nil {
		return err
	}
	t.exclude(links)
	t.noteNested(links)
	return nil
}

var noCommitRE = regexp.MustCompile(`error: '(.*)/' does not have a commit checked out`)

// exclude keeps the nested repositories out of the shadow repo from now on.
func (t *Tracker) exclude(links []string) {
	ex, err := os.OpenFile(filepath.Join(t.gitDir, "info", "exclude"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer ex.Close()
	for _, l := range links {
		if !strings.Contains(l, "\n") {
			fmt.Fprintf(ex, "/%s/\n", escapePattern(l))
		}
	}
}

func (t *Tracker) noteNested(links []string) {
	t.noteMu.Lock()
	done := t.nested
	t.nested = true
	t.noteMu.Unlock()
	if !done {
		t.note("nested git repositories are not snapshotted: " + strings.Join(links, ", "))
	}
}

var hashRE = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// Take saves the work tree as a tree object in the shadow repo, kept alive by
// a commit under refs/springcode/, and returns the tree's hash. A Take that
// fails or takes longer than five seconds turns snapshots off for this
// tracker (a note says so), unless ctx ended it.
func (t *Tracker) Take(ctx context.Context, label string) (string, error) {
	tree, _, _, err := t.TakeAt(ctx, label)
	return tree, err
}

// TakeAt is Take that also says when the tree was taken: a sequence number
// that grows with every successful Take of this tracker, and the time in
// Unix nanoseconds read as the Take got hold of the repo. Snapshot pairs
// record them to tell which of two overlapping pairs began first.
func (t *Tracker) TakeAt(ctx context.Context, label string) (tree string, seq, at int64, err error) {
	if err := t.offErr(); err != nil {
		return "", 0, 0, err
	}
	tctx, cancel := context.WithTimeout(ctx, takeTimeout)
	defer cancel()
	if err := t.lockMu(tctx); err != nil {
		return "", 0, 0, t.failed(ctx, tctx, err)
	}
	defer t.mu.Unlock()
	if err := t.offErr(); err != nil {
		return "", 0, 0, err
	}
	at = time.Now().UnixNano()
	tree, err = t.take(tctx, label)
	if err != nil {
		return "", 0, 0, t.failed(ctx, tctx, err)
	}
	t.seq++
	return tree, t.seq, at, nil
}

func (t *Tracker) offErr() error {
	t.noteMu.Lock()
	defer t.noteMu.Unlock()
	if t.off != nil {
		return fmt.Errorf("%w: %v", ErrOff, t.off)
	}
	return nil
}

var unreadableRE = regexp.MustCompile(`unable to index file '(.*)'`)

// failed turns snapshots off after a failed Take, unless the caller's own ctx
// ended it, and says why once. It returns err.
func (t *Tracker) failed(ctx, tctx context.Context, err error) error {
	if ctx.Err() != nil {
		return err
	}
	reason := oneLine(err.Error())
	if tctx.Err() == context.DeadlineExceeded {
		reason = "took longer than " + takeTimeout.String()
	} else if m := unreadableRE.FindStringSubmatch(err.Error()); m != nil {
		f := filepath.Clean(m[1])
		if filepath.IsAbs(f) {
			if r, e := filepath.Rel(t.workTree, f); e == nil {
				f = r
			}
		}
		reason = "cannot read " + strings.Map(func(r rune) rune {
			if r < ' ' || r == 0x7f {
				return '?'
			}
			return r
		}, filepath.ToSlash(f))
	}
	t.noteMu.Lock()
	t.off = errors.New(reason)
	t.noteMu.Unlock()
	t.note("snapshots turned off: " + reason)
	return err
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func (t *Tracker) take(ctx context.Context, label string) (string, error) {
	unlock, err := t.lockFile(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := t.add(ctx); err != nil {
		return "", err
	}
	out, err := t.git(ctx, "write-tree")
	if err != nil {
		return "", err
	}
	tree := strings.TrimSpace(out)
	if label == "undo" {
		// Persist before publishing Saved, including when the tree is unchanged.
		// Session-aware GC can reclaim these roots once recovery is complete.
		if _, e := t.git(ctx, "update-ref", "refs/springcode/recovery/"+tree, tree); e != nil {
			return "", e
		}
	}
	if tree == t.lastTree {
		return tree, nil // the previous commit already keeps it
	}
	args := []string{"commit-tree", tree, "-m", "springcode " + sanitizeLabel(label)}
	out, err = t.git(ctx, args...)
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(out)
	ref := fmt.Sprintf("refs/springcode/%d-%s", time.Now().UnixNano(), sanitizeLabel(label))
	if _, err := t.git(ctx, "update-ref", ref, commit); err != nil {
		return "", err
	}
	t.lastTree = tree
	return tree, nil
}

func sanitizeLabel(l string) string {
	var b strings.Builder
	for _, r := range l {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
		if b.Len() >= 40 {
			break
		}
	}
	if b.Len() == 0 {
		return "snap"
	}
	return b.String()
}

// Changed lists the files that differ between two trees taken with Take, as
// slash paths relative to the root, sorted and without duplicates.
func (t *Tracker) Changed(before, after string) ([]string, error) {
	if !hashRE.MatchString(before) || !hashRE.MatchString(after) {
		return nil, fmt.Errorf("not a tree hash: %q, %q", before, after)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	out, err := t.git(context.Background(), "diff", "--name-status", "-z", "--no-renames", "--no-ext-diff", before, after)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	f := strings.Split(out, "\x00")
	for i := 0; i+1 < len(f); i += 2 { // status, path
		seen[f[i+1]] = true
	}
	list := make([]string, 0, len(seen))
	for p := range seen {
		list = append(list, p)
	}
	sort.Strings(list)
	return list, nil
}

// pruneOldIndexes removes index files left behind by processes that ended.
func pruneOldIndexes(gitDir string) {
	for _, pat := range []string{"springcode-index-*", "springcode-restore-*"} {
		old, _ := filepath.Glob(filepath.Join(gitDir, pat))
		for _, f := range old {
			if st, err := os.Stat(f); err == nil && time.Since(st.ModTime()) > 24*time.Hour {
				os.Remove(f)
			}
		}
	}
}

// indexFile is this tracker's own index file: two trackers (two processes, or
// two sessions in one) on one project never share an index lock.
func (t *Tracker) indexFile() string { return t.index }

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

// git runs git with the tracker's index and returns stdout.
func (t *Tracker) git(ctx context.Context, args ...string) (string, error) {
	out, _, err := t.run(ctx, nil, t.index, args...)
	return out, err
}

// gitConfig is what every git call runs with: nothing of the user's or the
// system's configuration, hooks or global excludes applies.
var gitConfig = []string{
	"core.hooksPath=" + os.DevNull, "core.autocrlf=false", "core.safecrlf=false",
	"core.fileMode=true", "core.symlinks=true", "core.quotePath=false",
	"core.longpaths=true", "core.fsmonitor=false", "core.excludesFile=" + os.DevNull,
	"commit.gpgSign=false", "gc.auto=0", "maintenance.auto=false",
}

// run runs git with stdin and the given index file. It returns stdout and
// stderr; an exit status other than 0 is an error that carries stderr.
func (t *Tracker) run(ctx context.Context, stdin []byte, index string, args ...string) (string, string, error) {
	var full []string
	for _, c := range gitConfig {
		full = append(full, "-c", c)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.WaitDelay = 500 * time.Millisecond
	cmd.Dir = t.workTree
	env := make([]string, 0, len(os.Environ())+12)
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GIT_") { // none of the caller's git settings
			env = append(env, e)
		}
	}
	cmd.Env = append(env,
		"GIT_DIR="+t.gitDir, "GIT_WORK_TREE="+t.workTree, "GIT_INDEX_FILE="+index,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=springcode", "GIT_AUTHOR_EMAIL=springcode",
		"GIT_COMMITTER_NAME=springcode", "GIT_COMMITTER_EMAIL=springcode",
	)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), stderr.String(), fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), stderr.String(), nil
}
