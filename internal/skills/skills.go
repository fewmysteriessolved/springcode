// Package skills discovers SKILL.md folders and provides the `skill` tool.
package skills

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Skill is one discovered skill. Dir is its folder; Source says which root
// it came from.
type Skill struct {
	Name, Description, Dir, Source string
}

// DiscoverOptions selects what Discover reads. OpencodeGlobal and
// SpringGlobal are the global config directories (a path to a config file
// inside one is accepted too). Source is the resolved config source; empty
// means both. Claude turns the .claude folders on. Home is where
// ~/.claude/skills lives; empty skips it. Disabled lists skill names to drop.
type DiscoverOptions struct {
	OpencodeGlobal, SpringGlobal, ProjectDir, Source, Home string
	ExtraPaths                                             []string
	Claude                                                 bool
	Disabled                                               []string
}

// Discover reads skills in precedence order, later winning by name:
// opencode global, springcode global, ~/.claude, project .opencode, project
// .claude, then the extra paths. The result is sorted by name. A bad skill
// gives one error and never stops the rest.
func Discover(opts DiscoverOptions) ([]Skill, []error) {
	type root struct{ dir, source string }
	var roots []root
	add := func(dir, source string) {
		if dir != "" {
			roots = append(roots, root{dir, source})
		}
	}
	if opts.Source != "springcode" && opts.OpencodeGlobal != "" {
		add(filepath.Join(configDir(opts.OpencodeGlobal), "skills"), "opencode")
	}
	if opts.Source != "opencode" && opts.SpringGlobal != "" {
		add(filepath.Join(configDir(opts.SpringGlobal), "skills"), "springcode")
	}
	if opts.Claude && opts.Home != "" {
		add(filepath.Join(opts.Home, ".claude", "skills"), "claude")
	}
	if opts.ProjectDir != "" {
		if opts.Source != "springcode" {
			add(filepath.Join(opts.ProjectDir, ".opencode", "skills"), "project")
		}
		if opts.Claude {
			add(filepath.Join(opts.ProjectDir, ".claude", "skills"), "project-claude")
		}
	}
	for _, p := range opts.ExtraPaths {
		add(p, "config")
	}

	var errs []error
	byName := map[string]Skill{}
	for _, r := range roots {
		entries, err := os.ReadDir(r.dir)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("skipped skills %s: %v", r.dir, err))
			}
			continue
		}
		for _, e := range entries {
			dir := filepath.Join(r.dir, e.Name())
			if st, err := os.Stat(dir); err != nil || !st.IsDir() {
				continue
			}
			file := filepath.Join(dir, "SKILL.md")
			b, err := readLimited(file)
			if err != nil {
				if !errors.Is(err, fs.ErrNotExist) {
					errs = append(errs, fmt.Errorf("skipped skill %s: %v", file, err))
				}
				continue
			}
			s, _, err := parse(string(b))
			if err != nil {
				errs = append(errs, fmt.Errorf("skipped skill %s: %v", file, err))
				continue
			}
			s.Dir, s.Source = dir, r.source
			byName[s.Name] = s
		}
	}
	for _, n := range opts.Disabled {
		delete(byName, n)
	}
	list := make([]Skill, 0, len(byName))
	for _, s := range byName {
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, errs
}

const maxSkillBytes = 256 * 1024

var errTooLarge = errors.New("skill too large")

// readLimited reads a SKILL.md of at most maxSkillBytes.
func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSkillBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxSkillBytes {
		return nil, errTooLarge
	}
	return b, nil
}

func configDir(p string) string {
	if ext := filepath.Ext(p); ext == ".json" || ext == ".jsonc" {
		return filepath.Dir(p)
	}
	return p
}

// parse reads a SKILL.md: front matter name and description (both
// required) and the markdown body.
func parse(text string) (Skill, string, error) {
	front, body := splitFrontMatter(text)
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(front), &meta); err != nil {
		return Skill{}, "", err
	}
	s := Skill{Name: strings.TrimSpace(meta.Name), Description: strings.TrimSpace(meta.Description)}
	switch {
	case s.Name == "":
		return s, "", errors.New("missing name")
	case s.Description == "":
		return s, "", errors.New("missing description")
	case s.Name == "." || s.Name == ".." || strings.ContainsAny(s.Name, " \t\r\n/\\"):
		return s, "", fmt.Errorf("invalid name %q", s.Name)
	}
	return s, strings.TrimSpace(body), nil
}

func splitFrontMatter(s string) (front, body string) {
	s = strings.ReplaceAll(strings.TrimPrefix(s, "\ufeff"), "\r\n", "\n")
	rest, ok := strings.CutPrefix(s, "---\n")
	if !ok {
		return "", s
	}
	if front, body, ok := strings.Cut(rest, "\n---\n"); ok {
		return front, body
	}
	if front, ok := strings.CutSuffix(rest, "\n---"); ok {
		return front, ""
	}
	return "", s
}
