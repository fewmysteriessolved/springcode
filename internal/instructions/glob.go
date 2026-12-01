package instructions

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxMatches = 200    // files one pattern may give
	maxVisits  = 20_000 // entries one pattern may look at
)

// walker finds the files an absolute pattern names. `**` spans folders but
// not .git and node_modules, and does not follow links to folders; `{a,b}`
// is either. It stops at maxMatches files or maxVisits entries.
type walker struct {
	visits, matches     int
	cutFiles, cutVisits bool
	found               []string
}

func (w *walker) done() bool { return w.cutFiles || w.cutVisits }

// glob is the files that match pattern, an absolute path with slashes of
// the system, in no order.
func (w *walker) glob(pattern string) []string {
	w.found = nil
	for _, p := range expandBraces(pattern) {
		vol := filepath.VolumeName(p)
		rest := strings.TrimPrefix(p[len(vol):], string(filepath.Separator))
		w.walk(vol+string(filepath.Separator), strings.Split(filepath.ToSlash(rest), "/"))
	}
	return w.found
}

func (w *walker) walk(dir string, segs []string) {
	if w.done() || len(segs) == 0 {
		return
	}
	seg, rest := segs[0], segs[1:]
	switch {
	case seg == "" || seg == ".":
		w.walk(dir, rest)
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
		if w.visit() {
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
		if w.matches++; w.matches > maxMatches {
			w.cutFiles = true
			return
		}
		w.found = append(w.found, p)
	}
}

// visit counts one entry looked at, and reports whether to go on.
func (w *walker) visit() bool {
	if w.visits++; w.visits > maxVisits {
		w.cutVisits = true
	}
	return !w.cutVisits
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

// expandBraces expands {a,b} alternatives, recursively for several groups.
func expandBraces(p string) []string {
	i := strings.IndexByte(p, '{')
	if i < 0 {
		return []string{p}
	}
	j := strings.IndexByte(p[i:], '}')
	if j < 0 {
		return []string{p}
	}
	j += i
	var out []string
	for _, alt := range strings.Split(p[i+1:j], ",") {
		out = append(out, expandBraces(p[:i]+alt+p[j+1:])...)
	}
	return slices.Compact(out)
}
