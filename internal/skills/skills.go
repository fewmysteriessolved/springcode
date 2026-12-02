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

	"github.com/fewmysteriessolved/springcode/internal/frontmatter"
	"github.com/fewmysteriessolved/springcode/internal/permission"
)

// Skill is one discovered skill. Dir is its folder; Source says which root
// it came from.
type Skill struct {
	Name, Description, Dir, Source string
}

// DiscoverOptions selects what Discover reads. OpencodeGlobal and
// SpringGlobal are the global config directories (a path to a config file
// inside one is accepted too). Disabled lists skill names to drop.
type DiscoverOptions struct {
	OpencodeGlobal, SpringGlobal string
	// ProjectDirs are the folders whose .opencode and .springcode count,
	// farthest first.
	ProjectDirs []string
	// Source is skills.source: "both" (or ""), "opencode" or "springcode".
	Source     string
	ExtraPaths []string
	Disabled   []string
}

// Discover reads skills in precedence order, later winning by name:
// opencode global, opencode project (.opencode/skills), springcode global,
// springcode project (.springcode/skills), then the extra paths; of the
// project's folders the nearest wins. Source
// picks the opencode folders, the springcode folders or both; other tools'
// folders (such as .claude) are never read. The result is sorted by name. A
// bad skill gives one error and never stops the rest.
func Discover(opts DiscoverOptions) ([]Skill, []error) {
	type root struct{ dir, source string }
	var roots []root
	add := func(dir, source string) {
		if dir != "" {
			roots = append(roots, root{dir, source})
		}
	}
	useOpencode := opts.Source != "springcode"
	useSpring := opts.Source != "opencode"
	if useOpencode {
		if opts.OpencodeGlobal != "" {
			add(filepath.Join(configDir(opts.OpencodeGlobal), "skills"), "opencode")
		}
		for _, dir := range opts.ProjectDirs {
			add(filepath.Join(dir, ".opencode", "skills"), "opencode-project")
		}
	}
	if useSpring {
		if opts.SpringGlobal != "" {
			add(filepath.Join(configDir(opts.SpringGlobal), "skills"), "springcode")
		}
		for _, dir := range opts.ProjectDirs {
			add(filepath.Join(dir, ".springcode", "skills"), "springcode-project")
		}
	}
	for _, p := range opts.ExtraPaths {
		add(p, "config")
	}

	var errs []error
	byName := map[string]Skill{}
	for _, r := range roots {
		if _, err := os.ReadDir(r.dir); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("skipped skills %s: %v", permission.Clean(r.dir), permission.Clean(err.Error())))
			}
			continue
		}
		seen := map[string]bool{}
		scan(r.dir, 1, seen, func(dir string) bool {
			file := filepath.Join(dir, "SKILL.md")
			b, err := readLimited(file)
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return false
				}
				errs = append(errs, fmt.Errorf("skipped skill %s: %v", permission.Clean(file), permission.Clean(err.Error())))
				return true // a broken skill folder is still a skill folder
			}
			s, _, err := parse(string(b))
			if err != nil {
				errs = append(errs, fmt.Errorf("skipped skill %s: %v", permission.Clean(file), permission.Clean(err.Error())))
				return true
			}
			s.Dir, s.Source = dir, r.source
			byName[s.Name] = s
			return true
		})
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

// maxScanDepth is how many folder levels below a skills root are searched
// for SKILL.md. The Claude app syncs skills to
// ~/.claude/skills/synced/<bucket>/<name>/, which is depth 3.
const maxScanDepth = 4

// scan visits the sub-folders of dir down to maxScanDepth, in name order.
// visit reports whether a folder is a skill; a skill's own sub-folders are
// its resources, so the scan doesn't descend into it. Hidden folders and
// node_modules are skipped, and symlinked folders are followed once
// (seen holds resolved paths, which also breaks symlink loops).
func scan(dir string, depth int, seen map[string]bool, visit func(string) bool) {
	if depth > maxScanDepth {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		sub := filepath.Join(dir, name)
		if st, err := os.Stat(sub); err != nil || !st.IsDir() {
			continue
		}
		real, err := filepath.EvalSymlinks(sub)
		if err != nil || seen[real] {
			continue
		}
		seen[real] = true
		if !visit(sub) {
			scan(sub, depth+1, seen, visit)
		}
	}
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
	fm := frontmatter.Split(text)
	front, body := fm.Front, fm.Body
	if fm.Unclosed {
		front, body = "", text
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := yaml.Unmarshal([]byte(front), &meta); err != nil {
		meta.Name, meta.Description = "", ""
		if err2 := yaml.Unmarshal([]byte(frontmatter.Sanitize(front)), &meta); err2 != nil {
			return Skill{}, "", err
		}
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
