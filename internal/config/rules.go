package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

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
		r := ruleReader{file: p, spring: slices.Contains(sp, p)}
		global := p == oc[0] || len(sp) > 0 && p == sp[0]
		if err := r.read(b); err != nil {
			return set, err
		}
		if global && r.spring {
			set.Locked = r.takeSwitches(set.Switches)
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
	src      []byte
	home     string
	rules    []permission.Rule
	from, to int // the rules read under permission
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
			r.to = len(r.rules)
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
		mergeEditWrite(obj, effects)
	}
	for i := range obj.Members {
		m := &obj.Members[i]
		name := nameOf(m)
		action := permission.NormalizeAction(name)
		switch patterns := m.Value.Value.(type) {
		case *hujson.Object:
			for j := range patterns.Members {
				p := &patterns.Members[j]
				effect, err := r.effect(&p.Value, key+"."+name+"."+nameOf(p))
				if err != nil {
					return err
				}
				r.add(action, nameOf(p), effect)
			}
		default:
			if _, ok := stringOf(&m.Value); !ok {
				return r.err(&m.Value, key+"."+name, "must be a string or an object")
			}
			if effects[i] != "" {
				r.add(action, "*", effects[i])
			}
		}
	}
	return nil
}

// mergeEditWrite leaves one effect for the string values of edit and write,
// when an object has both: the stricter, at the later position.
func mergeEditWrite(obj *hujson.Object, effects []string) {
	var at []int
	names := map[string]bool{}
	for i := range obj.Members {
		if n := nameOf(&obj.Members[i]); effects[i] != "" && (n == "edit" || n == "write") {
			at = append(at, i)
			names[n] = true
		}
	}
	if len(names) < 2 {
		return
	}
	last := at[len(at)-1]
	for _, i := range at[:len(at)-1] {
		if stricter(effects[i], effects[last]) {
			effects[last] = effects[i]
		}
		effects[i] = ""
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

// takeSwitches moves the rules under permission for a whole action to
// switches; of two for one action the stricter applies. Those the file's
// permissions list has a rule for, as a whole, stay in file order, as a
// switch would beat the list's rule. It returns these list rules.
func (r *ruleReader) takeSwitches(switches map[string]permission.Rule) (locked []permission.Rule) {
	for _, l := range r.rules[r.to:] {
		if permission.Universal(l.Resource) {
			locked = append(locked, l)
		}
	}
	var rest []permission.Rule
	for i, rule := range r.rules {
		if i < r.from || i >= r.to || rule.Action == "*" || rule.Resource != "*" ||
			slices.ContainsFunc(locked, func(l permission.Rule) bool { return overlap(l.Action, rule.Action) }) {
			rest = append(rest, rule)
			continue
		}
		if old, ok := switches[rule.Action]; !ok || stricter(rule.Effect, old.Effect) {
			switches[rule.Action] = rule
		}
	}
	r.rules = rest
	return locked
}

// overlap reports whether one of two action patterns covers the other.
func overlap(a, b string) bool {
	return permission.Match(a, b, false) || permission.Match(b, a, false)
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
