package permission

import (
	"fmt"
	"runtime"
	"sort"
	"strings"
)

const (
	Allow = "allow"
	Ask   = "ask"
	Deny  = "deny"
)

// Rule gives the calls matching Action and Resource an effect. Source is the
// file it came from, "" for the defaults.
type Rule struct{ Action, Resource, Effect, Source string }

// RuleError is a malformed rule in a config file.
type RuleError struct {
	File string
	Line int
	Key  string
	Msg  string
}

func (e *RuleError) Error() string {
	return fmt.Sprintf("%s:%d: %s: %s", e.File, e.Line, e.Key, e.Msg)
}

// Match reports whether all of s matches pattern: "*" is any text, "/" and
// newlines included, and "?" is one character. A pattern ending in " *" also
// matches without arguments: "rm *" matches "rm". "\" counts as "/".
func Match(s, pattern string, ignoreCase bool) bool {
	s = strings.ReplaceAll(s, `\`, "/")
	pattern = strings.ReplaceAll(pattern, `\`, "/")
	if ignoreCase {
		s, pattern = foldCase(s), foldCase(pattern)
	}
	text := []rune(s)
	if bare, ok := strings.CutSuffix(pattern, " *"); ok && matchRunes(text, []rune(bare)) {
		return true
	}
	return matchRunes(text, []rune(pattern))
}

// foldCase goes through upper case so that letters like "ſ" fold too.
func foldCase(s string) string { return strings.ToLower(strings.ToUpper(s)) }

func matchRunes(s, p []rune) bool {
	i, j := 0, 0
	star, from := -1, 0 // the last "*" seen, and where its text ends so far
	for i < len(s) {
		switch {
		case j < len(p) && p[j] == '*':
			star, from = j, i
			j++
		case j < len(p) && (p[j] == '?' || p[j] == s[i]):
			i++
			j++
		case star >= 0:
			from++
			i, j = from, star+1
		default:
			return false
		}
	}
	for j < len(p) && p[j] == '*' {
		j++
	}
	return j == len(p)
}

// universal reports whether pattern matches every text.
func universal(pattern string) bool {
	p := strings.TrimSuffix(pattern, " *")
	return p != "" && strings.Trim(p, "*") == ""
}

// NormalizeAction maps the older action names to the current ones.
func NormalizeAction(action string) string {
	switch action {
	case "bash":
		return "shell"
	case "write", "patch", "apply_patch":
		return "edit"
	case "task":
		return "subagent"
	}
	return action
}

// pathAction reports whether an action's resources are file paths.
func pathAction(action string) bool {
	return action == "read" || action == "edit" || action == "external_directory"
}

// ExpandHome expands a leading ~ or $HOME in a rule about file paths.
func ExpandHome(r Rule, home string) Rule {
	if !pathAction(NormalizeAction(r.Action)) {
		return r
	}
	for _, prefix := range []string{"~", "$HOME"} {
		rest, ok := strings.CutPrefix(r.Resource, prefix)
		if ok && (rest == "" || rest[0] == '/') {
			r.Resource = home + rest
			break
		}
	}
	return r
}

// matches reports whether r covers the action, which is already normalized,
// on the resource.
func (r Rule) matches(action, resource string) bool {
	ignoreCase := runtime.GOOS == "darwin" && pathAction(action)
	return Match(action, r.Action, false) && Match(resource, r.Resource, ignoreCase)
}

// severity orders effects.
func severity(effect string) int {
	switch effect {
	case Allow:
		return 0
	case Deny:
		return 2
	}
	return 1
}

// known is effect, or ask when it is none of the three.
func known(effect string) string {
	if effect == Allow || effect == Deny {
		return effect
	}
	return Ask
}

func normalized(rules []Rule) []Rule {
	out := make([]Rule, len(rules))
	for i, r := range rules {
		r.Action, r.Effect = NormalizeAction(r.Action), known(r.Effect)
		out[i] = r
	}
	return out
}

// FromMap turns an action-to-effect map into rules, sorted by key. Invalid
// effects are ignored; of two keys for one action the stricter applies.
// Temporary: it goes when config reads rules in file order.
func FromMap(m map[string]string) []Rule {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []Rule
	at := map[string]int{}
	for _, k := range keys {
		e := m[k]
		if e != Allow && e != Ask && e != Deny {
			continue
		}
		r := Rule{Action: NormalizeAction(k), Resource: "*", Effect: e}
		i, ok := at[r.Action]
		switch {
		case !ok:
			at[r.Action] = len(out)
			out = append(out, r)
		case severity(e) > severity(out[i].Effect):
			out[i] = r
		}
	}
	return out
}
