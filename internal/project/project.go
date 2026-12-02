// Package project knows the folders the agent works in and how permission
// rules name the files there.
package project

import (
	"os"
	"path/filepath"
	"strings"
)

// Project is the working folder and the root of the git repository around it.
// Root is Dir without one.
type Project struct{ Dir, Root string }

// Find is the project of dir, an absolute path.
func Find(dir string) Project {
	p := Project{Dir: filepath.Clean(dir)}
	p.Root = p.Dir
	for _, d := range p.Up() {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			p.Root = d
			break
		}
	}
	return p
}

// Inside reports whether abs, by its name alone, is in Dir or Root. A root of
// / doesn't count: it would hold everything.
func (p Project) Inside(abs string) bool {
	return within(p.Dir, abs) || p.Root != string(filepath.Separator) && within(p.Root, abs)
}

func within(dir, abs string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, abs)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Resource is the name rules have for abs: relative to Dir inside the
// project, absolute outside it, with slashes.
func (p Project) Resource(abs string) string {
	if p.Inside(abs) {
		if rel, err := filepath.Rel(p.Dir, abs); err == nil {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(abs)
}

// Up is Dir and the folders above it, nearest first.
func (p Project) Up() []string {
	out := []string{p.Dir}
	for d := p.Dir; filepath.Dir(d) != d; {
		d = filepath.Dir(d)
		out = append(out, d)
	}
	return out
}
