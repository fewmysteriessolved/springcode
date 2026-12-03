package config

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

// SwitchActions are the actions whose switch /config changes.
var SwitchActions = []string{"edit", "shell"}

// RulesFrom reads tools, permission and permissions of one JSON object, in
// that order; within each the order is the file's. A malformed rule is a
// *permission.RuleError.
func RulesFrom(file string, obj []byte) ([]permission.Rule, error) {
	r := ruleReader{file: file}
	if err := r.read(obj); err != nil {
		return nil, err
	}
	return r.rules, nil
}

// AgentRules reads the rules of one agent's object, as RulesFrom does, except
// that tools also come back as a map of the tools the agent is offered (the
// rules of tools are in rules too, before its permission rules). key (like "agent.g") is put before the key of an error, and line is
// the line of file obj starts at, so that an error names the place in file.
// With literal, {env:} and {file:} stay as written.
//
// With note, a tools value of the wrong type, or an entry of it that is not
// true or false, is left out and reported through note (with its key, like
// "tools.write"), and a null tools, permission or permissions is not there.
// An expansion that fails under tools, and any other wrong type, is still an
// error.
func AgentRules(file, key string, line int, obj []byte, literal bool, note func(key, msg string)) (rules []permission.Rule, tools map[string]bool, err error) {
	r := ruleReader{file: file, prefix: key, lineOffset: line - 1, literal: literal, toolMap: map[string]bool{}, soft: note}
	if err := r.read(obj); err != nil {
		return nil, nil, err
	}
	return r.rules, r.toolMap, nil
}

// loadRules reads the rules of docs.
func loadRules(docs []*doc) (permission.Set, error) {
	set := permission.Set{Switches: map[string]permission.Rule{}}
	for _, d := range docs {
		r := ruleReader{file: d.path, spring: d.spring, switches: d.global && d.spring}
		if err := r.read(d.data); err != nil {
			return set, err
		}
		if r.switches {
			set.Locked = r.takeSwitches(set.Switches, set.Global)
		}
		for k, on := range r.fileTools {
			if set.ToolSwitches == nil {
				set.ToolSwitches = map[string]bool{}
			}
			set.ToolSwitches[k] = on
		}
		if d.global {
			set.Global = append(set.Global, r.rules...)
		} else {
			set.Project = append(set.Project, r.rules...)
		}
	}
	return set, nil
}

// ruleReader collects the rules of one JSON object.
type ruleReader struct {
	file     string
	prefix   string // before the key of an error
	spring   bool   // a springcode file
	switches bool   // the global one, which has the switches
	src      []byte
	home     string
	rules    []permission.Rule
	// For an agent (AgentRules): the line before src starts, whether to
	// leave references alone, and where tools go instead of rules.
	lineOffset int
	literal    bool
	toolMap    map[string]bool
	fileTools  map[string]bool // tools: apply_patch, edit, write as written
	soft       func(key, msg string)
	// What takeSwitches needs of the rules read under permission: which are
	// an action's string or the first entry of its map, where the members
	// SetSwitch would write start, and where the rules start and end.
	firsts    []int
	places    []place
	from, end int
}

// place is where an action's switch goes: before rules[at].
type place struct {
	action string
	at     int
}

func (r *ruleReader) read(obj []byte) error {
	v, err := hujson.Parse(obj)
	if err != nil {
		return syntaxError(r.file, err)
	}
	r.src = obj
	if r.home, err = os.UserHomeDir(); err != nil {
		r.home = "~"
	}
	top, ok := v.Value.(*hujson.Object)
	if !ok {
		if v.Value.Kind() == 'n' {
			return nil
		}
		return r.err(&v, "rules", "not in an object")
	}
	for _, part := range []struct {
		key  string
		read func(*hujson.Value) error
	}{{"tools", r.tools}, {"permission", r.permission}, {"permissions", r.permissions}} {
		if part.key == "permission" {
			r.from = len(r.rules)
		}
		// A key given twice counts twice: no deny is dropped.
		for i := range top.Members {
			m := &top.Members[i]
			if s, _ := stringOf(&m.Name); s == part.key {
				if err := part.read(&m.Value); err != nil {
					return err
				}
			}
		}
		if part.key == "permission" {
			r.end = len(r.rules)
		}
	}
	return nil
}

func (r *ruleReader) tools(v *hujson.Value) error {
	obj, ok := v.Value.(*hujson.Object)
	if !ok {
		if r.soft != nil {
			if v.Value.Kind() != 'n' {
				r.soft("tools", "must be an object")
			}
			return nil
		}
		return r.err(v, "tools", "must be an object")
	}
	for i := range obj.Members {
		m := &obj.Members[i]
		key, name, err := r.nameOf(m, "tools")
		if err != nil {
			return err
		}
		effect := permission.Deny
		switch m.Value.Value.Kind() {
		case 't':
			effect = permission.Allow
		case 'f':
		default:
			if r.soft != nil {
				r.soft(key, "must be true or false")
				continue
			}
			return r.err(&m.Value, key, "must be true or false")
		}
		if r.toolMap != nil {
			r.toolMap[name] = effect == permission.Allow
		} else if name == "apply_patch" {
			// A switch of its own: as a rule it would be edit's, and false
			// would deny edit for the models that are then given it. (The
			// older spelling patch stays what it was: edit's rule.)
			r.noteFileTool("apply_patch", effect == permission.Allow)
			continue
		} else if name == "edit" || name == "write" {
			r.noteFileTool(name, effect == permission.Allow)
		}
		r.add(permission.NormalizeAction(name), "*", effect)
	}
	return nil
}

func (r *ruleReader) noteFileTool(name string, on bool) {
	if r.fileTools == nil {
		r.fileTools = map[string]bool{}
	}
	r.fileTools[name] = on
}

func (r *ruleReader) permission(v *hujson.Value) error {
	const key = "permission"
	if r.soft != nil && v.Value.Kind() == 'n' {
		return nil
	}
	if _, ok := stringOf(v); ok {
		effect, err := r.effect(v, key)
		if err != nil {
			return err
		}
		r.add("*", "*", effect)
		return nil
	}
	obj, ok := v.Value.(*hujson.Object)
	if !ok {
		return r.err(v, key, "must be a string or an object")
	}
	// The names, as written with the keys before and expanded, and the string
	// values.
	keys, names, effects := make([]string, len(obj.Members)), make([]string, len(obj.Members)), make([]string, len(obj.Members))
	for i := range obj.Members {
		m := &obj.Members[i]
		var err error
		if keys[i], names[i], err = r.nameOf(m, key); err != nil {
			return err
		}
		if _, ok := stringOf(&m.Value); ok {
			if effects[i], err = r.effect(&m.Value, keys[i]); err != nil {
				return err
			}
		}
	}
	if r.spring {
		mergeAliases(names, effects, r.switches)
	}
	for i := range obj.Members {
		m := &obj.Members[i]
		name := names[i]
		action := permission.NormalizeAction(name)
		if raw, _ := stringOf(&m.Name); raw == switchKey(action) {
			r.places = append(r.places, place{action, len(r.rules)})
		}
		switch patterns := m.Value.Value.(type) {
		case *hujson.Object:
			for j := range patterns.Members {
				p := &patterns.Members[j]
				pkey, pattern, err := r.nameOf(p, keys[i])
				if err != nil {
					return err
				}
				effect, err := r.effect(&p.Value, pkey)
				if err != nil {
					return err
				}
				if j == 0 {
					r.firsts = append(r.firsts, len(r.rules))
				}
				r.add(action, pattern, effect)
			}
		default:
			if _, ok := stringOf(&m.Value); !ok {
				return r.err(&m.Value, keys[i], "must be a string or an object")
			}
			if effects[i] != "" {
				r.firsts = append(r.firsts, len(r.rules))
				r.add(action, "*", effects[i])
			}
		}
	}
	return nil
}

// mergeAliases leaves one effect for the string values of an action's names,
// when an object has several: the strictest, at the last position. Without
// all it looks at edit and write only.
func mergeAliases(names, effects []string, all bool) {
	last := map[string]int{} // by action
	for i, name := range names {
		if effects[i] == "" || !all && name != "edit" && name != "write" {
			continue
		}
		action := permission.NormalizeAction(name)
		if j, ok := last[action]; ok && names[j] != name {
			if stricter(effects[j], effects[i]) {
				effects[i] = effects[j]
			}
			effects[j] = ""
		}
		last[action] = i
	}
}

func (r *ruleReader) permissions(v *hujson.Value) error {
	if r.soft != nil && v.Value.Kind() == 'n' {
		return nil
	}
	list, ok := v.Value.(*hujson.Array)
	if !ok {
		return r.err(v, "permissions", "must be an array")
	}
	for i := range list.Elements {
		item := &list.Elements[i]
		key := fmt.Sprintf("permissions[%d]", i)
		obj, ok := item.Value.(*hujson.Object)
		if !ok {
			return r.err(item, key, "must be an object")
		}
		fields := map[string]*hujson.Value{}
		for j := range obj.Members {
			name, _ := stringOf(&obj.Members[j].Name)
			fields[name] = &obj.Members[j].Value
		}
		var values [2]string
		for j, name := range []string{"action", "resource"} {
			f := fields[name]
			if f == nil {
				return r.err(item, key+"."+name, "is missing")
			}
			s, ok := stringOf(f)
			if !ok {
				return r.err(f, key+"."+name, "must be a string")
			}
			var err error
			if values[j], err = r.expand(f, key+"."+name, s); err != nil {
				return err
			}
		}
		f := fields["effect"]
		if f == nil {
			return r.err(item, key+".effect", "is missing")
		}
		effect, err := r.effect(f, key+".effect")
		if err != nil {
			return err
		}
		r.add(permission.NormalizeAction(values[0]), values[1], effect)
	}
	return nil
}

// takeSwitches moves the rules that can be a switch to switches. All others
// stay in file order. It returns Set.Locked; earlier are the rules of the files before.
func (r *ruleReader) takeSwitches(switches map[string]permission.Rule, earlier []permission.Rule) map[string]permission.Rule {
	var locked map[string]permission.Rule
	for _, action := range SwitchActions {
		if rule, ok := r.lock(action, earlier); ok {
			if locked == nil {
				locked = map[string]permission.Rule{}
			}
			locked[action] = rule
		}
	}
	var rest []permission.Rule
	for i, rule := range r.rules {
		if r.isSwitch(i) {
			switches[rule.Action] = rule
			continue
		}
		rest = append(rest, rule)
	}
	r.rules = rest
	return locked
}

// isSwitch reports whether rules[i] is one under permission that allows or
// asks for one action as a whole, when nothing later in the file says
// otherwise and no earlier pattern is for the action: there a switch, which
// is below every pattern, decides as the rule would.
func (r *ruleReader) isSwitch(i int) bool {
	rule := r.rules[i]
	return slices.Contains(r.firsts, i) && rule.Resource == "*" && rule.Effect != permission.Deny &&
		!strings.ContainsAny(rule.Action, "*?") &&
		!slices.ContainsFunc(r.rules[:i], func(l permission.Rule) bool { return pattern(l, rule.Action) }) &&
		!slices.ContainsFunc(r.rules[i+1:], func(l permission.Rule) bool { return covers(l, rule.Action) })
}

// lock finds the rule that keeps action from having a switch: one that would
// beat what SetSwitch writes, or a pattern that SetSwitch would cancel, or
// bring back by replacing the "*" that overrides it.
func (r *ruleReader) lock(action string, earlier []permission.Rule) (permission.Rule, bool) {
	at := r.end // where SetSwitch writes
	for _, p := range r.places {
		if p.action == action {
			at = p.at
			break
		}
	}
	var patterned, own *permission.Rule // the first pattern, the last own "*"
	held := false                       // an own "*" in file order is above the earlier files' patterns
	based := false                      // so is a rule that stays
	for i, l := range r.rules {
		isOwn := i >= r.from && i < r.end && l.Action == action && l.Resource == "*" // SetSwitch replaces it
		switch {
		case isOwn && patterned != nil:
			return *patterned, true
		case isOwn:
			own = &l
			held = held || !r.isSwitch(i)
		case covers(l, action):
			if i >= at {
				return l, true
			}
			based = true
		case pattern(l, action):
			if i < at {
				return l, true
			}
			if patterned == nil {
				patterned = &l
			}
		}
	}
	if !held || based || own.Effect == permission.Allow {
		return permission.Rule{}, false
	}
	// A switch in their place would be below the patterns of the files
	// before, so their allows would count again.
	for i := len(earlier) - 1; i >= 0 && !covers(earlier[i], action); i-- {
		if pattern(earlier[i], action) && earlier[i].Effect == permission.Allow {
			return *own, true
		}
	}
	return permission.Rule{}, false
}

// pattern reports whether rule is for some resources of action, a literal
// name.
func pattern(rule permission.Rule, action string) bool {
	return !permission.Universal(rule.Resource) && permission.Match(action, rule.Action, false)
}

// covers reports whether rule decides all of action, a literal name.
func covers(rule permission.Rule, action string) bool {
	return permission.Universal(rule.Resource) && permission.Match(action, rule.Action, false)
}

func (r *ruleReader) add(action, resource, effect string) {
	rule := permission.Rule{Action: action, Resource: resource, Effect: effect, Source: r.file}
	r.rules = append(r.rules, permission.ExpandHome(rule, r.home))
}

func (r *ruleReader) effect(v *hujson.Value, key string) (string, error) {
	s, ok := stringOf(v)
	e := r.expandRefs(s)
	if msg := e.problem(); msg != "" {
		return "", r.err(v, key, msg)
	}
	s = e.text
	if !ok || s != permission.Allow && s != permission.Ask && s != permission.Deny {
		return "", r.err(v, key, `must be "allow", "ask" or "deny"`)
	}
	return s, nil
}

func (r *ruleReader) err(v *hujson.Value, key, msg string) error {
	line := 1 + r.lineOffset + bytes.Count(r.src[:v.StartOffset], []byte("\n"))
	if r.prefix != "" {
		key = r.prefix + "." + key
	}
	return &permission.RuleError{File: r.file, Line: line, Key: key, Msg: msg}
}

// expandRefs is s with its references put in, or as written for a literal
// reader.
func (r *ruleReader) expandRefs(s string) expanded {
	if r.literal {
		return expanded{text: s}
	}
	return expand(r.file, s)
}

// stricter reports whether effect a is stricter than b.
func stricter(a, b string) bool {
	return a != b && (a == permission.Deny || b == permission.Allow)
}

// nameOf is a member's key, the one before it included, and its name
// expanded.
func (r *ruleReader) nameOf(m *hujson.ObjectMember, parent string) (key, name string, err error) {
	s, _ := stringOf(&m.Name)
	key = parent + "." + s
	name, err = r.expand(&m.Name, key, s)
	return key, name, err
}

// expand expands s, the action or resource at v.
func (r *ruleReader) expand(v *hujson.Value, key, s string) (string, error) {
	e := r.expandRefs(s)
	if msg := e.problem(); msg != "" {
		return "", r.err(v, key, msg)
	}
	if e.text == "" {
		return "", r.err(v, key, "must not be empty")
	}
	return e.text, nil
}

// stringOf is v's text when it is a JSON string.
func stringOf(v *hujson.Value) (string, bool) {
	lit, ok := v.Value.(hujson.Literal)
	if !ok || lit.Kind() != '"' {
		return "", false
	}
	return lit.String(), true
}
