// Package agents loads agent definitions from opencode-style markdown files
// and from the `agent`/`agents` blocks of the config files, and merges the
// definitions of one agent.
package agents

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/frontmatter"
	"github.com/fewmysteriessolved/springcode/internal/permission"
)

const (
	ModePrimary  = "primary"
	ModeSubagent = "subagent"
	ModeAll      = "all"

	// DefaultSteps is the tool rounds of an agent that sets no steps. BUILD
	// and PLAN have no limit then.
	DefaultSteps = 25
)

// Def is one agent, its definitions merged.
type Def struct {
	Name, Description, Mode, Prompt string
	// Model is provider/model; Variant is the variant that came with it.
	Model, Variant string
	// ModelWritten is Model as written when a {file:} or {env:} reference
	// made it, which messages name instead of the value.
	ModelWritten string
	// Tools says which tools the agent is offered; a tool not named is.
	Tools map[string]bool
	// Rules are the agent's permission rules, those of the earlier
	// definitions first.
	Rules       []permission.Rule
	Steps       int // 0: no limit
	Temperature *float64
	Hidden      bool
	// Source is the file of the last definition.
	Source string
}

// ModelError is err, an error about the agent's model, without the value of
// a reference: the model is named as written.
func (d Def) ModelError(err error) error {
	if err == nil || d.ModelWritten == "" {
		return err
	}
	return fmt.Errorf("agent %s: the model %s is not configured or not supported", permission.Clean(d.Name), permission.Clean(d.ModelWritten))
}

// IsBuiltin reports whether the agent is BUILD or PLAN (opencode's names for
// them, in any case): their settings apply to the two modes, and they are
// never offered as primary or sub-agents.
func (d Def) IsBuiltin() bool { return IsBuiltin(d.Name) }

// IsBuiltin reports whether name is build or plan, in any case.
func IsBuiltin(name string) bool {
	return strings.EqualFold(name, "build") || strings.EqualFold(name, "plan")
}

// IsPrimary reports whether the agent can run the main chat.
func (d Def) IsPrimary() bool {
	return !d.IsBuiltin() && (d.Mode == ModePrimary || d.Mode == ModeAll)
}

// IsSub reports whether the agent can run as a sub-agent. The model picks
// sub-agents by description, so one without a description is not offered.
func (d Def) IsSub() bool {
	return !d.IsBuiltin() && (d.Mode == ModeSubagent || d.Mode == ModeAll) && d.Description != ""
}

// LoadOptions selects what Load reads. OpencodeGlobal and SpringGlobal are
// the global config directories; a path to a config file inside one (as
// internal/config takes) is accepted too. ProjectDirs are the project's
// folders, the farthest first: each one's .opencode folder is read. Source
// is the resolved config source ("both", "opencode" or "springcode"; empty
// means both). Blocks are the config files' agent blocks in file order.
type LoadOptions struct {
	OpencodeGlobal, SpringGlobal, Source string
	ProjectDirs                          []string
	// ProjectRoot is the project's root: links in the project's folders are
	// followed only to targets inside it; for a folder above it, only to
	// targets inside that folder. Empty means the nearest of ProjectDirs.
	ProjectRoot string
	Blocks      []config.AgentBlock
}

// Load reads the agents in order: the opencode global folder, the
// springcode one, the .opencode folder of each project folder, then the
// config blocks. The definitions of one name merge, as opencode does: a
// field that is set replaces, rules are appended, tools merge key by key,
// and disable (or disabled: true) drops what came before. The result is
// sorted by name.
//
// Each skipped file or field gives one error. A *permission.RuleError is
// meant to stop startup; the others are notes.
func Load(opts LoadOptions) ([]Def, []error) {
	type folder struct{ dir, limit string }
	var dirs []folder
	if opts.Source != "springcode" {
		dirs = append(dirs, folder{dir: configDir(opts.OpencodeGlobal)})
	}
	if opts.Source != "opencode" {
		dirs = append(dirs, folder{dir: configDir(opts.SpringGlobal)})
	}
	l := &loader{agents: map[string]*Def{}, seen: map[string]bool{}}
	root := opts.ProjectRoot
	if root == "" && len(opts.ProjectDirs) > 0 {
		root = opts.ProjectDirs[len(opts.ProjectDirs)-1]
	}
	if root != "" {
		if real, err := filepath.EvalSymlinks(root); err == nil {
			root = real
		}
	}
	if opts.Source != "springcode" {
		for _, p := range opts.ProjectDirs {
			// Links in the project's folders stay in the project; in a
			// folder above it they stay in that folder.
			limit := realPath(p)
			if root != "" && within(root, limit) {
				limit = root
			}
			dirs = append(dirs, folder{dir: filepath.Join(p, ".opencode"), limit: limit})
		}
	}
	for _, f := range dirs {
		if f.dir == "" {
			continue
		}
		l.limit = f.limit
		l.scan(f.dir)
	}
	for _, b := range opts.Blocks {
		for _, e := range b.Agents {
			l.block(b, e)
		}
	}
	return l.finish()
}

// realPath is p with its links resolved, p itself when that fails.
func realPath(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return p
}

// within reports whether path is dir or below it.
func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// configDir turns a config file path into its directory.
func configDir(p string) string {
	if ext := filepath.Ext(p); ext == ".json" || ext == ".jsonc" {
		return filepath.Dir(p)
	}
	return p
}

// loader is the definitions read so far.
type loader struct {
	agents map[string]*Def // by name
	seen   map[string]bool // the real folders read
	errs   []error
	// limit is the real folder links must stay in, for a project's folder;
	// "" for a global one. entries counts what the current root has read.
	limit   string
	entries int
}

// note adds a note. Text from a file can't change the terminal.
func (l *loader) note(format string, args ...any) {
	l.errs = append(l.errs, errors.New(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, fmt.Sprintf(format, args...))))
}

// scan reads the agent/ and agents/ folders of base, every folder below,
// and the mode/ and modes/ folders, only their own files, whose agents are
// primary. The order is agent, agents, mode, modes, as opencode reads them:
// a mode wins over an agent of the same name. Symbolic links are followed,
// each real folder once, so a mode folder that is an agents folder is read as
// agents.
func (l *loader) scan(base string) {
	if l.linkOutside(base) {
		l.note("skipped %s: a link to outside %s", filepath.Base(base), l.limit)
		return
	}
	for _, sub := range []string{"agent", "agents", "mode", "modes"} {
		root := filepath.Join(base, sub)
		l.entries = 0
		l.walk(base, root, root, sub == "mode" || sub == "modes", 0)
	}
}

const (
	maxDepth   = 8
	maxEntries = 2000
)

// linkOutside reports whether path is a link in a project folder whose
// target is not inside the folder links must stay in.
func (l *loader) linkOutside(path string) bool {
	if l.limit == "" {
		return false
	}
	if st, err := os.Lstat(path); err != nil || st.Mode()&fs.ModeSymlink == 0 {
		return false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false // walk reports it
	}
	return !within(l.limit, real)
}

// walk reads the agent files of dir, a folder at or below root, and those
// of the folders in it, down to depth maxDepth and maxEntries entries per
// root.
func (l *loader) walk(base, root, dir string, modes bool, depth int) {
	if l.linkOutside(dir) {
		l.note("skipped %s: a link to outside %s", relTo(base, dir), l.limit)
		return
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) || dir != root {
			l.note("skipped %s: %v", relTo(base, dir), err)
		}
		return
	}
	if l.seen[real] {
		return
	}
	l.seen[real] = true
	entries, err := os.ReadDir(dir)
	if err != nil {
		l.note("skipped %s: %v", relTo(base, dir), err)
		return
	}
	for _, e := range entries {
		if l.entries++; l.entries > maxEntries {
			if l.entries == maxEntries+1 {
				l.note("skipped the rest of %s: more than %d entries", relTo(base, root), maxEntries)
			}
			return
		}
		path := filepath.Join(dir, e.Name())
		if l.linkOutside(path) {
			l.note("skipped %s: a link to outside %s", relTo(base, path), l.limit)
			continue
		}
		st, err := os.Stat(path) // through a link
		switch {
		case err != nil:
			l.note("skipped %s: %v", relTo(base, path), err)
		case st.IsDir():
			switch {
			case modes:
			case depth >= maxDepth:
				l.note("skipped %s: deeper than %d folders", relTo(base, path), maxDepth)
			default:
				l.walk(base, root, path, false, depth+1)
			}
		case st.Mode().IsRegular() && strings.HasSuffix(e.Name(), ".md"):
			rel, _ := filepath.Rel(root, path)
			l.file(path, relTo(base, path), strings.TrimSuffix(filepath.ToSlash(rel), ".md"), modes)
		}
	}
}

func relTo(base, path string) string {
	if rel, err := filepath.Rel(base, path); err == nil {
		return filepath.ToSlash(rel)
	}
	return path
}

// file reads one markdown agent file. shown is its path as notes name it.
func (l *loader) file(path, shown, name string, primary bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		l.note("skipped %s: %v", shown, err)
		return
	}
	fm := frontmatter.Split(string(b))
	front, body := fm.Front, fm.Body
	if fm.Unclosed {
		if key, line := frontmatter.RuleKey(front); key != "" {
			l.errs = append(l.errs, &permission.RuleError{File: path, Line: line + 1 + fm.Lead, Key: key, Msg: "the front matter is not closed with ---"})
			return
		}
		l.note("skipped %s: the front matter is not closed with ---", shown)
		return
	}
	raw, err := frontJSON(front)
	var fe *frontError
	if err != nil && !errors.As(err, &fe) {
		// Other tools accept an unquoted colon in a value; so does opencode.
		if r2, err2 := frontJSON(frontmatter.Sanitize(front)); err2 == nil {
			raw, err = r2, nil
		}
	}
	if err != nil {
		switch {
		case errors.As(err, &fe) && slices.Contains([]string{"tools", "permission", "permissions"}, fe.key):
			l.errs = append(l.errs, &permission.RuleError{File: path, Line: fe.line + 1 + fm.Lead, Key: fe.key, Msg: fe.msg})
			return
		case !errors.As(err, &fe):
			if key, line := frontmatter.RuleKey(front); key != "" {
				l.errs = append(l.errs, &permission.RuleError{File: path, Line: line + 1 + fm.Lead, Key: key, Msg: "the front matter is not valid YAML"})
				return
			}
		}
		l.note("skipped %s: %v", shown, err)
		return
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(raw, &members) == nil {
		var n string
		switch nm := members["name"]; {
		case json.Unmarshal(nm, &n) == nil && n != "":
			name = n
		case len(nm) > 0 && string(nm) != "null" && kindOf(nm) != "a string":
			l.note("%s: agent %s: skipped name: must be a string, not %s", path, name, kindOf(nm))
		}
	}
	if name == "" || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		l.note("skipped %s: the name %q can't be typed after @ (no spaces)", shown, name)
		return
	}
	// The line the front matter starts at: after the opening ---.
	ly, ok := l.parse(source{file: path, shown: shown, name: name, line: 2 + fm.Lead, literal: true, primary: primary, body: strings.TrimSpace(body)}, raw)
	if ok {
		l.merge(name, ly)
	}
}

// block reads one agent of a config block.
func (l *loader) block(b config.AgentBlock, e config.AgentEntry) {
	if strings.ContainsFunc(e.Name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) || e.Name == "" {
		l.note("%s: skipped agent %q: the name can't be typed after @ (no spaces)", b.File, e.Name)
		return
	}
	ly, ok := l.parse(source{file: b.File, name: e.Name, key: b.Key + "." + e.Name, line: e.Line, primary: b.Key == "mode"}, e.Raw)
	if ok {
		l.merge(e.Name, ly)
	}
}

// merge adds a definition to the agent name.
func (l *loader) merge(name string, ly layer) {
	if IsBuiltin(name) {
		name = strings.ToLower(name)
	}
	if ly.disabled {
		delete(l.agents, name)
		return
	}
	d := l.agents[name]
	if d == nil {
		d = &Def{Name: name}
		l.agents[name] = d
	}
	if ly.description != nil {
		d.Description = *ly.description
	}
	if ly.mode != nil {
		d.Mode = *ly.mode
	}
	if ly.prompt != nil {
		d.Prompt = *ly.prompt
	}
	if ly.model != nil {
		d.Model, d.Variant, d.ModelWritten = ly.model.ref, ly.model.variant, ly.model.written
	}
	if ly.steps != nil {
		d.Steps = *ly.steps
	}
	if ly.temperature != nil {
		d.Temperature = ly.temperature
	}
	if ly.hidden != nil {
		d.Hidden = *ly.hidden
	}
	// A later spelling of a tool (shell for bash) replaces the earlier one.
	for k := range d.Tools {
		if _, same := ly.tools[k]; same || strings.ContainsAny(k, "*?[") {
			continue
		}
		for lk := range ly.tools {
			if !strings.ContainsAny(lk, "*?[") && permission.NormalizeAction(lk) == permission.NormalizeAction(k) {
				delete(d.Tools, k)
				break
			}
		}
	}
	for k, on := range ly.tools {
		if d.Tools == nil {
			d.Tools = map[string]bool{}
		}
		d.Tools[k] = on
	}
	d.Rules = append(d.Rules, ly.rules...)
	d.Source = ly.file
}

// finish checks the merged agents.
func (l *loader) finish() ([]Def, []error) {
	var defs []Def
	for _, d := range l.agents {
		d.Prompt = strings.TrimSpace(d.Prompt)
		d.Description = strings.TrimSpace(d.Description)
		switch {
		case d.IsBuiltin():
			d.Mode, d.Hidden = ModePrimary, false
		default:
			if d.Mode == "" {
				d.Mode = ModeAll
			}
			if d.Steps <= 0 {
				d.Steps = DefaultSteps
			}
			if d.Mode == ModeSubagent && d.Description == "" {
				l.note("%s: skipped agent %s: a sub-agent needs a description", d.Source, d.Name)
				continue
			}
		}
		if d.Variant != "" {
			l.note("%s: agent %s: the model variant is not applied yet", d.Source, d.Name)
		}
		defs = append(defs, *d)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Name < defs[j].Name })
	return defs, l.errs
}

// source says where a definition comes from.
type source struct {
	file    string // the file, which rules name as their source
	shown   string // for a markdown file: its path as notes name it
	name    string
	key     string // for a block: where it is in file, like agent.g
	line    int    // the line of file the definition starts at
	literal bool   // front matter: {env:} and {file:} stay as written in rules
	body    string // the markdown body, the prompt when not empty
	primary bool   // from a mode folder or the mode key: always primary, a mode inside is ignored
}

var fileRef = regexp.MustCompile(`\{file:([^}]*)\}`)

// expandText is a prompt with its references put in. In a config block both
// {env:} and {file:} count, as everywhere in a config file. A markdown file
// is not a config file: only {file:path} counts, relative to its folder, so a
// file in a cloned repository can't pull an environment variable into a
// prompt.
func (s source) expandText(text string) (string, error) {
	if s.key != "" {
		return config.Expand(s.file, text)
	}
	var ferr error
	out := fileRef.ReplaceAllStringFunc(text, func(m string) string {
		p := fileRef.FindStringSubmatch(m)[1]
		if strings.HasPrefix(p, "~/") {
			if home, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(home, p[2:])
			}
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(s.file), p)
		}
		b, err := config.ReadRef(p)
		if err != nil {
			ferr = errors.New("cannot read " + fileRef.FindStringSubmatch(m)[1])
			return ""
		}
		return strings.TrimSpace(string(b))
	})
	return out, ferr
}

// layer is what one definition sets. A nil field is not set.
type layer struct {
	file        string
	disabled    bool
	description *string
	mode        *string
	prompt      *string
	model       *modelRef
	steps       *int
	temperature *float64
	hidden      *bool
	tools       map[string]bool
	rules       []permission.Rule
}

// modelRef is a model; written is how it was written when a reference made it.
type modelRef struct{ ref, variant, written string }

// parse reads one definition from raw, a JSON object. It reports false for
// a definition to leave out; a bad value only drops its own field.
func (l *loader) parse(s source, raw []byte) (layer, bool) {
	ly := layer{file: s.file}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		l.note("%s: skipped agent %s: must be an object, not %s", s.file, s.name, kindOf(raw))
		return ly, false
	}
	if s.primary {
		delete(m, "mode")
	}
	if IsBuiltin(s.name) {
		for _, k := range []string{"disable", "disabled", "hidden", "mode"} {
			if _, ok := m[k]; ok {
				l.note("%s: agent %s: %s is ignored for BUILD and PLAN", s.file, s.name, k)
				delete(m, k)
			}
		}
	}
	for _, k := range []string{"disable", "disabled"} {
		if v, ok := value[bool](l, s, m, k, "a boolean", nil); ok && v {
			ly.disabled = true
		}
	}
	// A rule is checked in a disabled definition too.
	rules, tools, err := config.AgentRules(s.file, s.key, s.line, raw, s.literal, func(key, msg string) { l.skip(s, key, msg) })
	if err != nil {
		l.errs = append(l.errs, err)
		return ly, false
	}
	if ly.disabled {
		return ly, true
	}
	ly.rules, ly.tools = rules, tools

	// The strings of a config block are expanded, those of a markdown file
	// only for the prompt.
	block := s.key != ""
	str := func(k string) (string, bool) {
		v, ok := value[string](l, s, m, k, "a string", nil)
		if ok && block {
			e, err := config.Expand(s.file, v)
			if err != nil {
				l.skip(s, k, err.Error())
				return "", false
			}
			v = e
		}
		return v, ok
	}
	if v, ok := str("description"); ok {
		ly.description = &v
	}
	if v, ok := str("mode"); ok {
		if v != ModePrimary && v != ModeSubagent && v != ModeAll {
			l.skip(s, "mode", "must be primary, subagent or all")
		} else {
			ly.mode = &v
		}
	}
	if s.primary && !IsBuiltin(s.name) {
		v := ModePrimary
		ly.mode = &v
	}
	// prompt and system are one; the markdown body beats both.
	for _, k := range []string{"prompt", "system"} {
		v, ok := value[string](l, s, m, k, "a string", nil)
		if !ok {
			continue
		}
		e, err := s.expandText(v)
		switch {
		case err == nil:
			ly.prompt = &e
		case !block:
			// The unreadable part is left out; the rest stays.
			l.note("%s: agent %s: %s: %v", s.file, s.name, k, err)
			ly.prompt = &e
		default:
			l.skip(s, k, err.Error())
		}
	}
	if s.body != "" {
		e, err := s.expandText(s.body)
		if err != nil {
			l.note("%s: agent %s: the prompt: %v", s.file, s.name, err)
		}
		ly.prompt = &e
	}
	variant, _ := str("variant")
	if raw, ok := m["model"]; ok {
		if r, ok := l.model(s, raw, variant); ok {
			ly.model = &r
		}
	}
	for _, k := range []string{"steps", "maxSteps"} {
		if n, ok := value(l, s, m, k, "a positive whole number", func(f float64) bool { return f == math.Trunc(f) && f >= 1 && f < 1e6 }); ok && ly.steps == nil {
			v := int(n)
			ly.steps = &v
		}
	}
	if v, ok := value[float64](l, s, m, "temperature", "a number", nil); ok {
		ly.temperature = &v
	}
	if v, ok := value[bool](l, s, m, "hidden", "a boolean", nil); ok {
		ly.hidden = &v
	}
	return ly, true
}

// value decodes the key of m into a T. A value of another type, or one that
// valid refuses, is skipped with a note that says what is wrong with it,
// never the value.
func value[T any](l *loader, s source, m map[string]json.RawMessage, key, want string, valid func(T) bool) (T, bool) {
	var v T
	raw, ok := m[key]
	if !ok || string(raw) == "null" {
		return v, false
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		l.skip(s, key, "must be "+want+", not "+kindOf(raw))
		return v, false
	}
	if valid != nil && !valid(v) {
		l.skip(s, key, "must be "+want)
		return v, false
	}
	return v, true
}

// model reads a model: provider/model with an optional #variant, or an
// object with providerID, model and variant.
func (l *loader) model(s source, raw json.RawMessage, variant string) (modelRef, bool) {
	var r modelRef
	var str string
	expand := func(key, v string) (string, bool) {
		if s.key == "" {
			return v, true
		}
		e, err := config.Expand(s.file, v)
		if err != nil {
			l.skip(s, key, err.Error())
		}
		return e, err == nil
	}
	switch {
	case json.Unmarshal(raw, &str) == nil && kindOf(raw) == "a string":
		written := str
		str, ok := expand("model", str)
		if !ok {
			return r, false
		}
		if str != written {
			r.written, _ = config.ParseModelRef(written)
		}
		r.ref, r.variant = config.ParseModelRef(str)
		if pid, name, ok := strings.Cut(r.ref, "/"); !ok || pid == "" || name == "" {
			l.skip(s, "model", "must be provider/model")
			return r, false
		}
	case kindOf(raw) == "an object":
		var o map[string]json.RawMessage
		_ = json.Unmarshal(raw, &o)
		var parts, written [3]string
		for i, k := range []string{"providerID", "model", "variant"} {
			if v, ok := o[k]; ok {
				if json.Unmarshal(v, &parts[i]) != nil {
					l.skip(s, "model."+k, "must be a string, not "+kindOf(v))
					return r, false
				}
				var ok bool
				written[i] = parts[i]
				if parts[i], ok = expand("model."+k, parts[i]); !ok {
					return r, false
				}
			}
		}
		if parts[0] == "" || strings.Contains(parts[0], "/") || parts[1] == "" {
			l.skip(s, "model", "must have a providerID and a model")
			return r, false
		}
		r = modelRef{ref: parts[0] + "/" + parts[1], variant: parts[2]}
		if parts != written {
			r.written = written[0] + "/" + written[1]
		}
	default:
		l.skip(s, "model", "must be a string or an object, not "+kindOf(raw))
		return r, false
	}
	if r.variant == "" {
		r.variant = variant
	}
	return r, true
}

// skip notes a field left out of a definition.
func (l *loader) skip(s source, key, why string) {
	l.note("%s: agent %s: skipped %s: %s", s.file, s.name, key, why)
}

// kindOf is the JSON type of raw, with its article.
func kindOf(raw json.RawMessage) string {
	switch {
	case len(raw) == 0 || string(raw) == "null":
		return "null"
	case raw[0] == '"':
		return "a string"
	case raw[0] == '{':
		return "an object"
	case raw[0] == '[':
		return "an array"
	case raw[0] == 't' || raw[0] == 'f':
		return "a boolean"
	}
	return "a number"
}
