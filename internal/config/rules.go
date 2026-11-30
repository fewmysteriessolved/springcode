package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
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

// loadRules reads the rules of paths. The first of oc and of sp, the
// opencode and springcode files, is the global one.
func loadRules(paths, oc, sp []string) (permission.Set, error) {
	set := permission.Set{Switches: map[string]permission.Rule{}}
	for _, p := range paths {
		if p == "" {
			continue
		}
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return set, err
		}
		global := p == oc[0] || len(sp) > 0 && p == sp[0]
		r := ruleReader{file: p, spring: slices.Contains(sp, p)}
		r.switches = global && r.spring
		if err := r.read(b); err != nil {
			return set, err
		}
		if r.switches {
			set.Locked = r.takeSwitches(set.Switches, set.Global)
		}
		if global {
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
	spring   bool // a springcode file
	switches bool // the global one, which has the switches
	src      []byte
	home     string
	rules    []permission.Rule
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
		return r.err(v, "tools", "must be an object")
	}
	for i := range obj.Members {
		m := &obj.Members[i]
		name := nameOf(m)
		effect := permission.Deny
		switch m.Value.Value.Kind() {
		case 't':
			effect = permission.Allow
		case 'f':
		default:
			return r.err(&m.Value, "tools."+name, "must be true or false")
		}
		r.add(permission.NormalizeAction(name), "*", effect)
	}
	return nil
}

func (r *ruleReader) permission(v *hujson.Value) error {
	const key = "permission"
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
	effects := make([]string, len(obj.Members)) // the string values
	for i := range obj.Members {
		m := &obj.Members[i]
		if _, ok := stringOf(&m.Value); ok {
			effect, err := r.effect(&m.Value, key+"."+nameOf(m))
			if err != nil {
				return err
			}
			effects[i] = effect
		}
	}
	if r.spring {
		mergeAliases(obj, effects, r.switches)
	}
	for i := range obj.Members {
		m := &obj.Members[i]
		name := nameOf(m)
		action := permission.NormalizeAction(name)
		if raw, _ := stringOf(&m.Name); raw == switchKey(action) {
			r.places = append(r.places, place{action, len(r.rules)})
		}
		switch patterns := m.Value.Value.(type) {
		case *hujson.Object:
			for j := range patterns.Members {
				p := &patterns.Members[j]
				effect, err := r.effect(&p.Value, key+"."+name+"."+nameOf(p))
				if err != nil {
					return err
				}
				if j == 0 {
					r.firsts = append(r.firsts, len(r.rules))
				}
				r.add(action, nameOf(p), effect)
			}
		default:
			if _, ok := stringOf(&m.Value); !ok {
				return r.err(&m.Value, key+"."+name, "must be a string or an object")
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
func mergeAliases(obj *hujson.Object, effects []string, all bool) {
	last := map[string]int{} // by action
	names := map[string]string{}
	for i := range obj.Members {
		name := nameOf(&obj.Members[i])
		if effects[i] == "" || !all && name != "edit" && name != "write" {
			continue
		}
		action := permission.NormalizeAction(name)
		if j, ok := last[action]; ok && names[action] != name {
			if stricter(effects[j], effects[i]) {
				effects[i] = effects[j]
			}
			effects[j] = ""
		}
		last[action], names[action] = i, name
	}
}

func (r *ruleReader) permissions(v *hujson.Value) error {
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
			values[j] = ExpandEnv(s)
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
	s = ExpandEnv(s)
	if !ok || s != permission.Allow && s != permission.Ask && s != permission.Deny {
		return "", r.err(v, key, `must be "allow", "ask" or "deny"`)
	}
	return s, nil
}

func (r *ruleReader) err(v *hujson.Value, key, msg string) error {
	line := 1 + bytes.Count(r.src[:v.StartOffset], []byte("\n"))
	return &permission.RuleError{File: r.file, Line: line, Key: key, Msg: msg}
}

// stricter reports whether effect a is stricter than b.
func stricter(a, b string) bool {
	return a != b && (a == permission.Deny || b == permission.Allow)
}

// nameOf is a member's name with {env:NAME} expanded.
func nameOf(m *hujson.ObjectMember) string {
	s, _ := stringOf(&m.Name)
	return ExpandEnv(s)
}

// stringOf is v's text when it is a JSON string.
func stringOf(v *hujson.Value) (string, bool) {
	lit, ok := v.Value.(hujson.Literal)
	if !ok || lit.Kind() != '"' {
		return "", false
	}
	return lit.String(), true
}
