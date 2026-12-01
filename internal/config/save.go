package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

// ErrUnsafeEdit means an edit could not be made without changing other
// settings; nothing was written.
var ErrUnsafeEdit = errors.New("couldn't save without changing other settings — edit springcode.jsonc by hand")

// SaveSpring patches the springcode file at path in place and writes it
// atomically (temp file, then rename) with mode 0600. Comments and the
// formatting of untouched parts are kept. A missing file (and directory) is
// created. If patch fails nothing is written. Only springcode's own file is
// ever written; opencode's files are not.
func SaveSpring(path string, patch func(v *hujson.Value) error) error {
	if path == "" {
		return errors.New("no springcode config path")
	}
	// A symlinked file (dotfiles) is written at its target; the link stays.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(bytes.TrimSpace(b)) == 0) {
		b, err = []byte("{}\n"), nil
	}
	if err != nil {
		return err
	}
	v, err := hujson.Parse(b)
	if err != nil {
		return syntaxError(path, err)
	}
	if _, ok := v.Value.(*hujson.Object); !ok {
		return fmt.Errorf("%s: top level is not an object", path)
	}
	if err := patch(&v); err != nil {
		return err
	}
	out := v.Pack()
	if !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out, '\n')
	}
	if err := checkEdit(b, out, patch); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".springcode-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp) // no-op after a successful rename
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(out); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// checkEdit is the safety net for in-place edits: out must parse, and mean
// the same as the patch applied to a comment-free copy of orig, so an edit
// that a comment would swallow or break is refused.
func checkEdit(orig, out []byte, patch func(v *hujson.Value) error) error {
	got, err := hujson.Standardize(append([]byte(nil), out...))
	if err != nil {
		return ErrUnsafeEdit
	}
	// Parse a copy: Standardize rewrites comments in place, and the edited
	// value may still share bytes with orig.
	ref, err := hujson.Parse(append([]byte(nil), orig...))
	if err != nil {
		return ErrUnsafeEdit
	}
	ref.Standardize()
	if err := patch(&ref); err != nil {
		return ErrUnsafeEdit
	}
	want, err := hujson.Standardize(ref.Pack())
	if err != nil {
		return ErrUnsafeEdit
	}
	var g, w any
	if json.Unmarshal(got, &g) != nil || json.Unmarshal(want, &w) != nil || !reflect.DeepEqual(g, w) {
		return ErrUnsafeEdit
	}
	return nil
}

// FindPath returns the value at the object keys path, or nil.
func FindPath(v *hujson.Value, path ...string) *hujson.Value {
	cur := v
	for _, k := range path {
		obj, ok := cur.Value.(*hujson.Object)
		if !ok {
			return nil
		}
		i := memberIndex(obj, k)
		if i < 0 {
			return nil
		}
		cur = &obj.Members[i].Value
	}
	return cur
}

// SetPath sets the object keys path to value (anything json.Marshal takes),
// creating missing objects on the way and replacing non-objects in the way.
// New members are indented like their siblings.
func SetPath(v *hujson.Value, value any, path ...string) error {
	if len(path) == 0 {
		return errors.New("empty path")
	}
	leaf, err := literal(value)
	if err != nil {
		return err
	}
	unit := indentUnit(v)
	cur := v
	for depth, k := range path {
		obj, ok := cur.Value.(*hujson.Object)
		if !ok {
			obj = &hujson.Object{}
			cur.Value = obj
		}
		var val hujson.ValueTrimmed = &hujson.Object{}
		if depth == len(path)-1 {
			val = leaf
		}
		i := memberIndex(obj, k)
		if i < 0 {
			i = appendMember(obj, k, val, depth, unit)
		} else if depth == len(path)-1 {
			obj.Members[i].Value.Value = val
		}
		cur = &obj.Members[i].Value
	}
	return nil
}

// SetSkills sets a key of skills. A list of skills first becomes an object
// with the list, as written, under paths, which means the same.
func SetSkills(v *hujson.Value, value any, key string) error {
	if p := FindPath(v, "skills"); p != nil {
		if list, ok := p.Value.(*hujson.Array); ok {
			p.Value = &hujson.Object{Members: []hujson.ObjectMember{{
				Name:  hujson.Value{Value: hujson.String("paths")},
				Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: list},
			}}}
		}
	}
	return SetPath(v, value, "skills", key)
}

// DeletePath removes the member at path; it reports whether one was there.
func DeletePath(v *hujson.Value, path ...string) bool {
	if len(path) == 0 {
		return false
	}
	parent := FindPath(v, path[:len(path)-1]...)
	if parent == nil {
		return false
	}
	obj, ok := parent.Value.(*hujson.Object)
	if !ok {
		return false
	}
	i := memberIndex(obj, path[len(path)-1])
	if i < 0 {
		return false
	}
	last := i == len(obj.Members)-1
	trailing := obj.Members[i].Value.AfterExtra != nil
	// Comments before the removed member stay in the file: before the next
	// member, or before the closing brace.
	var kept hujson.Extra
	if before := obj.Members[i].Name.BeforeExtra; hasComment(before) {
		kept = endLine(before)
	}
	obj.Members = append(obj.Members[:i:i], obj.Members[i+1:]...)
	if kept != nil {
		if i < len(obj.Members) {
			obj.Members[i].Name.BeforeExtra = append(kept, obj.Members[i].Name.BeforeExtra...)
		} else {
			after := obj.AfterExtra
			if len(after) == 0 {
				after = hujson.Extra("\n")
			}
			obj.AfterExtra = append(kept, after...)
		}
	}
	if last && len(obj.Members) > 0 && trailing {
		// Keep the trailing-comma style on the new last member.
		if m := &obj.Members[len(obj.Members)-1]; m.Value.AfterExtra == nil {
			m.Value.AfterExtra = hujson.Extra{}
		}
	}
	if len(obj.Members) == 0 && !hasComment(obj.AfterExtra) {
		obj.AfterExtra = nil
	}
	return true
}

// DeleteFold removes every member of the object at path whose name equals
// key ignoring case (header names, say).
func DeleteFold(v *hujson.Value, key string, path ...string) {
	p := FindPath(v, path...)
	if p == nil {
		return
	}
	obj, ok := p.Value.(*hujson.Object)
	if !ok {
		return
	}
	for i := len(obj.Members) - 1; i >= 0; i-- {
		if lit, ok := obj.Members[i].Name.Value.(hujson.Literal); ok && strings.EqualFold(lit.String(), key) {
			DeletePath(v, append(append([]string{}, path...), lit.String())...)
		}
	}
}

// endLine is e's comments without trailing blanks, ending in a newline so a
// // comment never runs into the tokens that follow.
func endLine(e hujson.Extra) hujson.Extra {
	out := append(hujson.Extra{}, bytes.TrimRight(e, " \t\r\n")...)
	return append(out, '\n')
}

func hasComment(e hujson.Extra) bool {
	return bytes.Contains(e, []byte("//")) || bytes.Contains(e, []byte("/*"))
}

// SetSwitch sets the effect of an action as a whole under permission: its
// string, or "*" first in its object of patterns. shell is written as bash.
// What other names of the action (write for edit) say of it as a whole is
// removed. A bare-string permission first becomes an object with its value
// under "*".
func SetSwitch(v *hujson.Value, action, effect string) error {
	action = permission.NormalizeAction(action)
	key := switchKey(action)
	if p := FindPath(v, "permission"); p != nil {
		if s, ok := stringOf(p); ok {
			p.Value = &hujson.Object{}
			if err := SetPath(v, s, "permission", "*"); err != nil {
				return err
			}
		}
		if obj, ok := p.Value.(*hujson.Object); ok {
			for i := len(obj.Members) - 1; i >= 0; i-- {
				name, _ := stringOf(&obj.Members[i].Name)
				if permission.NormalizeAction(name) != action {
					continue
				}
				if memberIndex(obj, name) != i {
					return ErrUnsafeEdit // given twice
				}
				if name == key {
					continue
				}
				if _, ok := stringOf(&obj.Members[i].Value); ok {
					DeletePath(v, "permission", name)
				} else {
					DeletePath(v, "permission", name, "*")
				}
			}
		}
	}
	if p := FindPath(v, "permission", key); p != nil {
		if patterns, ok := p.Value.(*hujson.Object); ok {
			if memberIndex(patterns, "*") > 0 {
				DeletePath(v, "permission", key, "*")
			}
			if len(patterns.Members) > 0 && memberIndex(patterns, "*") < 0 {
				prependMember(patterns, "*", hujson.String(effect))
				return nil
			}
			return SetPath(v, effect, "permission", key, "*")
		}
	}
	return SetPath(v, effect, "permission", key)
}

// switchKey is the key SetSwitch writes for a normalized action.
func switchKey(action string) string {
	if action == "shell" {
		return "bash"
	}
	return action
}

// prependMember adds key: val at the start of obj, which has members.
// Comments before the first member stay before it, those on the line of the
// brace stay there.
func prependMember(obj *hujson.Object, key string, val hujson.ValueTrimmed) {
	first := &obj.Members[0].Name.BeforeExtra
	before := hujson.Extra("")
	if ind, ok := lineIndent(*first); ok && strings.TrimSpace(ind) == "" {
		before = hujson.Extra("\n" + ind)
		if i := bytes.IndexByte(*first, '\n'); hasComment((*first)[:i]) && (*first)[:i+1].IsValid() {
			before = append(append(hujson.Extra{}, (*first)[:i]...), before...)
			*first = append(hujson.Extra{}, (*first)[i:]...)
		}
	} else if !hasComment(*first) {
		before = append(before, *first...)
		*first = hujson.Extra(" ")
	}
	m := hujson.ObjectMember{
		Name:  hujson.Value{BeforeExtra: before, Value: hujson.String(key)},
		Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: val},
	}
	obj.Members = append([]hujson.ObjectMember{m}, obj.Members...)
}

// MCPPath is where server name's entry goes in a springcode file: its
// existing place, else beside existing "servers" entries, else flat.
func MCPPath(v *hujson.Value, name string) []string {
	switch {
	case FindPath(v, "mcp", "servers", name) != nil:
		return []string{"mcp", "servers", name}
	case FindPath(v, "mcp", name) != nil:
		return []string{"mcp", name}
	}
	if s := FindPath(v, "mcp", "servers"); s != nil {
		if _, ok := s.Value.(*hujson.Object); ok {
			return []string{"mcp", "servers", name}
		}
	}
	return []string{"mcp", name}
}

func memberIndex(obj *hujson.Object, key string) int {
	for i, m := range obj.Members {
		if lit, ok := m.Name.Value.(hujson.Literal); ok && lit.String() == key {
			return i
		}
	}
	return -1
}

// appendMember adds key: val at the end of obj (whose members sit at
// depth+1) and returns its index.
func appendMember(obj *hujson.Object, key string, val hujson.ValueTrimmed, depth int, unit string) int {
	before := hujson.Extra("\n" + repeat(unit, depth+1))
	if n := len(obj.Members); n > 0 {
		before = hujson.Extra(" ")
		if ind, ok := lineIndent(obj.Members[n-1].Name.BeforeExtra); ok {
			before = hujson.Extra("\n" + ind)
		} else if ind, ok := lineIndent(obj.Members[0].Name.BeforeExtra); ok {
			before = hujson.Extra("\n" + ind)
		}
		// A comment on the last member's line (after its comma) stays there.
		if i := bytes.IndexByte(obj.AfterExtra, '\n'); i > 0 && hasComment(obj.AfterExtra[:i]) {
			if before[0] != '\n' {
				before = append(hujson.Extra("\n"), before...) // one-line object
			}
			before = append(append(hujson.Extra{}, obj.AfterExtra[:i]...), before...)
			obj.AfterExtra = append(hujson.Extra{}, obj.AfterExtra[i+1:]...)
		}
	} else {
		// Comments in an empty object (a commented-out entry) go before the
		// new member, so they stay in the file.
		if hasComment(obj.AfterExtra) {
			// before starts with a newline, which ends a trailing // comment.
			kept := bytes.TrimRight(obj.AfterExtra, " \t\r\n")
			before = append(append(hujson.Extra{}, kept...), before...)
		}
		obj.AfterExtra = hujson.Extra("\n" + repeat(unit, depth))
	}
	m := hujson.ObjectMember{
		Name:  hujson.Value{BeforeExtra: before, Value: hujson.String(key)},
		Value: hujson.Value{BeforeExtra: hujson.Extra(" "), Value: val},
	}
	if n := len(obj.Members); n > 0 && obj.Members[n-1].Value.AfterExtra != nil {
		m.Value.AfterExtra = hujson.Extra{} // the object uses trailing commas
	}
	obj.Members = append(obj.Members, m)
	return len(obj.Members) - 1
}

// lineIndent is the whitespace after the last newline of extra.
func lineIndent(extra hujson.Extra) (string, bool) {
	i := bytes.LastIndexByte(extra, '\n')
	if i < 0 {
		return "", false
	}
	return string(bytes.TrimRight(extra[i+1:], "\r")), true
}

// indentUnit is the indentation of the file's top-level members; two spaces
// when it has none.
func indentUnit(v *hujson.Value) string {
	if obj, ok := v.Value.(*hujson.Object); ok {
		for _, m := range obj.Members {
			if ind, ok := lineIndent(m.Name.BeforeExtra); ok && ind != "" {
				return ind
			}
		}
	}
	return "  "
}

func repeat(s string, n int) string {
	var b bytes.Buffer
	for i := 0; i < n; i++ {
		b.WriteString(s)
	}
	return b.String()
}

// literal converts value to a HuJSON value, with a space after each comma
// of an array.
func literal(value any) (hujson.ValueTrimmed, error) {
	b, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	v, err := hujson.Parse(b)
	if err != nil {
		return nil, err
	}
	spaceArrays(&v)
	return v.Value, nil
}

func spaceArrays(v *hujson.Value) {
	switch t := v.Value.(type) {
	case *hujson.Array:
		for i := range t.Elements {
			if i > 0 {
				t.Elements[i].BeforeExtra = hujson.Extra(" ")
			}
			spaceArrays(&t.Elements[i])
		}
	case *hujson.Object:
		for i := range t.Members {
			if i > 0 {
				t.Members[i].Name.BeforeExtra = hujson.Extra(" ")
			}
			t.Members[i].Value.BeforeExtra = hujson.Extra(" ")
			spaceArrays(&t.Members[i].Value)
		}
	}
}
