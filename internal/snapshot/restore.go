package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// checkPath says why p is not a path Restore may touch: it must be a clean,
// relative, slash-separated name inside the root, and never in a .git.
func checkPath(p string) error {
	switch {
	case p == "":
		return errors.New("empty path")
	case strings.ContainsRune(p, 0):
		return errors.New("path holds a NUL byte")
	case strings.HasPrefix(p, "/") || filepath.IsAbs(p) || filepath.VolumeName(p) != "":
		return errors.New("absolute path")
	case p == ".":
		return errors.New("not a file")
	case path.Clean(p) != p:
		return errors.New("path is not clean")
	}
	for _, e := range strings.Split(p, "/") {
		switch {
		case e == "..":
			return errors.New("path leaves the root")
		case strings.EqualFold(e, ".git"):
			return errors.New("path is inside a .git")
		}
	}
	return nil
}

// checkParents refuses p when a folder above it, inside root, is a link, or
// resolves outside root. With strict, a folder above that is not a folder
// (a file in the way) is refused too. root is already resolved.
func checkParents(root, p string, strict bool) error {
	cur := root
	parts := strings.Split(p, "/")
	for _, e := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, e)
		st, err := os.Lstat(cur)
		if os.IsNotExist(err) {
			return nil // git creates what is missing
		}
		if err != nil {
			return err
		}
		switch {
		case st.Mode()&os.ModeSymlink != 0:
			return fmt.Errorf("%s is a link", path.Dir(p))
		case !st.IsDir():
			if strict {
				return fmt.Errorf("%s is not a folder", cur[len(root)+1:])
			}
			return nil
		}
	}
	dir := filepath.Dir(filepath.Join(root, filepath.FromSlash(p)))
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		if rel, err := filepath.Rel(root, r); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return errors.New("folder resolves outside the project")
		}
	}
	return nil
}

var restoreSeq atomic.Int64

// Restore puts files back to the state they have in the given trees: path to
// the tree to restore it from. A file the tree has is written by git (modes,
// links and bytes as saved); a file it lacks is removed, and so are the
// folders left empty by that, up to the root. Every path is checked first and
// one bad path refuses the whole call. After that each path stands alone:
// the map holds the paths that failed, the error says how many. Ignored files
// are never touched.
func (t *Tracker) Restore(ctx context.Context, files map[string]string) (map[string]error, error) {
	if t.workTree == "" || t.gitDir == "" {
		return nil, errors.New("no snapshot repository")
	}
	bad := map[string]error{}
	for p, tree := range files {
		if err := checkPath(p); err != nil {
			bad[p] = err
		} else if !hashRE.MatchString(tree) {
			bad[p] = fmt.Errorf("not a tree hash: %q", tree)
		}
	}
	if len(bad) > 0 {
		return bad, fmt.Errorf("restore refused: %d bad path(s), nothing was changed", len(bad))
	}
	if len(files) == 0 {
		return nil, nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	unlock, err := t.lockFile()
	if err != nil {
		return nil, err
	}
	defer unlock()
	root, err := filepath.EvalSymlinks(t.workTree)
	if err != nil {
		return nil, err
	}
	errs := map[string]error{}
	var todo []string
	for p := range files {
		if err := checkParents(root, p, false); err != nil {
			errs[p] = err
		} else {
			todo = append(todo, p)
		}
	}
	sort.Strings(todo)

	// Ignored files are left alone, even when named.
	ignored, err := t.ignored(ctx, todo)
	if err != nil {
		return errs, fmt.Errorf("restore: %w", err)
	}
	todo = filterOut(todo, ignored)

	// What each tree has.
	has := map[string]map[string]string{} // tree -> path -> mode
	for _, tree := range uniqueTrees(files, todo) {
		m, err := t.listTree(ctx, tree)
		if err != nil {
			for _, p := range todo {
				if files[p] == tree {
					errs[p] = err
				}
			}
			continue
		}
		has[tree] = m
	}

	var removed []string
	byTree := map[string][]string{}
	for _, p := range todo {
		if errs[p] != nil {
			continue
		}
		if ctx.Err() != nil {
			errs[p] = ctx.Err()
			continue
		}
		mode, ok := has[files[p]][p]
		if !ok {
			if err := removeFile(root, p); err != nil {
				errs[p] = err
			} else {
				removed = append(removed, p)
			}
			continue
		}
		if mode == "160000" {
			errs[p] = errors.New("a nested repository cannot be restored")
			continue
		}
		byTree[files[p]] = append(byTree[files[p]], p)
	}
	// Folders the removals left empty (a file that became a folder is gone by
	// now, so the writes below find room).
	for _, p := range removed {
		pruneEmpty(root, p)
	}
	for _, tree := range sortedKeys(byTree) {
		t.checkout(ctx, root, tree, byTree[tree], errs)
	}
	if len(errs) > 0 {
		return errs, fmt.Errorf("restore: %d path(s) failed", len(errs))
	}
	return nil, nil
}

func uniqueTrees(files map[string]string, paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		if !seen[files[p]] {
			seen[files[p]] = true
			out = append(out, files[p])
		}
	}
	sort.Strings(out)
	return out
}

func sortedKeys(m map[string][]string) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func filterOut(paths []string, drop map[string]bool) []string {
	out := paths[:0:0]
	for _, p := range paths {
		if !drop[p] {
			out = append(out, p)
		}
	}
	return out
}

// ignored returns which of paths the project's ignore rules cover.
func (t *Tracker) ignored(ctx context.Context, paths []string) (map[string]bool, error) {
	out := map[string]bool{}
	if len(paths) == 0 {
		return out, nil
	}
	// "./" keeps a name that starts with ':' from being read as pathspec magic
	// (check-ignore cannot take --literal-pathspecs).
	in := make([]string, len(paths))
	for i, p := range paths {
		in[i] = "./" + p
	}
	stdout, _, err := t.run(ctx, []byte(strings.Join(in, "\x00")+"\x00"), t.index, "check-ignore", "--no-index", "-z", "--stdin")
	if err != nil && stdout == "" && !strings.Contains(err.Error(), "exit status 1") {
		return nil, err
	}
	for _, p := range strings.Split(stdout, "\x00") {
		if p != "" {
			out[strings.TrimPrefix(p, "./")] = true
		}
	}
	return out, nil
}

// runLiteral is run with every pathspec taken literally.
func (t *Tracker) runLiteral(ctx context.Context, stdin []byte, index string, args ...string) (string, string, error) {
	return t.run(ctx, stdin, index, append([]string{"--literal-pathspecs"}, args...)...)
}

// listTree returns the files of a tree with their modes.
func (t *Tracker) listTree(ctx context.Context, tree string) (map[string]string, error) {
	out, err := t.git(ctx, "ls-tree", "-r", "-z", "--full-tree", tree)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, rec := range strings.Split(out, "\x00") {
		i := strings.IndexByte(rec, '\t')
		if i < 0 {
			continue
		}
		f := strings.Fields(rec[:i])
		if len(f) >= 1 {
			m[rec[i+1:]] = f[0]
		}
	}
	return m, nil
}

// removeFile removes the file or link at p. A folder is left alone.
func removeFile(root, p string) error {
	if err := checkParents(root, p, true); err != nil {
		return err
	}
	full := filepath.Join(root, filepath.FromSlash(p))
	st, err := os.Lstat(full)
	switch {
	case os.IsNotExist(err):
		return nil
	case err != nil:
		return err
	case st.IsDir():
		return errors.New("is a folder, left alone")
	}
	return os.Remove(full)
}

// pruneEmpty removes the folders above p that are empty, up to but not
// including root. A folder that holds anything stays, and stops the climb.
func pruneEmpty(root, p string) {
	for d := path.Dir(p); d != "." && d != "/"; d = path.Dir(d) {
		if strings.EqualFold(path.Base(d), ".git") {
			return
		}
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(d))); err != nil {
			return
		}
	}
}

// checkout writes paths from tree through git: a private index holding the
// tree, and checkout-index for exactly these names (taken literally, from a
// NUL-separated list). A failing batch is retried path by path to tell which
// one failed.
func (t *Tracker) checkout(ctx context.Context, root, tree string, paths []string, errs map[string]error) {
	var ok []string
	for _, p := range paths {
		if err := checkParents(root, p, true); err != nil {
			errs[p] = err
			continue
		}
		if st, err := os.Lstat(filepath.Join(root, filepath.FromSlash(p))); err == nil && st.IsDir() {
			errs[p] = errors.New("is a folder, left alone")
			continue
		}
		ok = append(ok, p)
	}
	if len(ok) == 0 {
		return
	}
	idx := filepath.Join(t.gitDir, "springcode-restore-"+strconv.Itoa(os.Getpid())+"-"+strconv.FormatInt(restoreSeq.Add(1), 10))
	defer os.Remove(idx)
	defer os.Remove(idx + ".lock")
	if _, _, err := t.run(ctx, nil, idx, "read-tree", tree); err != nil {
		for _, p := range ok {
			errs[p] = err
		}
		return
	}
	write := func(ps []string) error {
		_, _, err := t.runLiteral(ctx, []byte(strings.Join(ps, "\x00")+"\x00"), idx, "checkout-index", "-f", "-z", "--stdin")
		return err
	}
	if write(ok) == nil {
		return
	}
	for _, p := range ok {
		if err := write([]string{p}); err != nil {
			errs[p] = err
		}
	}
}

// pruneAge is how long refs and unreferenced objects are kept.
const pruneAge = 30 * 24 * time.Hour

// pruneEvery is how often Prune does its work for one shadow repo.
const pruneEvery = 24 * time.Hour

// Prune deletes the refs older than 30 days, then the objects nothing keeps.
// It does its work at most once every 24 hours per shadow repo (a stamp file
// holds the time) and is bounded to 60 seconds.
func (t *Tracker) Prune(now time.Time) error {
	stamp := filepath.Join(t.gitDir, "springcode-prune")
	if b, err := os.ReadFile(stamp); err == nil {
		if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
			if d := now.Sub(time.Unix(n, 0)); d >= 0 && d < pruneEvery {
				return nil
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	t.mu.Lock()
	defer t.mu.Unlock()
	unlock, err := t.lockFile()
	if err != nil {
		return err
	}
	defer unlock()
	if err := os.WriteFile(stamp, []byte(strconv.FormatInt(now.Unix(), 10)), 0o644); err != nil {
		return err
	}
	out, err := t.git(ctx, "for-each-ref", "--format=%(refname)", "refs/springcode/")
	if err != nil {
		return err
	}
	var del strings.Builder
	for _, ref := range strings.Fields(out) {
		name := strings.TrimPrefix(ref, "refs/springcode/")
		num, _, _ := strings.Cut(name, "-")
		n, err := strconv.ParseInt(num, 10, 64)
		if err == nil && now.Sub(time.Unix(0, n)) > pruneAge {
			del.WriteString("delete " + ref + "\n")
		}
	}
	if del.Len() > 0 {
		if _, _, err := t.run(ctx, []byte(del.String()), t.index, "update-ref", "--stdin"); err != nil {
			return err
		}
	}
	_, err = t.git(ctx, "prune", "--expire=@"+strconv.FormatInt(now.Add(-pruneAge).Unix(), 10))
	return err
}
