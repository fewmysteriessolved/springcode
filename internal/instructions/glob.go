package instructions

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxMatches = 200    // distinct files one pattern may give
	maxVisits  = 20_000 // entries one pattern may look at
	maxAlts    = 256    // alternatives one pattern may expand to
)

// walker finds the files the patterns of one entry name. `**` spans
// folders but not .git and node_modules, and does not follow links to
// folders; `{a,b}` is either. It stops at maxMatches files or maxVisits
// entries, and when its context ends.
type walker struct {
	ctx context.Context
	ls  *lister
	// limit, when set, is a folder that nothing outside is visited from.
	limit string

	visits, matches     int
	cutFiles, cutVisits bool
	tooMany, escaped    bool
	found               []string
	have                map[string]bool // real paths of found
	scanned             map[string]bool // a folder and what is left to match there
}

func newWalker(ctx context.Context, ls *lister) *walker {
	return &walker{ctx: ctx, ls: ls, have: map[string]bool{}, scanned: map[string]bool{}}
}

func (w *walker) done() bool { return w.cutFiles || w.cutVisits || w.ctx.Err() != nil }

// glob adds the files below base that match pattern, a relative path with
// slashes. base is a literal folder: only pattern is a pattern.
func (w *walker) glob(base, pattern string) {
	alts, ok := expandBraces(pattern)
	if !ok {
		w.tooMany = true
		return
	}
	for _, p := range alts {
		w.walk(base, strings.Split(filepath.ToSlash(p), "/"))
	}
}

func (w *walker) walk(dir string, segs []string) {
	if w.done() || len(segs) == 0 {
		return
	}
	key := dir + "\x00" + strings.Join(segs, "/")
	if w.scanned[key] {
		return // an ancestor's search got here already
	}
	w.scanned[key] = true
	seg, rest := segs[0], segs[1:]
	switch {
	case seg == "" || seg == ".":
		w.walk(dir, rest)
	case seg == "..":
		up := filepath.Dir(dir)
		if w.limit != "" && !within(w.limit, up) {
			w.escaped = true
			return
		}
		w.walk(up, rest)
	case seg == "**":
		if len(rest) == 0 {
			rest = []string{"*"}
		}
		w.walk(dir, rest)
		for _, e := range w.entries(dir) {
			if e.IsDir() && e.Name() != ".git" && e.Name() != "node_modules" {
				w.walk(filepath.Join(dir, e.Name()), segs)
			}
		}
	case !strings.ContainsAny(seg, `*?[\`):
		// A name is the entry's own: on a disk that ignores case, notes.md
		// is not Notes.md.
		if w.visit() && w.ls.has(dir, seg) {
			w.next(filepath.Join(dir, seg), rest)
		}
	default:
		for _, e := range w.entries(dir) {
			if ok, err := path.Match(seg, e.Name()); err == nil && ok {
				w.next(filepath.Join(dir, e.Name()), rest)
			}
		}
	}
}

// next goes on below p, or takes it as a file at the end of the pattern.
func (w *walker) next(p string, rest []string) {
	st, err := os.Stat(p)
	switch {
	case err != nil || w.done():
	case len(rest) > 0:
		if st.IsDir() {
			w.walk(p, rest)
		}
	case st.Mode().IsRegular():
		real := realPath(p)
		if w.have[real] {
			return
		}
		if w.matches++; w.matches > maxMatches {
			w.cutFiles = true
			return
		}
		w.have[real] = true
		w.found = append(w.found, p)
	}
}

// visit counts one entry looked at, and reports whether to go on.
func (w *walker) visit() bool {
	if w.visits++; w.visits > maxVisits {
		w.cutVisits = true
	}
	return !w.done()
}

// entries are those of dir, sorted, each counted as visited.
func (w *walker) entries(dir string) []os.DirEntry {
	es, _ := os.ReadDir(dir)
	for i := range es {
		if !w.visit() {
			return es[:i]
		}
	}
	return es
}

// expandBraces expands {a,b} alternatives. It reports false when there
// would be more than maxAlts of them.
func expandBraces(p string) ([]string, bool) {
	out := []string{p}
	for {
		var next []string
		more := false
		for _, s := range out {
			i := strings.IndexByte(s, '{')
			if i < 0 {
				next = append(next, s)
				continue
			}
			j := strings.IndexByte(s[i:], '}')
			if j < 0 {
				next = append(next, s)
				continue
			}
			j += i
			more = true
			for _, alt := range strings.Split(s[i+1:j], ",") {
				next = append(next, s[:i]+alt+s[j+1:])
				if len(next) > maxAlts {
					return nil, false
				}
			}
		}
		if out = next; !more {
			return slices.Compact(out), true
		}
	}
}

// lister knows the names in folders, each listed once: the exact-name
// checks of one load would else list a huge folder again and again.
type lister struct {
	dirs  map[string]map[string]bool
	lists int
}

func newLister() *lister { return &lister{dirs: map[string]map[string]bool{}} }

// has reports whether dir has an entry named exactly name: on a disk that
// ignores case, agents.md is not AGENTS.md.
func (l *lister) has(dir, name string) bool {
	names, ok := l.dirs[dir]
	if !ok {
		l.lists++
		names = map[string]bool{}
		if d, err := os.Open(dir); err == nil {
			all, _ := d.Readdirnames(-1)
			d.Close()
			for _, n := range all {
				names[n] = true
			}
		}
		l.dirs[dir] = names
	}
	return names[name]
}
