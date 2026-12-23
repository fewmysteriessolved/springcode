package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/instructions"
)

// uiKeys are the top-level keys that count whatever the config source is.
var uiKeys = []string{"sidebar", "statusbar", "subagents", "skills", "tui", "theme", "updateCheck"}

// parse reads d.data. A value of the wrong type is left out with a note; bad
// syntax is an error.
func (d *doc) parse() error {
	std, err := hujson.Standardize(bytes.Clone(d.data))
	if err != nil {
		return syntaxError(d.path, err)
	}
	d.std = std
	if err := json.Unmarshal(std, &d.raw); err != nil {
		return errors.New(cleanText(d.path + ": " + reason(err)))
	}
	if d.raw == nil {
		d.raw = map[string]any{}
	}
	if d.uiOnly {
		maps.DeleteFunc(d.raw, func(k string, _ any) bool { return !slices.Contains(uiKeys, k) })
	}
	// Read from the file's text, in its order (rules.go, loadApproval).
	for _, k := range []string{"tools", "permission", "permissions", "approval"} {
		delete(d.raw, k)
	}
	d.check()
	flattenMCP(d.raw)
	d.tree = d.expandTree()
	d.takeModel()
	d.takeSkills()
	d.takeInstructions()
	d.takeCompaction()
	d.takeTUI()
	d.takeTitles()
	d.takeStall()
	d.takeLSP()
	resolveMCPPaths(d.tree, filepath.Dir(d.path))
	return nil
}

// skip drops the value at path from m, the object it is in, with a note.
func (d *doc) skip(m map[string]any, reason string, path ...string) {
	delete(m, path[len(path)-1])
	d.note("skipped %s: %s", strings.Join(path, "."), reason)
}

// check drops the values of d.raw that have the wrong type.
func (d *doc) check() {
	for _, key := range []string{"provider", "providers", "mcp", "agent", "mode", "agents", "keybinds", "sidebar", "statusbar", "subagents"} {
		if v, ok := d.raw[key]; ok {
			if _, ok := v.(map[string]any); !ok {
				d.skip(d.raw, notAn("an object", v), key)
			}
		}
	}
	if v, ok := d.raw["instructions"]; ok {
		if _, ok := v.([]any); !ok {
			d.skip(d.raw, notAn("an array", v), "instructions")
		}
	}
	for _, key := range []string{"provider", "providers"} {
		all, _ := d.raw[key].(map[string]any)
		for _, id := range sortedKeys(all) {
			d.checkProvider(all, key, id)
		}
	}
	servers, _ := d.raw["mcp"].(map[string]any)
	for _, name := range sortedKeys(servers) {
		nested, isMap := servers[name].(map[string]any)
		switch {
		case name == "servers" && isMap:
			for _, n := range sortedKeys(nested) {
				d.checkEntry(nested, &rawMCP{}, "mcp", "servers", n)
			}
		case name == "timeout" && !isMap: // opencode's, for all servers
			delete(servers, name)
		default:
			d.checkEntry(servers, &rawMCP{}, "mcp", name)
		}
	}
	for _, leaf := range []struct {
		block, key string
		as         any
	}{
		{"sidebar", "sections", new([]string)},
		{"sidebar", "logo", new(*bool)},
		{"sidebar", "minWidth", new(*int)},
		{"statusbar", "hidden", new(bool)},
		{"statusbar", "items", new([]string)},
		{"subagents", "maxParallel", new(*int)},
		{"skills", "paths", new([]any)}, // each entry: takeSkills
		{"skills", "source", new(*string)},
		{"skills", "disabled", new([]string)},
	} {
		block, _ := d.raw[leaf.block].(map[string]any)
		if v, ok := block[leaf.key]; ok {
			if err := decode(v, leaf.as); err != nil {
				d.skip(block, reason(err), leaf.block, leaf.key)
			}
		}
	}
}

// checkEntry drops the object at path, in m, that doesn't decode into as. It
// reports whether it is still there.
func (d *doc) checkEntry(m map[string]any, as any, path ...string) bool {
	v := m[path[len(path)-1]]
	if _, ok := v.(map[string]any); !ok {
		d.skip(m, notAn("an object", v), path...)
		return false
	}
	if err := decode(v, as); err != nil {
		d.skip(m, reason(err), path...)
		return false
	}
	return true
}

func (d *doc) checkProvider(all map[string]any, key, id string) {
	if p, ok := all[id].(map[string]any); ok {
		models, isMap := p["models"].(map[string]any)
		if v := p["models"]; !isMap && v != nil {
			d.skip(all, "models "+notAn("an object", v), key, id)
			return
		}
		for _, name := range sortedKeys(models) {
			if d.checkEntry(models, &rawModel{}, key, id, "models", name) {
				d.checkCost(models[name].(map[string]any), key, id, "models", name)
			}
		}
	}
	d.checkEntry(all, &rawProvider{}, key, id)
}

// expandTree is d.raw expanded. A file that can't be read is noted. The
// agent blocks are left as written: internal/agents expands them, once,
// when it reads the rules and the other strings of each agent.
func (d *doc) expandTree() map[string]any {
	var walk func(v any, top string) any
	walk = func(v any, top string) any {
		switch t := v.(type) {
		case string:
			e := expand(d.path, t)
			for _, p := range e.files {
				d.note("cannot read %s", p)
			}
			return e.text
		case map[string]any:
			out := map[string]any{}
			for _, k := range sortedKeys(t) {
				if top == "" && (k == "agent" || k == "agents") {
					out[k] = t[k]
					continue
				}
				out[k] = walk(t[k], k)
			}
			return out
		case []any:
			out := make([]any, len(t))
			for i, x := range t {
				out[i] = walk(x, top)
			}
			return out
		}
		return v
	}
	return walk(d.raw, "").(map[string]any)
}

// modelValue is one file's model. ref still has the variant of the short
// form in it. written is the value in the file when a {file:} reference made
// it, which messages name instead.
type modelValue struct{ ref, variant, written string }

// takeModel moves the model from d.tree to d.model.
func (d *doc) takeModel() {
	v, ok := d.tree["model"]
	if !ok {
		return
	}
	m, why := parseModel(v)
	if why != "" {
		d.skip(d.tree, why, "model")
		return
	}
	delete(d.tree, "model")
	if b, err := json.Marshal(d.raw["model"]); err == nil && (bytes.Contains(b, []byte("{file:")) || bytes.Contains(b, []byte("{env:"))) {
		m.written = string(b)
	}
	d.model = &m
}

func parseModel(v any) (m modelValue, why string) {
	switch t := v.(type) {
	case string:
		if pid, name, ok := strings.Cut(t, "/"); !ok || pid == "" || name == "" {
			return m, "must be provider/model"
		}
		return modelValue{ref: t}, ""
	case map[string]any:
		var raw struct {
			ProviderID string `json:"providerID"`
			Model      string `json:"model"`
			Variant    string `json:"variant"`
		}
		if err := decode(t, &raw); err != nil {
			return m, reason(err)
		}
		if raw.ProviderID == "" || strings.Contains(raw.ProviderID, "/") || raw.Model == "" {
			return m, "must have a providerID and a model"
		}
		return modelValue{ref: raw.ProviderID + "/" + raw.Model, variant: raw.Variant}, ""
	}
	return m, notAn("a string or an object", v)
}

// takeSkills reads the skill folders into d.skills: a list of them and
// skills.paths mean the same.
func (d *doc) takeSkills() {
	switch t := d.tree["skills"].(type) {
	case nil:
		if _, ok := d.tree["skills"]; ok {
			d.skip(d.tree, notAn("an array or an object", nil), "skills")
		}
	case []any:
		delete(d.tree, "skills")
		d.skills = d.skillPaths(t, "skills")
	case map[string]any:
		if ps, ok := t["paths"].([]any); ok {
			d.skills = d.skillPaths(ps, "skills.paths")
		}
		if s, ok := t["source"].(string); ok && !validSource(s) {
			d.skip(t, "must be both, opencode or springcode", "skills", "source")
		}
	default:
		d.skip(d.tree, notAn("an array or an object", t), "skills")
	}
}

// takeInstructions reads the `instructions` entries into d.instructions: the
// strings of the list, as they are used and, when a {file:} or {env:}
// reference made them, as written.
func (d *doc) takeInstructions() {
	raw, _ := d.raw["instructions"].([]any)
	used, _ := d.tree["instructions"].([]any)
	delete(d.tree, "instructions")
	for i, v := range raw {
		w, ok := v.(string)
		if !ok {
			d.note("skipped instructions[%d]: %s", i, notAn("a string", v))
			continue
		}
		p, _ := used[i].(string)
		if p == "" {
			continue
		}
		s := instructions.Source{Pattern: p, Dir: filepath.Dir(d.path)}
		if w != p {
			s.Written = w
		}
		d.instructions = append(d.instructions, s)
	}
}

// skillPaths are the strings of list, the value of key, as absolute paths.
// URLs are skipped.
func (d *doc) skillPaths(list []any, key string) []string {
	out := []string{}
	for i, v := range list {
		p, ok := v.(string)
		if !ok {
			d.note("skipped %s[%d]: %s", key, i, notAn("a string", v))
			continue
		}
		if s := strings.ToLower(p); strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
			d.note("skipped %s[%d]: URLs are not supported", key, i)
			continue
		}
		if p == "" {
			continue
		}
		if p = expandHome(p); !filepath.IsAbs(p) {
			p = filepath.Join(filepath.Dir(d.path), p)
		}
		out = append(out, p)
	}
	return out
}

func sortedKeys(m map[string]any) []string { return slices.Sorted(maps.Keys(m)) }

// decode is v, from a JSON tree, as the type of into. Keys must match
// exactly.
func decode(v, into any) error {
	b, err := json.Marshal(exact(v, reflect.TypeOf(into)))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, into)
}

// exact is v without the keys that encoding/json would take for a field of t
// though their case differs.
func exact(v any, t reflect.Type) any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := map[string]any{}
	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			f := t.Field(i)
			if x, ok := m[f.Tag.Get("json")]; ok {
				out[f.Tag.Get("json")] = exact(x, f.Type)
			}
		}
	case reflect.Map:
		for k, x := range m {
			out[k] = exact(x, t.Elem())
		}
	default:
		return v
	}
	return out
}

// reason says what is wrong with the type of a value, never the value.
func reason(err error) string {
	var te *json.UnmarshalTypeError
	if !errors.As(err, &te) {
		return "invalid value"
	}
	field := te.Field
	if field != "" {
		field += " "
	}
	t := te.Type
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	kind, _, _ := strings.Cut(te.Value, " ")
	switch t.Kind() {
	case reflect.Int:
		if kind == "number" {
			return field + "must be a whole number"
		}
		return field + "must be a whole number, not " + article(kind)
	case reflect.String:
		kind = "a string, not " + article(kind)
	case reflect.Bool:
		kind = "a boolean, not " + article(kind)
	case reflect.Slice:
		kind = "an array, not " + article(kind)
	default:
		kind = "an object, not " + article(kind)
	}
	return field + "must be " + kind
}

// article is a JSON type as encoding/json names it, with its article.
func article(kind string) string {
	switch kind {
	case "bool":
		return "a boolean"
	case "array", "object":
		return "an " + kind
	case "string", "number":
		return "a " + kind
	}
	return kind
}

// notAn says that v is not of the type want.
func notAn(want string, v any) string {
	got := "null"
	switch v.(type) {
	case string:
		got = "a string"
	case float64:
		got = "a number"
	case bool:
		got = "a boolean"
	case []any:
		got = "an array"
	case map[string]any:
		got = "an object"
	}
	return "must be " + want + ", not " + got
}

// checkCost leaves model's "cost" as one object of valid prices: a list
// means its first entry without a "tier"; a price that is not a number of
// at least 0 is dropped with a note; a cost without an input and an
// output price is dropped.
func (d *doc) checkCost(model map[string]any, path ...string) {
	v, ok := model["cost"]
	if !ok || v == nil {
		return
	}
	path = append(path, "cost")
	obj, _ := v.(map[string]any)
	if list, isList := v.([]any); isList {
		obj = nil
		for _, e := range list {
			if m, ok := e.(map[string]any); ok && m["tier"] == nil {
				obj = m
				break
			}
		}
		if obj == nil {
			d.skip(model, "no entry without a tier", path...)
			return
		}
	} else if obj == nil {
		d.skip(model, notAn("an object or a list", v), path...)
		return
	}
	clean := map[string]any{}
	price := func(m map[string]any, key string, at ...string) {
		if p, ok := m[key]; ok {
			f, isNum := p.(float64)
			if !isNum || f < 0 || math.IsNaN(f) || math.IsInf(f, 0) {
				d.note("skipped %s: must be a number of at least 0", strings.Join(append(slices.Clone(path), at...), "."))
				return
			}
			clean[key] = f
		}
	}
	price(obj, "input", "input")
	price(obj, "output", "output")
	price(obj, "cache_read", "cache_read")
	if c, ok := obj["cache"].(map[string]any); ok {
		if _, direct := obj["cache_read"]; !direct {
			if _, has := c["read"]; has {
				tmp := map[string]any{"cache_read": c["read"]}
				price(tmp, "cache_read", "cache", "read")
			}
		}
	}
	_, hasIn := clean["input"]
	_, hasOut := clean["output"]
	if !hasIn || !hasOut { // a price list without one of them prices nothing
		delete(model, "cost")
		return
	}
	model["cost"] = clean
}

// buildCost reads a cost that checkCost cleaned.
func buildCost(v any) *Cost {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	c := &Cost{}
	c.Input, _ = m["input"].(float64)
	c.Output, _ = m["output"].(float64)
	c.CacheRead, c.HasCacheRead = m["cache_read"].(float64)
	return c
}
