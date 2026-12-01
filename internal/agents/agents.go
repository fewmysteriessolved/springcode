// Package agents loads agent definitions from opencode-style markdown files
// and from the `agents`/`agent` blocks of the config files.
package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

const (
	ModePrimary  = "primary"
	ModeSubagent = "subagent"
	ModeAll      = "all"

	DefaultSteps = 25
)

// Def is one agent definition. Disable never survives Load: a disabled agent
// is dropped.
type Def struct {
	Name, Description, Mode, Model, Prompt string
	Tools                                  map[string]bool
	Permission                             map[string]string
	Steps                                  int
	Temperature                            *float64
	Disable, Hidden                        bool
	// Source is the file the definition came from, or "config" for a block.
	Source string
}

// PermissionRules is d.Permission as rules sorted by key. Invalid effects
// are ignored; of two keys for one action the stricter applies.
// Temporary: it goes when definitions read rules in file order.
func (d Def) PermissionRules() []permission.Rule {
	keys := make([]string, 0, len(d.Permission))
	for k := range d.Permission {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	severity := map[string]int{permission.Allow: 1, permission.Ask: 2, permission.Deny: 3}
	var out []permission.Rule
	at := map[string]int{}
	for _, k := range keys {
		e := d.Permission[k]
		if severity[e] == 0 {
			continue
		}
		r := permission.Rule{Action: permission.NormalizeAction(k), Resource: "*", Effect: e}
		i, ok := at[r.Action]
		switch {
		case !ok:
			at[r.Action] = len(out)
			out = append(out, r)
		case severity[e] > severity[out[i].Effect]:
			out[i] = r
		}
	}
	return out
}

// IsPrimary reports whether the agent can run the main chat.
func (d Def) IsPrimary() bool { return d.Mode == ModePrimary || d.Mode == ModeAll }

// IsSub reports whether the agent can run as a sub-agent. The model picks
// sub-agents by description, so one without a description is not offered.
func (d Def) IsSub() bool {
	return (d.Mode == ModeSubagent || d.Mode == ModeAll) && d.Description != ""
}

// LoadOptions selects what Load reads. OpencodeGlobal and SpringGlobal are
// the global config directories; a path to a config file inside one (as
// internal/config takes) is accepted too. Source is the resolved config
// source ("both", "opencode" or "springcode"; empty means both). Blocks are
// the config files' agent blocks (agent name to agent object) in file order.
type LoadOptions struct {
	OpencodeGlobal, SpringGlobal, ProjectDir, Source string
	Blocks                                           []map[string]json.RawMessage
}

// Load reads the agents in precedence order, later winning by name:
// opencode global, springcode global, project .opencode/agents, then the
// config blocks. The result is sorted by name. Each skipped file or block
// entry gives one error, and never stops the rest.
func Load(opts LoadOptions) ([]Def, []error) {
	var dirs []string
	if opts.Source != "springcode" {
		dirs = append(dirs, configDir(opts.OpencodeGlobal))
	}
	if opts.Source != "opencode" {
		dirs = append(dirs, configDir(opts.SpringGlobal))
	}
	if opts.Source != "springcode" && opts.ProjectDir != "" {
		dirs = append(dirs, filepath.Join(opts.ProjectDir, ".opencode"))
	}

	var errs []error
	byName := map[string]Def{}
	apply := func(name string, d Def, disabled bool) {
		if disabled {
			delete(byName, name)
		} else {
			byName[name] = d
		}
	}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		dir = filepath.Join(dir, "agents")
		entries, err := os.ReadDir(dir)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("skipped agents/: %v", err))
			}
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			name := strings.TrimSuffix(e.Name(), ".md")
			d, disabled, err := loadFile(filepath.Join(dir, e.Name()), name)
			if err != nil {
				errs = append(errs, fmt.Errorf("skipped agents/%s: %v", e.Name(), err))
				continue
			}
			apply(name, d, disabled)
		}
	}
	for _, blk := range opts.Blocks {
		names := make([]string, 0, len(blk))
		for n := range blk {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, name := range names {
			d, disabled, err := build(name, blk[name], "", "", "config")
			if err != nil {
				errs = append(errs, fmt.Errorf("skipped agent %s in config: %v", name, err))
				continue
			}
			apply(name, d, disabled)
		}
	}

	defs := make([]Def, 0, len(byName))
	for _, d := range byName {
		defs = append(defs, d)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs, errs
}

// configDir turns a config file path into its directory.
func configDir(p string) string {
	if ext := filepath.Ext(p); ext == ".json" || ext == ".jsonc" {
		return filepath.Dir(p)
	}
	return p
}

// rawAgent is the shared shape of front matter and config blocks. Front
// matter is converted to JSON first, so both go through one decoder.
type rawAgent struct {
	Description string         `json:"description"`
	Mode        string         `json:"mode"`
	Model       string         `json:"model"`
	Prompt      string         `json:"prompt"`
	Tools       map[string]any `json:"tools"`
	Permission  map[string]any `json:"permission"`
	Steps       int            `json:"steps"`
	MaxSteps    int            `json:"maxSteps"` // opencode's older name
	Temperature *float64       `json:"temperature"`
	Disable     bool           `json:"disable"`
	Hidden      bool           `json:"hidden"`
}

func loadFile(path, name string) (Def, bool, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Def{}, false, err
	}
	front, body := splitFrontMatter(string(b))
	var meta map[string]any
	if strings.TrimSpace(front) != "" {
		if err := yaml.Unmarshal([]byte(front), &meta); err != nil {
			return Def{}, false, err
		}
	}
	if meta == nil {
		meta = map[string]any{}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return Def{}, false, err
	}
	return build(name, raw, strings.TrimSpace(body), filepath.Dir(path), path)
}

// splitFrontMatter separates a leading ---/--- YAML block from the body. A
// file without one is all body.
func splitFrontMatter(s string) (front, body string) {
	s = strings.TrimPrefix(s, "\ufeff")
	s = strings.ReplaceAll(s, "\r\n", "\n")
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

var fileRef = regexp.MustCompile(`\{file:([^}]*)\}`)

// build makes a Def from raw JSON. body, when not empty, is the markdown
// prompt and beats the prompt key. {file:path} in the prompt is relative to
// base, and absolute or ~/ paths work too; without a base it stays, as
// internal/config has expanded the blocks.
func build(name string, raw json.RawMessage, body, base, source string) (Def, bool, error) {
	var r rawAgent
	if err := json.Unmarshal(raw, &r); err != nil {
		return Def{}, false, err
	}
	if r.Disable {
		return Def{}, true, nil
	}
	d := Def{
		Name: name, Description: strings.TrimSpace(r.Description), Mode: r.Mode,
		Model: r.Model, Prompt: body, Steps: r.Steps, Temperature: r.Temperature,
		Hidden: r.Hidden, Source: source,
	}
	switch d.Mode {
	case "":
		d.Mode = ModeAll
	case ModePrimary, ModeSubagent, ModeAll:
	default:
		return Def{}, false, errors.New("mode must be primary, subagent or all")
	}
	if d.Steps <= 0 {
		d.Steps = r.MaxSteps
	}
	if d.Steps <= 0 {
		d.Steps = DefaultSteps
	}
	if d.Mode == ModeSubagent && d.Description == "" {
		return Def{}, false, errors.New("a sub-agent needs a description")
	}
	if d.Prompt == "" {
		d.Prompt = strings.TrimSpace(r.Prompt)
	}
	var ferr error
	d.Prompt = strings.TrimSpace(fileRef.ReplaceAllStringFunc(d.Prompt, func(m string) string {
		if base == "" {
			return m
		}
		p := fileRef.FindStringSubmatch(m)[1]
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(base, p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			ferr = err
			return ""
		}
		return strings.TrimSpace(string(b))
	}))
	if ferr != nil {
		return Def{}, false, ferr
	}
	for k, v := range r.Tools {
		if on, ok := v.(bool); ok {
			if d.Tools == nil {
				d.Tools = map[string]bool{}
			}
			d.Tools[k] = on
		}
	}
	for k, v := range r.Permission {
		if s, ok := v.(string); ok {
			if d.Permission == nil {
				d.Permission = map[string]string{}
			}
			d.Permission[k] = s
		}
	}
	return d, false, nil
}
