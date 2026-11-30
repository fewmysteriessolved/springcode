package skills

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/prompts"
)

type skillTool struct {
	list   []Skill
	byName map[string]Skill
}

// NewTool returns the `skill` tool for the given skills. Its description
// lists them sorted by name, so it is the same on every call.
func NewTool(list []Skill) tool.Tool {
	t := &skillTool{list: append([]Skill(nil), list...), byName: map[string]Skill{}}
	sort.Slice(t.list, func(i, j int) bool { return t.list[i].Name < t.list[j].Name })
	for _, s := range t.list {
		t.byName[s.Name] = s
	}
	return t
}

func (*skillTool) Name() string   { return "skill" }
func (*skillTool) Source() string { return "skills" }
func (*skillTool) ReadOnly()      {} // plan mode lets it run without asking

func (t *skillTool) Def() provider.ToolDef {
	desc := strings.TrimRight(prompts.Tool("skill"), "\n")
	for _, s := range t.list {
		desc += "\n- " + s.Name + ": " + oneLine(s.Description)
	}
	return provider.ToolDef{Name: "skill", Description: desc, Schema: json.RawMessage(prompts.Schema("skill"))}
}

func (*skillTool) Requests(_ tool.Context, args json.RawMessage) ([]permission.Request, error) {
	var a struct{ Name string }
	if err := json.Unmarshal(args, &a); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	return []permission.Request{{Action: "skill", Resources: []string{cmp.Or(a.Name, "*")}}}, nil
}

func (t *skillTool) Run(_ tool.Context, args json.RawMessage) (tool.Result, error) {
	var a struct{ Name string }
	if err := json.Unmarshal(args, &a); err != nil {
		return tool.Result{}, fmt.Errorf("invalid arguments: %w", err)
	}
	s, ok := t.byName[a.Name]
	if !ok {
		names := make([]string, len(t.list))
		for i, s := range t.list {
			names[i] = s.Name
		}
		return tool.Result{}, fmt.Errorf("unknown skill %q; available: %s", a.Name, strings.Join(names, ", "))
	}
	b, err := readLimited(filepath.Join(s.Dir, "SKILL.md"))
	if err != nil {
		return tool.Result{}, err
	}
	_, body, err := parse(string(b))
	if err != nil {
		return tool.Result{}, err
	}
	out := tool.Cap(body)
	if files := resourceFiles(s.Dir); len(files) > 0 {
		if len(files) > maxListedFiles {
			more := len(files) - maxListedFiles
			files = append(files[:maxListedFiles], fmt.Sprintf("… %d more", more))
		}
		out += "\n\nfiles (relative to " + s.Dir + "):\n" + strings.Join(files, "\n")
	}
	return tool.Result{Output: out, Title: "skill " + s.Name}, nil
}

const (
	maxListedFiles = 50
	maxDescRunes   = 200
)

// oneLine folds s onto one line and caps it at maxDescRunes runes.
func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > maxDescRunes {
		return string(r[:maxDescRunes-1]) + "…"
	}
	return s
}

// resourceFiles lists the files in dir other than SKILL.md, as sorted
// relative paths.
func resourceFiles(dir string) []string {
	var files []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err == nil && rel != "SKILL.md" {
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	return files
}
