package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode"

	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

// rulesOf is RulesFrom as "action resource effect" lines.
func rulesOf(t *testing.T, obj string) []string {
	t.Helper()
	rs, err := RulesFrom("f.json", []byte(obj))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rs {
		if r.Source != "f.json" {
			t.Errorf("source = %q", r.Source)
		}
	}
	return lines(rs)
}

func lines(rs []permission.Rule) []string {
	out := []string{}
	for _, r := range rs {
		out = append(out, r.Action+" | "+r.Resource+" | "+r.Effect)
	}
	return out
}

func wantLines(t *testing.T, got []string, want ...string) {
	t.Helper()
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// decided is the effect of one call under the loaded rules, in auto mode.
func decided(set permission.Set, action, resource string) string {
	return permission.NewRules(nil, set, nil).Decide(
		permission.Request{Action: action, Resources: []string{resource}}).Effect
}

func wantEffect(t *testing.T, set permission.Set, action, resource, want string) {
	t.Helper()
	if got := decided(set, action, resource); got != want {
		t.Errorf("%s %q: got %s want %s", action, resource, got, want)
	}
}

func loadSet(t *testing.T, o LoadOptions) permission.Set {
	t.Helper()
	cfg, _, err := LoadAll(o)
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Permissions
}

func TestRulesOrder(t *testing.T) {
	wantLines(t, rulesOf(t, `{"permission":{"bash":{"*":"ask","rm *":"deny","git *":"allow"}}}`),
		"shell | * | ask", "shell | rm * | deny", "shell | git * | allow")
	// Whatever their order in the file: tools, permission, permissions.
	wantLines(t, rulesOf(t, `{
		// comments and trailing commas are fine
		"permissions": [{"action": "read", "resource": "z", "effect": "deny"},
			{"action": "a", "resource": "b", "effect": "ask"}],
		"permission": {"webfetch": "ask", "*": "allow", "grep": {"x": "deny"}},
		"tools": {"write": false, "glob": true},
	}`),
		"edit | * | deny", "glob | * | allow",
		"webfetch | * | ask", "* | * | allow", "grep | x | deny",
		"read | z | deny", "a | b | ask")
	wantLines(t, rulesOf(t, `{"model": "x"}`))
	wantLines(t, rulesOf(t, `null`))
}

func TestRulesNormalizeNames(t *testing.T) {
	wantLines(t, rulesOf(t, `{
		"tools": {"bash": true, "patch": false},
		"permission": {"write": "ask", "apply_patch": {"x": "deny"}, "task": "deny", "mcp_x": "ask"},
		"permissions": [{"action": "bash", "resource": "rm *", "effect": "deny"},
			{"action": "gh_*", "resource": "*", "effect": "ask"}]}`),
		"shell | * | allow", "edit | * | deny",
		"edit | * | ask", "edit | x | deny", "subagent | * | deny", "mcp_x | * | ask",
		"shell | rm * | deny", "gh_* | * | ask")
}

// Env references and the home directory expand in rules; ~ only in those
// about paths.
func TestRulesExpand(t *testing.T) {
	t.Setenv("HOME", "/h")
	t.Setenv("EFFECT", "deny")
	t.Setenv("DIR", "secret")
	wantLines(t, rulesOf(t, `{
		"permission": {"read": {"~/{env:DIR}/*": "{env:EFFECT}"}, "bash": {"~/x *": "ask"}},
		"permissions": [{"action": "edit", "resource": "$HOME/{env:DIR}", "effect": "{env:EFFECT}"}]}`),
		"read | /h/secret/* | deny", "shell | ~/x * | ask", "edit | /h/secret | deny")
}

// Spec case 3: "deny" used to leave read allowed.
func TestBareStringCoversRead(t *testing.T) {
	wantLines(t, rulesOf(t, `{"permission": "deny"}`), "* | * | deny")
	o, _ := srcEnv(t, `{"permission": "deny"}`, "")
	set := loadSet(t, o)
	for _, a := range []string{"read", "edit", "shell", "srv_tool"} {
		wantEffect(t, set, a, "x", permission.Deny)
	}
}

// Spec case 1: the permissions list used to be ignored.
func TestV2PermissionsDeny(t *testing.T) {
	o, _ := srcEnv(t, `{"permissions": [{"action": "shell", "resource": "rm *", "effect": "deny"}]}`, "")
	set := loadSet(t, o)
	wantEffect(t, set, "shell", "rm x", permission.Deny)
	wantEffect(t, set, "shell", "ls", permission.Allow)
}

// Spec case 2: patterned maps used to be ignored.
func TestPatternMap(t *testing.T) {
	o, _ := srcEnv(t, `{"permission": {"bash": {"rm *": "deny", "git *": "ask"}}}`, "")
	set := loadSet(t, o)
	wantEffect(t, set, "shell", "rm x", permission.Deny)
	wantEffect(t, set, "shell", "git push", permission.Ask)
	wantEffect(t, set, "shell", "ls", permission.Allow)
}

func TestMalformedRuleIsFatal(t *testing.T) {
	for _, c := range []struct{ obj, key string }{
		{`{"permission": "alow"}`, "permission"},
		{`{"permission": 3}`, "permission"},
		{`{"permission": null}`, "permission"},
		{`{"permission": ["deny"]}`, "permission"},
		{`{"permission": {"bash": "alow"}}`, "permission.bash"},
		{`{"permission": {"bash": 3}}`, "permission.bash"},
		{`{"permission": {"bash": ["deny"]}}`, "permission.bash"},
		{`{"permission": {"bash": {"rm *": "Deny"}}}`, "permission.bash.rm *"},
		{`{"permission": {"bash": {"rm *": true}}}`, "permission.bash.rm *"},
		{`{"permissions": {}}`, "permissions"},
		{`{"permissions": ["deny"]}`, "permissions[0]"},
		{`{"permissions": [{"action": "a", "effect": "deny"}]}`, "permissions[0].resource"},
		{`{"permissions": [{"action": "a", "resource": "*", "effect": "deny"}, {"resource": "x", "effect": "deny"}]}`, "permissions[1].action"},
		{`{"permissions": [{"action": 1, "resource": "x", "effect": "deny"}]}`, "permissions[0].action"},
		{`{"permissions": [{"action": "a", "resource": "x"}]}`, "permissions[0].effect"},
		{`{"permissions": [{"action": "a", "resource": "x", "effect": "no"}]}`, "permissions[0].effect"},
		{`{"tools": []}`, "tools"},
		{`{"tools": {"bash": "deny"}}`, "tools.bash"},
	} {
		_, err := RulesFrom("f.json", []byte(c.obj))
		var re *permission.RuleError
		if !errors.As(err, &re) || re.File != "f.json" || re.Key != c.key || re.Line != 1 {
			t.Errorf("%s: err = %#v, want key %s", c.obj, err, c.key)
		}
		// Every file is checked, and the same in each place.
		for i, name := range []string{"opencode.json", "springcode.json"} {
			o, _ := srcEnv(t, "", "")
			path := filepath.Join(o.ProjectDir, name)
			writeFile(t, path, c.obj)
			if _, _, err := LoadAll(o); !errors.As(err, &re) || re.File != path || re.Key != c.key {
				t.Errorf("%s in project file %d: err = %v", c.obj, i, err)
			}
			o, _ = srcEnv(t, "", c.obj)
			if _, _, err := LoadAll(o); !errors.As(err, &re) || re.File != o.SpringGlobal || re.Key != c.key {
				t.Errorf("%s in the global springcode file: err = %v", c.obj, err)
			}
		}
	}
	_, err := RulesFrom("f.json", []byte("{\n  // x\n  \"permission\": {\n    \"bash\": {\n      \"rm *\": \"dney\"\n    }\n  }\n}"))
	var re *permission.RuleError
	if !errors.As(err, &re) || re.Line != 5 {
		t.Errorf("err = %v, want line 5", err)
	}
}

// edit and write are one action: in a springcode file the stricter of the
// two strings applies, where the later one stands.
func TestSpringEditWriteStricter(t *testing.T) {
	for _, obj := range []string{
		`{"permission": {"edit": "deny", "*": "ask", "write": "allow"}}`,
		`{"permission": {"write": "deny", "*": "ask", "edit": "allow"}}`,
	} {
		o, _ := srcEnv(t, "", "")
		writeFile(t, filepath.Join(o.ProjectDir, "springcode.json"), obj)
		wantLines(t, lines(loadSet(t, o).Project), "* | * | ask", "edit | * | deny")

		o, _ = srcEnv(t, "", obj)
		set := loadSet(t, o)
		wantLines(t, lines(set.Global), "* | * | ask", "edit | * | deny")
		if len(set.Switches) != 0 {
			t.Errorf("%s: switches %v", obj, set.Switches)
		}
	}
	// The merged rule is a switch when it is no deny.
	for _, obj := range []string{
		`{"permission": {"edit": "ask", "*": "deny", "write": "allow"}}`,
		`{"permission": {"write": "ask", "*": "deny", "edit": "allow"}}`,
	} {
		o, _ := srcEnv(t, "", obj)
		set := loadSet(t, o)
		wantLines(t, lines(set.Global), "* | * | deny")
		if sw := set.Switches["edit"]; len(set.Switches) != 1 || sw.Effect != permission.Ask {
			t.Errorf("%s: switches %v", obj, set.Switches)
		}
	}
	// An opencode file keeps opencode's order.
	o, _ := srcEnv(t, `{"permission": {"edit": "deny", "write": "allow"}}`, "")
	wantLines(t, lines(loadSet(t, o).Global), "edit | * | deny", "edit | * | allow")
	// Only string values pair up.
	o, _ = srcEnv(t, "", "")
	writeFile(t, filepath.Join(o.ProjectDir, "springcode.json"), `{"permission": {"edit": {"a": "deny"}, "write": "allow"}}`)
	wantLines(t, lines(loadSet(t, o).Project), "edit | a | deny", "edit | * | allow")
}

func TestSpringGlobalSwitches(t *testing.T) {
	o, _ := srcEnv(t, "", `{
		"tools": {"glob": false},
		"permission": {"*": "ask", "bash": {"*": "allow", "rm *": "deny"}, "task": "ask", "gh_*": "ask"},
		"permissions": [{"action": "grep", "resource": "*", "effect": "ask"}]}`)
	set := loadSet(t, o)
	wantLines(t, lines(set.Global), "glob | * | deny", "* | * | ask", "shell | rm * | deny", "gh_* | * | ask", "grep | * | ask")
	want := map[string]permission.Rule{
		"shell":    {Action: "shell", Resource: "*", Effect: "allow", Source: o.SpringGlobal},
		"subagent": {Action: "subagent", Resource: "*", Effect: "ask", Source: o.SpringGlobal},
	}
	if !reflect.DeepEqual(set.Switches, want) || len(set.Locked) != 0 {
		t.Errorf("switches = %v, locked %v", set.Switches, set.Locked)
	}

	// These are no switches: they stay in file order.
	for obj, want := range map[string][]string{
		`{"permission": "ask"}`:                                     {"* | * | ask"},
		`{"permission": {"*": {"*": "ask", "x": "deny"}}}`:          {"* | * | ask", "* | x | deny"},
		`{"permission": {"bash": "deny"}}`:                          {"shell | * | deny"},
		`{"permission": {"bash": {"*": "deny", "git *": "allow"}}}`: {"shell | * | deny", "shell | git * | allow"},
		`{"permission": {"bash": {"git *": "allow", "*": "ask"}}}`:  {"shell | git * | allow", "shell | * | ask"},
		`{"permission": {"bash": {"*": "allow", "**": "deny"}}}`:    {"shell | * | allow", "shell | ** | deny"},
		`{"permission": {"bash": {"**": "allow"}}}`:                 {"shell | ** | allow"},
		`{"permission": {"bash": "allow", "*": "ask"}}`:             {"shell | * | allow", "* | * | ask"},
		`{"permission": {"gh_search": "allow", "gh_*": "ask"}}`:     {"gh_search | * | allow", "gh_* | * | ask"},
		`{"permission": {"gh_?": "allow"}}`:                         {"gh_? | * | allow"},
		`{"permission": {"shell": "deny", "bash": "allow"}}`:        {"shell | * | deny"},
		`{"permission": {"bash": "deny", "shell": "ask"}}`:          {"shell | * | deny"},
	} {
		o, _ := srcEnv(t, "", obj)
		set := loadSet(t, o)
		wantLines(t, lines(set.Global), want...)
		if len(set.Switches) != 0 {
			t.Errorf("%s: switches %v", obj, set.Switches)
		}
	}
	// Two names of one action make one switch, the stricter.
	o, _ = srcEnv(t, "", `{"permission": {"shell": "ask", "bash": "allow"}}`)
	set = loadSet(t, o)
	if sw := set.Switches["shell"]; len(set.Switches) != 1 || len(set.Global) != 0 || sw.Effect != permission.Ask {
		t.Errorf("%+v", set)
	}

	// A project springcode file has no switches.
	o, _ = srcEnv(t, "", "")
	writeFile(t, filepath.Join(o.ProjectDir, "springcode.jsonc"), `{"permission": {"bash": "deny"}}`)
	if set = loadSet(t, o); len(set.Switches) != 0 {
		t.Errorf("switches = %v", set.Switches)
	}
	wantLines(t, lines(set.Project), "shell | * | deny")
}

// The permissions list comes after permission in its file, so a rule there
// for a whole action keeps what permission says of it from being a switch.
func TestPermissionsListBeatsSwitch(t *testing.T) {
	for _, action := range []string{"shell", "bash", "*", "sh*"} {
		for _, resource := range []string{"*", "**"} {
			o, _ := srcEnv(t, `{"permission": {"bash": "ask"}}`, `{
				"permissions": [{"action": "`+action+`", "resource": "`+resource+`", "effect": "deny"}],
				"permission": {"bash": "allow", "task": {"*": "ask", "x": "ask"}}}`)
			set := loadSet(t, o)
			wantEffect(t, set, "shell", "ls", permission.Deny)
			if _, ok := set.Switches["shell"]; ok || set.Locked["shell"].Source != o.SpringGlobal {
				t.Errorf("%s %s: %+v", action, resource, set)
			}
			if _, ok := set.Switches["subagent"]; ok == (action == "*") {
				t.Errorf("%s: switches %v", action, set.Switches)
			}
		}
	}
	// What is not a switch stays in file order.
	o, _ := srcEnv(t, "", `{
		"tools": {"bash": false},
		"permission": {"bash": {"a": "ask", "*": "allow", "b": "deny"}},
		"permissions": [{"action": "shell", "resource": "*", "effect": "ask"}]}`)
	wantLines(t, lines(loadSet(t, o).Global),
		"shell | * | deny", "shell | a | ask", "shell | * | allow", "shell | b | deny", "shell | * | ask")
	// Nor does a list rule for one of the actions a pattern covers lose.
	o, _ = srcEnv(t, "", `{"permission": {"gh_*": "deny"},
		"permissions": [{"action": "gh_search", "resource": "*", "effect": "allow"}]}`)
	set := loadSet(t, o)
	wantEffect(t, set, "gh_search", "*", permission.Allow)
	wantEffect(t, set, "gh_other", "*", permission.Deny)

	// Patterned list rules, tools, and earlier files leave the switch.
	o, _ = srcEnv(t, `{"permissions": [{"action": "*", "resource": "*", "effect": "deny"}]}`, `{
		"tools": {"bash": false},
		"permission": {"bash": "allow"},
		"permissions": [{"action": "shell", "resource": "rm *", "effect": "deny"}]}`)
	set = loadSet(t, o)
	wantEffect(t, set, "shell", "ls", permission.Allow)
	wantEffect(t, set, "shell", "rm x", permission.Deny)
	if set.Switches["shell"].Effect != permission.Allow || len(set.Locked) != 0 {
		t.Errorf("%+v", set)
	}
}

// The same content decides the same as the only file, whether opencode's
// global one or springcode's.
func TestSwitchesKeepFileOrder(t *testing.T) {
	for _, obj := range []string{
		`{"permission": {"bash": "allow", "*": "deny"}}`,
		`{"permission": {"gh_search": "allow", "gh_*": "deny"}}`,
		`{"permission": {"bash": {"*": "allow", "**": "deny"}}}`,
		`{"permission": {"bash": {"*": "deny", "git *": "allow"}}}`,
		`{"permission": {"bash": {"git *": "allow", "*": "ask"}}}`,
		`{"permission": {"bash": {"git *": "allow", "*": "deny"}}}`,
		`{"permission": {"bash": {"rm *": "deny"}}}`,
		`{"permission": {"bash": {"*": "allow", "rm *": "deny"}}}`,
		`{"permission": {"bash": {"rm *": "deny", "*": "allow"}}}`,
		`{"permission": {"bash": {"*": "ask", "git *": "allow", "**": "ask", "rm *": "deny"}}}`,
		`{"permission": {"bash": {"* *": "allow"}, "edit": {"**": "ask"}}}`,
		`{"permission": {"bash": "deny"}}`,
		`{"permission": {"bash": "allow", "bash*": "deny", "sh*": "deny"}}`,
		`{"permission": {"bash": "ask", "*": {"rm *": "deny"}}}`,
		`{"permission": {"*": "deny", "bash": "allow", "edit": {"*": "ask", "src/*": "deny"}}}`,
		`{"permission": {"*": "allow", "gh_*": "deny", "gh_search": "ask"}}`,
		`{"permission": {"gh_*": "allow", "gh_search": "deny"}}`,
		`{"permission": {"gh_?earch": "ask", "*": "allow", "task": "ask"}}`,
		`{"permission": {"read": "deny", "edit": "ask", "webfetch": "allow"}}`,
		`{"permission": {"read": {"*": "allow", "*.env": "deny"}, "write": {"*": "ask", "src/*": "allow"}}}`,
		`{"permission": "ask"}`,
		`{"permission": {"read": "allow", "*": {"*": "ask", "rm *": "deny"}}}`,
		`{"permission": {"*": {"*": "ask", "rm *": "deny"}, "read": "allow"}}`,
		`{"permission": {"*": {"rm *": "deny"}, "bash": "allow"}}`,
		`{"permission": {"*": {"git *": "allow"}, "bash": "ask"}}`,
		`{"permission": {"shell": {"rm *": "deny"}, "bash": "allow"}}`,
		`{"permission": {"sh*": {"git *": "allow"}, "bash": {"*": "ask", "rm *": "deny"}}}`,
		`{"tools": {"bash": false, "gh_*": false}, "permission": {"bash": "allow", "gh_search": "ask"}}`,
		`{"tools": {"*": false}, "permission": {"bash": {"*": "ask", "rm *": "deny"}}}`,
		`{"permission": {"bash": "allow"}, "permissions": [{"action": "shell", "resource": "*", "effect": "deny"}]}`,
		`{"permission": {"bash": "allow"}, "permissions": [{"action": "*", "resource": "**", "effect": "deny"}]}`,
		`{"permission": {"bash": {"*": "allow", "git *": "ask"}}, "permissions": [{"action": "sh*", "resource": "*", "effect": "ask"}]}`,
		`{"permission": {"bash": "allow", "gh_*": "deny"}, "permissions": [
			{"action": "shell", "resource": "rm *", "effect": "deny"}, {"action": "gh_search", "resource": "*", "effect": "allow"}]}`,
		`{"permissions": [{"action": "*", "resource": "*", "effect": "ask"}, {"action": "edit", "resource": "src/*", "effect": "deny"}]}`,
	} {
		o, _ := srcEnv(t, obj, "")
		oc := permission.NewRules(nil, loadSet(t, o), nil)
		o, _ = srcEnv(t, "", obj)
		sp := permission.NewRules(nil, loadSet(t, o), nil)
		for _, manual := range []bool{false, true} {
			oc.Mode().SetManual(manual)
			sp.Mode().SetManual(manual)
			for _, action := range []string{"shell", "bash*", "edit", "write", "read", "subagent", "webfetch", "gh_search", "gh_other", "x"} {
				for _, res := range []string{"", "*", "ls", "git x", "rm x", "a", "src/b", ".env"} {
					for _, q := range []permission.Request{{}, {DenyOnly: true}, {Inner: true}} {
						q.Action, q.Resources = action, []string{res}
						if a, b := oc.Decide(q).Effect, sp.Decide(q).Effect; a != b {
							t.Errorf("%s\n%+v manual %v: opencode %s, springcode %s", obj, q, manual, a, b)
						}
					}
				}
			}
		}
	}
	// The rows that were wrong.
	for _, c := range []struct{ obj, action, resource, want string }{
		{`{"permission": {"bash": "allow", "*": "deny"}}`, "shell", "ls", permission.Deny},
		{`{"permission": {"gh_search": "allow", "gh_*": "deny"}}`, "gh_search", "*", permission.Deny},
		{`{"permission": {"bash": {"*": "allow", "**": "deny"}}}`, "shell", "ls", permission.Deny},
		{`{"permission": {"bash": {"*": "deny", "git *": "allow"}}}`, "shell", "git x", permission.Allow},
		{`{"permission": {"bash": {"*": "deny", "git *": "allow"}}}`, "shell", "ls", permission.Deny},
		{`{"permission": {"bash": {"git *": "allow", "*": "ask"}}}`, "shell", "git x", permission.Ask},
	} {
		o, _ := srcEnv(t, "", c.obj)
		wantEffect(t, loadSet(t, o), c.action, c.resource, c.want)
	}
}

// looser reports whether effect a is looser than both b and c.
func looser(a, b, c string) bool { return stricter(b, a) && stricter(c, a) }

// genValues are the values the generated tests give a key.
var genValues = []string{`"allow"`, `"ask"`, `"deny"`, `{"*":"ask","rm *":"deny"}`, `{"rm *":"deny","*":"allow"}`, `{"git *":"allow"}`,
	`{"git *":"allow","*":"deny"}`, `{"git *":"allow","*":"ask"}`}

// genRequests are the requests the generated tests compare.
func genRequests() (reqs []permission.Request) {
	for _, action := range []string{"shell", "read", "edit"} {
		for _, res := range []string{"rm x", "git x", "ls", "a"} {
			reqs = append(reqs, permission.Request{Action: action, Resources: []string{res}})
		}
	}
	return reqs
}

// generator checks generated permission objects.
type generator struct {
	t       *testing.T
	reqs    []permission.Request
	failed  int
	toggled int // the changes of a row checked
}

func (g *generator) fail(format string, args ...any) {
	g.t.Helper()
	if g.failed++; g.failed > 20 {
		g.t.FailNow()
	}
	g.t.Errorf(format, args...)
}

// decide gives the effects of the requests, after changing action's row to
// effect unless action is "".
func (g *generator) decide(set permission.Set, action, effect string) (out []string) {
	rules := permission.NewRules(nil, set, nil)
	if action != "" {
		rules.SetSwitch(action, effect)
	}
	for _, q := range g.reqs {
		out = append(out, rules.Decide(q).Effect)
	}
	return out
}

// spring reads obj as the global springcode file after one with the rules
// earlier.
func (g *generator) spring(earlier []permission.Rule, obj []byte) permission.Set {
	r := ruleReader{file: "springcode.jsonc", spring: true, switches: true}
	if err := r.read(obj); err != nil {
		g.t.Fatal(err)
	}
	set := permission.Set{Switches: map[string]permission.Rule{}}
	set.Locked = r.takeSwitches(set.Switches, earlier)
	set.Global = append(append(set.Global, earlier...), r.rules...)
	return set
}

// opencode reads obj as the global opencode file.
func (g *generator) opencode(obj string) []permission.Rule {
	rules, err := RulesFrom("opencode.jsonc", []byte(obj))
	if err != nil {
		g.t.Fatal(err)
	}
	return rules
}

// toggle checks that the unlocked rows of actions change safely: in the
// session and after a restart the action has the new effect, nothing is
// looser than it was and than the new effect, and no other action changes.
func (g *generator) toggle(note string, earlier []permission.Rule, obj []byte, actions []string) {
	set := g.spring(earlier, obj)
	before := g.decide(set, "", "")
	for _, action := range actions {
		if _, locked := set.Locked[action]; locked {
			continue
		}
		for _, effect := range []string{permission.Allow, permission.Ask, permission.Deny} {
			g.toggled++
			v, err := hujson.Parse(obj)
			if err != nil {
				g.t.Fatal(err)
			}
			if err := SetSwitch(&v, action, effect); err != nil {
				g.t.Fatal(err)
			}
			for when, after := range map[string][]string{
				"in the session":  g.decide(set, action, effect),
				"after a restart": g.decide(g.spring(earlier, v.Pack()), "", ""),
			} {
				for i, q := range g.reqs {
					if q.Action != action && after[i] != before[i] || looser(after[i], before[i], effect) ||
						q.Action == action && q.Resources[0] == "ls" && after[i] != effect {
						g.fail("%s%s, %s set to %s, %s: %s %v was %s, is %s", note, obj, action, effect, when, q.Action, q.Resources, before[i], after[i])
					}
				}
			}
		}
	}
}

// genObjects calls leaf with the members of every object of n of the keys,
// in every order, and whether each key's value is a string.
func genObjects(keys, values []string, n int, leaf func(members string, strs map[string]bool)) {
	strs := map[string]bool{}
	var build func(members string)
	build = func(members string) {
		if len(strs) == n {
			leaf(members, strs)
			return
		}
		for _, k := range keys {
			if _, used := strs[k]; used {
				continue
			}
			for _, v := range values {
				next := `"` + k + `":` + v
				if members != "" {
					next = members + "," + next
				}
				strs[k] = v[0] == '"'
				build(next)
			}
			delete(strs, k)
		}
	}
	build("")
}

// Small permission objects, with and without a permissions rule: the same
// decisions as from an opencode file, and an unlocked row changes safely.
func TestSwitchesKeepFileOrderGenerated(t *testing.T) {
	lists := []string{
		``,
		`{"action":"shell","resource":"*","effect":"deny"}`,
		`{"action":"*","resource":"**","effect":"ask"}`,
		`{"action":"shell","resource":"rm *","effect":"deny"}`,
	}
	g := &generator{t: t, reqs: genRequests()}
	check := func(members, list string, strs map[string]bool, actions []string) {
		obj := `{"permission":{` + members + `},"permissions":[` + list + `]}`
		// Two strings for one action: the stricter, in springcode files only.
		if !(strs["bash"] && strs["shell"]) && !(strs["edit"] && strs["write"]) {
			got := g.decide(g.spring(nil, []byte(obj)), "", "")
			for i, e := range g.decide(permission.Set{Global: g.opencode(obj)}, "", "") {
				if e != got[i] {
					g.fail("%s %s %v: opencode %s, springcode %s", obj, g.reqs[i].Action, g.reqs[i].Resources, e, got[i])
				}
			}
		}
		g.toggle("", nil, []byte(obj), actions)
	}
	for n := 0; n <= 2; n++ {
		genObjects([]string{"*", "bash", "shell", "sh*", "read", "edit", "write"}, genValues, n, func(m string, strs map[string]bool) {
			for _, list := range lists {
				check(m, list, strs, SwitchActions)
			}
		})
	}
	for _, c := range []struct{ keys, actions []string }{
		{[]string{"*", "bash", "shell", "sh*"}, []string{"shell"}},
		{[]string{"*", "edit", "write"}, []string{"edit"}},
	} {
		i := 0
		genObjects(c.keys, genValues, 3, func(m string, strs map[string]bool) {
			i++
			check(m, lists[i%2*3], strs, c.actions) // without, or with the patterned rule
		})
	}
	if g.toggled < 10000 {
		t.Errorf("only %d changes checked", g.toggled)
	}
}

// An unlocked row changes safely over an opencode file too.
func TestTogglesOverEarlierFileGenerated(t *testing.T) {
	g := &generator{t: t, reqs: genRequests()}
	both := func(v string) string { return `{"permission":{"bash":` + v + `,"edit":` + v + `}}` }
	values := append([]string{`{"*":"allow"}`, `{"*":"ask"}`, `{"*":"deny"}`}, genValues...)
	for _, oc := range []string{
		`{}`, both(`{"git *":"allow"}`), both(`{"git *":"ask"}`), both(`{"rm *":"deny"}`),
		both(`{"git *":"allow","*":"deny"}`), `{"permission":{"*":{"git *":"allow"}}}`,
	} {
		earlier := g.opencode(oc)
		for n := 0; n <= 2; n++ {
			// Not mixed: the names of one action don't touch the other.
			for _, keys := range [][]string{{"*", "bash", "shell"}, {"*", "edit", "write"}} {
				genObjects(keys, values, n, func(m string, _ map[string]bool) {
					g.toggle(oc+" then ", earlier, []byte(`{"permission":{`+m+`}}`), SwitchActions)
				})
			}
		}
	}
	if g.toggled < 10000 {
		t.Errorf("only %d changes checked", g.toggled)
	}
}

// A rule of the springcode file that the row would replace holds back the
// patterned allows of the opencode file, so the row is locked.
func TestLockedByEarlierFile(t *testing.T) {
	for _, c := range []struct {
		oc, sp string
		want   bool
	}{
		{`{"permission": {"bash": {"git *": "allow"}}}`, `{"permission": {"bash": "deny"}}`, true},
		{`{"permission": {"bash": {"*": "ask", "git *": "allow"}}}`, `{"permission": {"shell": {"*": "deny"}}}`, true},
		{`{"permission": {"bash": {"git *": "allow"}}}`, `{"permission": {"bash": "ask", "shell": {"*": "ask"}}}`, true},
		{`{"permission": {"bash": {"git *": "allow"}}}`, `{"permission": {"bash": "deny", "shell": {"*": "ask"}}}`, true},
		{`{"permission": {"bash": {"git *": "allow"}}}`, `{"permission": {"bash": "allow", "shell": {"*": "ask"}}}`, true},
		{`{"permission": {"*": {"git *": "allow"}}}`, `{"permission": {"bash": "deny"}}`, true},
		// The row already allows git.
		{`{"permission": {"bash": {"git *": "allow"}}}`, `{"permission": {"bash": "ask", "shell": {"*": "allow"}}}`, false},
		{`{"permission": {"bash": {"git *": "ask"}}}`, `{"permission": {"bash": "deny"}}`, false},
		{``, `{"permission": {"bash": "ask", "shell": {"*": "ask"}}}`, false},
		{`{"permission": {"bash": {"git *": "allow", "*": "ask"}}}`, `{"permission": {"bash": "deny"}}`, false},
		{`{"permission": {"bash": {"git *": "deny"}}}`, `{"permission": {"bash": "deny"}}`, false},
		{`{"permission": {"bash": {"git *": "allow"}}}`, `{"permission": {"bash": "ask"}}`, false},
		{`{"permission": {"bash": {"git *": "allow"}}}`, `{"permission": {"*": "ask", "bash": "deny"}}`, false},
		{`{"permission": {"bash": {"git *": "allow"}}}`, `{"tools": {"bash": false}}`, false},
		{`{"permission": {"bash": {"git *": "allow"}}}`, `{"tools": {"bash": false}, "permission": {"bash": "deny"}}`, false},
		{`{"permission": {"webfetch": {"git *": "allow"}}}`, `{"permission": {"bash": "deny"}}`, false},
	} {
		for _, action := range SwitchActions {
			oc, sp := c.oc, c.sp
			if action == "edit" {
				names := strings.NewReplacer(`"bash"`, `"edit"`, `"shell"`, `"write"`)
				oc, sp = names.Replace(oc), names.Replace(sp)
			}
			for _, effect := range []string{permission.Allow, permission.Ask, permission.Deny} {
				o, _ := srcEnv(t, oc, sp)
				set := loadSet(t, o)
				if _, got := set.Locked[action]; got != c.want {
					t.Errorf("%s then %s: locked %v", oc, sp, got)
				}
				if c.want {
					continue
				}
				if err := SaveSpring(o.SpringGlobal, func(v *hujson.Value) error { return SetSwitch(v, action, effect) }); err != nil {
					t.Fatal(err)
				}
				session := permission.NewRules(nil, set, nil)
				session.SetSwitch(action, effect)
				saved := permission.NewRules(nil, loadSet(t, o), nil)
				for _, res := range []string{"git x", "ls"} {
					q := permission.Request{Action: action, Resources: []string{res}}
					before := decided(set, action, res)
					for when, after := range map[string]string{"in the session": session.Decide(q).Effect, "after a restart": saved.Decide(q).Effect} {
						if looser(after, before, effect) {
							t.Errorf("%s then %s: %q was %s, set to %s, is %s %s", oc, sp, res, before, effect, after, when)
						}
					}
				}
			}
		}
	}
}

// An earlier pattern from another key keeps an action from having a switch,
// which would be below it.
func TestNoSwitchAfterPatterns(t *testing.T) {
	for _, obj := range []string{
		`{"permission": {"*": {"rm *": "deny"}, "bash": "allow"}}`,
		`{"permission": {"sh*": {"rm *": "deny"}, "bash": {"*": "allow", "git *": "ask"}}}`,
		`{"permission": {"shell": {"rm *": "deny"}, "bash": "allow"}}`,
	} {
		o, _ := srcEnv(t, "", obj)
		set := loadSet(t, o)
		wantEffect(t, set, "shell", "rm x", permission.Allow) // in file order
		if len(set.Switches) != 0 || set.Locked["shell"].Source != o.SpringGlobal {
			t.Errorf("%s: %+v", obj, set)
		}
	}
	// Later patterns and other actions' leave the switch.
	for _, obj := range []string{
		`{"permission": {"bash": "allow", "*": {"rm *": "deny"}}}`,
		`{"permission": {"edit": {"rm *": "deny"}, "bash": "allow"}}`,
	} {
		o, _ := srcEnv(t, "", obj)
		set := loadSet(t, o)
		if _, locked := set.Locked["shell"]; locked || set.Switches["shell"].Effect != permission.Allow {
			t.Errorf("%s: %+v", obj, set)
		}
	}
}

// An action is locked when a rule of the file keeps SetSwitch from setting
// it, or an earlier pattern would be cancelled.
func TestLocked(t *testing.T) {
	for _, c := range []struct {
		obj, action string
		want        bool
	}{
		{`{"permission": {"bash": "allow", "*": "deny"}}`, "shell", true},
		{`{"permission": {"bash": "deny", "*": "allow"}}`, "shell", true},
		{`{"permission": {"bash": {}, "sh*": "allow"}}`, "shell", true},
		{`{"permission": {"bash": {"*": "allow", "**": "deny"}}}`, "shell", true},
		{`{"permission": {"bash": {"**": "deny"}}}`, "shell", true},
		{`{"permission": {"bash": "deny", "*": "ask", "shell": "allow"}}`, "shell", true},
		{`{"permissions": [{"action": "*", "resource": "*", "effect": "ask"}]}`, "shell", true},
		{`{"permission": {"*": {"rm *": "deny"}}}`, "shell", true},
		{`{"permission": {"bash": "ask", "*": {"rm *": "deny"}}}`, "edit", true},
		{`{"permission": {"shell": {"rm *": "deny"}}}`, "shell", true},
		{`{"permission": {"write": {"src/*": "deny"}, "edit": "ask"}}`, "edit", true},
		{`{"permission": {"bash": {"git *": "allow", "*": "deny"}}}`, "shell", true},
		{`{"permission": {"bash": {"git *": "allow", "*": "ask"}}}`, "shell", true},
		{`{"permission": {"bash": {"git *": "allow"}, "shell": "ask"}}`, "shell", true},
		{`{"permission": {"bash": {"git *": "allow"}, "shell": "deny"}}`, "shell", true},
		{`{"permission": {"bash": {"git *": "allow"}, "shell": {"*": "deny"}}}`, "shell", true},
		{`{"permission": {"edit": {"a": "allow"}, "write": "deny"}}`, "edit", true},
		{`{"permission": {"bash": "ask", "*": {"rm *": "deny"}}}`, "shell", false},
		{`{"permission": {"bash": {"rm *": "deny"}}}`, "shell", false},
		{`{"permission": {"gh_*": {"rm *": "deny"}}}`, "shell", false},
		{`{"permission": {"bash": "deny"}}`, "shell", false},
		{`{"permission": {"*": "deny", "bash": "allow"}}`, "shell", false},
		{`{"permission": {"*": "deny"}}`, "shell", false},
		{`{"permission": {"shell": "allow", "*": "deny"}}`, "shell", false}, // rewritten as bash, at the end
		{`{"permission": {"bash": "ask", "shell": "deny"}}`, "shell", false},
		{`{"permission": {"bash": {"*": "ask", "git *": "allow"}}}`, "shell", false},
		{`{"permission": {"bash": "allow", "edit": "deny"}}`, "shell", false},
	} {
		o, _ := srcEnv(t, "", c.obj)
		if _, got := loadSet(t, o).Locked[c.action]; got != c.want {
			t.Errorf("%s: locked %v", c.obj, got)
		}
		if c.want {
			continue
		}
		for _, effect := range []string{permission.Allow, permission.Ask, permission.Deny} {
			if err := SaveSpring(o.SpringGlobal, func(v *hujson.Value) error { return SetSwitch(v, c.action, effect) }); err != nil {
				t.Fatal(err)
			}
			if got := decided(loadSet(t, o), c.action, "ls"); got != effect {
				t.Errorf("%s: set to %s, then %s", c.obj, effect, got)
			}
		}
	}
}

func TestFileOrder(t *testing.T) {
	o, _ := srcEnv(t, `{"permission": {"bash": "deny"}}`, `{"permission": {"edit": {"a": "ask"}}}`)
	oc := filepath.Join(o.ProjectDir, "opencode.json")
	sp := filepath.Join(o.ProjectDir, "springcode.json")
	writeFile(t, oc, `{"permission": {"bash": "allow"}}`)
	writeFile(t, sp, `{"permission": {"bash": {"rm *": "ask"}}}`)
	set := loadSet(t, o)
	want := permission.Set{
		Global: []permission.Rule{
			{Action: "shell", Resource: "*", Effect: "deny", Source: o.OpencodeGlobal},
			{Action: "edit", Resource: "a", Effect: "ask", Source: o.SpringGlobal}},
		Project: []permission.Rule{
			{Action: "shell", Resource: "*", Effect: "allow", Source: oc},
			{Action: "shell", Resource: "rm *", Effect: "ask", Source: sp}},
		Switches: map[string]permission.Rule{},
	}
	if !reflect.DeepEqual(set, want) {
		t.Errorf("got  %+v\nwant %+v", set, want)
	}
	wantEffect(t, set, "shell", "ls", permission.Allow)
	wantEffect(t, set, "shell", "rm x", permission.Ask)

	o.Source = SourceOpencode
	if set = loadSet(t, o); len(set.Global) != 1 || len(set.Project) != 1 {
		t.Errorf("opencode only: %+v", set)
	}
	o.Source = SourceSpringcode
	if set = loadSet(t, o); len(set.Global) != 1 || set.Global[0].Action != "edit" || len(set.Project) != 1 {
		t.Errorf("springcode only: %+v", set)
	}
}

func TestSetSwitch(t *testing.T) {
	for _, c := range []struct{ in, action, effect, want string }{
		{`{}`, "shell", "deny", `{"permission":{"bash":"deny"}}`},
		{`{"permission": {"bash": "ask"}}`, "shell", "deny", `{"permission":{"bash":"deny"}}`},
		{`{"permission": {"shell": "ask", "x": "ask"}}`, "bash", "deny", `{"permission":{"x":"ask","bash":"deny"}}`},
		{`{"permission": {"edit": "ask", "write": "deny"}}`, "edit", "allow", `{"permission":{"edit":"allow"}}`},
		{`{"permission": {"write": "deny"}}`, "write", "allow", `{"permission":{"edit":"allow"}}`},
		{`{"permission": {"edit": {"a": "deny"}, "write": "deny"}}`, "edit", "ask", `{"permission":{"edit":{"*":"ask","a":"deny"}}}`},
		{`{"permission": {"write": {"a": "deny", "*": "deny"}}}`, "edit", "ask", `{"permission":{"write":{"a":"deny"},"edit":"ask"}}`},
		{`{"permission": {"bash": {}}}`, "shell", "ask", `{"permission":{"bash":{"*":"ask"}}}`},
		{`{"permission": {"bash": {"*": "deny"}}}`, "shell", "ask", `{"permission":{"bash":{"*":"ask"}}}`},
		{`{"permission": {"bash": {"a": "deny", "*": "deny", "b": "ask",}}}`, "shell", "ask", `{"permission":{"bash":{"*":"ask","a":"deny","b":"ask"}}}`},
		{`{"permission": "allow"}`, "shell", "deny", `{"permission":{"*":"allow","bash":"deny"}}`},
	} {
		v, err := hujson.Parse([]byte(c.in))
		if err != nil {
			t.Fatal(err)
		}
		if err := SetSwitch(&v, c.action, c.effect); err != nil {
			t.Fatal(err)
		}
		v.Minimize()
		if got := v.String(); got != c.want {
			t.Errorf("%s: got %s want %s", c.in, got, c.want)
		}
	}
}

func TestSetSwitchKeepsPatternsAndComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "springcode.jsonc")
	writeFile(t, path, `{
  "permission": {
    // commands
    "bash": { // in order
      // never
      "rm *": "deny", // really
      "git *": "allow", /* fine */
    }, // end
    "write": "ask", // w
    "edit": "deny"
  }
}
`)
	set := func(action, effect string) {
		t.Helper()
		if err := SaveSpring(path, func(v *hujson.Value) error { return SetSwitch(v, action, effect) }); err != nil {
			t.Fatal(err)
		}
	}
	read := func() string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	set("shell", "ask")
	want := `{
  "permission": {
    // commands
    "bash": { // in order
      "*": "ask",
      // never
      "rm *": "deny", // really
      "git *": "allow", /* fine */
    }, // end
    "write": "ask", // w
    "edit": "deny"
  }
}
`
	if got := read(); got != want {
		t.Errorf("got:\n%s", got)
	}
	set("shell", "deny")
	if got := read(); got != strings.Replace(want, `"*": "ask"`, `"*": "deny"`, 1) {
		t.Errorf("got:\n%s", got)
	}
	set("edit", "allow")
	got := read()
	for _, s := range []string{`"edit": "allow"`, "// commands", "// in order", "// never", "// really", "/* fine */", "// end", "// w"} {
		if !strings.Contains(got, s) {
			t.Errorf("%s is missing:\n%s", s, got)
		}
	}
	if strings.Contains(got, `"write"`) {
		t.Errorf("write kept:\n%s", got)
	}

	// What is saved is what the next start reads.
	set("edit", "deny")
	cfg, _, err := LoadAll(LoadOptions{SpringGlobal: path, ProjectDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	wantEffect(t, cfg.Permissions, "edit", "a", permission.Deny)
	wantEffect(t, cfg.Permissions, "shell", "ls", permission.Deny)

	// A name given twice can't be edited without losing one.
	twice := `{"permission": {"write": {"a": "deny"}, "write": "ask"}}`
	writeFile(t, path, twice)
	err = SaveSpring(path, func(v *hujson.Value) error { return SetSwitch(v, "edit", "ask") })
	if !errors.Is(err, ErrUnsafeEdit) || read() != twice {
		t.Errorf("err = %v, file %s", err, read())
	}

	// One-line objects, and a block comment across lines after the brace.
	for in, want := range map[string]string{
		`{"permission": {"bash": {"a": "ask"}}}`:                      `{"permission": {"bash": {"*": "deny", "a": "ask"}}}`,
		`{"permission": {"bash": { "a": "ask" }}}`:                    `{"permission": {"bash": { "*": "deny", "a": "ask" }}}`,
		"{\"permission\": {\"bash\": { /* x\n y */ \"a\": \"ask\"}}}": "",
	} {
		writeFile(t, path, in)
		set("shell", "deny")
		if got := read(); want != "" && got != want+"\n" {
			t.Errorf("got %s want %s", got, want)
		} else if strings.Contains(in, "/*") && !strings.Contains(got, "/* x\n y */") {
			t.Errorf("comment lost: %s", got)
		}
	}
}

// M1: a startup error never carries a control character of the file.
func TestErrorsCleanControlCharacters(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "open\x1b[2Jcode.json")
	_, err := RulesFrom(file, []byte(`{"permission": {"ba\u001b[31msh": {"rm *": "dney\u001b[2J"}}}`))
	if err == nil {
		t.Fatal("no error")
	}
	if strings.ContainsFunc(err.Error(), unicode.IsControl) {
		t.Errorf("%q", err.Error())
	}
	if !strings.Contains(err.Error(), "ba?[31msh") {
		t.Errorf("%q", err.Error())
	}
	e := (&SyntaxError{File: "a\x1b.json", Line: 2, Msg: "m\x07"}).Error()
	if strings.ContainsFunc(e, unicode.IsControl) {
		t.Errorf("%q", e)
	}
}

// M2: {file:} reads regular files up to 1 MB; a FIFO or /dev/zero is
// unreadable and never hangs.
func TestFileRefSpecialFiles(t *testing.T) {
	dir := t.TempDir()
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip(err)
	}
	big := filepath.Join(dir, "big")
	if err := os.WriteFile(big, make([]byte, 1<<20+1), 0o600); err != nil {
		t.Fatal(err)
	}
	small := filepath.Join(dir, "small")
	put(t, small, "deny\n")
	if err := os.Symlink(small, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(fifo, filepath.Join(dir, "fifolink")); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "opencode.json")
	for _, ref := range []string{fifo, "/dev/zero", big, "fifolink", dir} {
		done := make(chan error, 1)
		go func() {
			_, err := RulesFrom(file, []byte(`{"permission": {"bash": "{file:`+ref+`}"}}`))
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil || !strings.Contains(err.Error(), "cannot read") {
				t.Errorf("%s: %v", ref, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: hangs", ref)
		}
	}
	if rs, err := RulesFrom(file, []byte(`{"permission": {"bash": "{file:link}"}}`)); err != nil || len(rs) != 1 || rs[0].Effect != "deny" {
		t.Errorf("a link to a file: %v %v", rs, err)
	}
}

// Residual 2: an unreadable config path with a control character in its
// name gives an error without it, for a global file and a project file.
func TestReadErrorsCleanControlCharacters(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "a\x1b[2Jb.json")
	if err := os.Mkdir(bad, 0o755); err != nil { // reading a folder fails
		t.Fatal(err)
	}
	_, _, err := LoadAll(LoadOptions{OpencodeGlobal: bad, SpringGlobal: filepath.Join(dir, "sp.json"), ProjectDir: dir})
	if err == nil || strings.ContainsFunc(err.Error(), unicode.IsControl) {
		t.Errorf("global: %q", err)
	}
	proj := filepath.Join(dir, "p\x1b[2Jx")
	if err := os.MkdirAll(filepath.Join(proj, "opencode.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, _, err = LoadAll(LoadOptions{OpencodeGlobal: filepath.Join(dir, "o.json"), SpringGlobal: filepath.Join(dir, "sp.json"), ProjectDir: proj})
	if err == nil || strings.ContainsFunc(err.Error(), unicode.IsControl) {
		t.Errorf("project: %q", err)
	}
}
