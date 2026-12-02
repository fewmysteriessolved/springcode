package tool

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
)

// inProject is a project in <home>/p, the home folder set to <home>.
func inProject(t *testing.T) (c Context, home string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, "p")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return Context{Dir: dir, Project: project.Find(dir)}, home
}

func requests(t *testing.T, c Context, name string, args any) []permission.Request {
	t.Helper()
	reqs, err := requestsErr(c, name, args)
	if err != nil {
		t.Fatalf("%s %v: %v", name, args, err)
	}
	return reqs
}

func requestsErr(c Context, name string, args any) ([]permission.Request, error) {
	tl, _ := NewRegistry(Builtins()...).Get(name)
	b, _ := json.Marshal(args)
	return tl.Requests(c, b)
}

func same(t *testing.T, what string, got []permission.Request, want ...permission.Request) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}

func req(action string, resources ...string) permission.Request {
	return permission.Request{Action: action, Resources: resources}
}

func readDeny(resource string) permission.Request {
	return permission.Request{Action: "read", Resources: []string{resource}, DenyOnly: true}
}

// named is the requests for an action on a file inside the project: by its
// name there, and by its absolute name for denies.
func named(c Context, action, rel string, denyOnly bool) []permission.Request {
	return []permission.Request{
		{Action: action, Resources: []string{rel}, DenyOnly: denyOnly},
		{Action: action, Resources: []string{filepath.Join(c.Dir, rel)}, Alias: rel, DenyOnly: true},
	}
}

func join(groups ...[]permission.Request) []permission.Request { return slices.Concat(groups...) }

// decision is the effect of a call under auto's defaults and rules on top.
func decision(t *testing.T, c Context, name string, args any, rules ...permission.Rule) string {
	t.Helper()
	reqs, err := requestsErr(c, name, args)
	var opaque *OpaqueError
	if errors.As(err, &opaque) {
		reqs = opaque.Requests
	} else if err != nil {
		t.Fatal(err)
	}
	return permission.NewRules(nil, permission.Set{Global: rules}, nil).Decide(reqs...).Effect
}

// ~name is an ordinary folder to Go: what comes after it is still checked.
func TestOtherHomeKeepsRealFolder(t *testing.T) {
	c, home := inProject(t)
	put(t, home, "secret/key", "k")
	secret := filepath.Join(home, "secret")
	deny := permission.Rule{Action: "external_directory", Resource: secret + "/*", Effect: "deny"}
	for _, prefix := range []string{"../", "~x/../../", "~x/y/../../../"} {
		for name, args := range map[string]m{
			"read": {"path": prefix + "secret/key"}, "list": {"path": prefix + "secret"},
			"glob": {"pattern": "*", "path": prefix + "secret"}, "grep": {"pattern": "k", "path": prefix + "secret/key"},
			"edit": {"path": prefix + "secret/key"}, "write": {"path": prefix + "secret/new"},
			"shell": {"command": "cat key", "workdir": prefix + "secret"},
		} {
			if got := decision(t, c, name, args, deny); got != permission.Deny {
				t.Errorf("%s %s: %s", name, prefix, got)
			}
			if got := decision(t, c, name, args); got != permission.Allow {
				t.Errorf("%s %s without the rule: %s", name, prefix, got)
			}
		}
		if got := decision(t, c, "shell", m{"command": `eval "$x"`, "workdir": prefix + "secret"}, deny); got != permission.Deny {
			t.Errorf("opaque %s: %s", prefix, got)
		}
	}
	same(t, "read", requests(t, c, "read", m{"path": "~x/../../secret/key"}),
		req("external_directory", "~x/../../secret/key", secret+"/*"), req("read", secret+"/key"))
}

// Rules may name a file inside the project by its absolute path.
func TestAbsoluteDenyInside(t *testing.T) {
	c, home := inProject(t)
	put(t, c.Dir, "s/a", "x")
	rule := func(action, resource, effect string) permission.Rule {
		return permission.ExpandHome(permission.Rule{Action: action, Resource: resource, Effect: effect}, home)
	}
	for _, pattern := range []string{c.Dir + "/s/*", "~/p/s/*"} {
		for name, action := range map[string]string{"read": "read", "edit": "edit", "write": "edit", "grep": "read"} {
			if got := decision(t, c, name, m{"path": "s/a", "pattern": "x"}, rule(action, pattern, "deny")); got != permission.Deny {
				t.Errorf("%s under %s: %s", name, pattern, got)
			}
		}
		for _, name := range []string{"edit", "write"} {
			if got := decision(t, c, name, m{"path": "s/a"}, rule("read", pattern, "deny")); got != permission.Deny {
				t.Errorf("%s under read %s: %s", name, pattern, got)
			}
		}
	}
	for _, name := range []string{"list", "grep"} {
		if got := decision(t, c, name, m{"path": "s", "pattern": "x"}, rule("read", c.Dir+"/s", "deny")); got != permission.Deny {
			t.Errorf("%s: %s", name, got)
		}
	}
	// A later rule for the file's other name still wins.
	for _, wide := range []string{"*", "*/a", c.Dir + "/*"} {
		for name, action := range map[string]string{"read": "read", "edit": "edit", "write": "edit", "grep": "read"} {
			got := decision(t, c, name, m{"path": "s/a", "pattern": "x"}, rule(action, wide, "deny"), rule(action, "s/*", "allow"))
			if got != permission.Allow {
				t.Errorf("%s: deny %s then allow s/*: %s", name, wide, got)
			}
		}
	}
	// An absolute allow or ask is no match: only denies count.
	if got := decision(t, c, "read", m{"path": "s/a"}, rule("read", c.Dir+"/*", "ask")); got != permission.Allow {
		t.Errorf("absolute ask: %s", got)
	}
}

func TestGrepChecksRead(t *testing.T) {
	c, _ := inProject(t)
	put(t, c.Dir, ".env", "K=1")
	put(t, c.Dir, "s/a", "x")
	grep := func(p string) m { return m{"pattern": "K", "path": p} }
	same(t, "file", requests(t, c, "grep", grep("s/a")), join(named(c, "read", "s/a", false), []permission.Request{req("grep", "K")})...)
	same(t, "folder", requests(t, c, "grep", grep("s")), join(named(c, "read", "s", true), []permission.Request{req("grep", "K")})...)
	same(t, "none", requests(t, c, "grep", m{"pattern": "K"}), join(named(c, "read", ".", true), []permission.Request{req("grep", "K")})...)
	if got := decision(t, c, "grep", grep("./s/../.env")); got != permission.Ask {
		t.Errorf(".env: %s", got)
	}
	if got := decision(t, c, "grep", grep(".env"), permission.Rule{Action: "read", Resource: ".env", Effect: "deny"}); got != permission.Deny {
		t.Errorf("denied file: %s", got)
	}
}

func TestSameFileSameResource(t *testing.T) {
	c, _ := inProject(t)
	put(t, c.Dir, ".env", "K=1\n")
	deny := permission.NewRules(nil, permission.Set{Global: []permission.Rule{{Action: "read", Resource: ".env", Effect: "deny"}}}, nil)
	for _, p := range []string{".env", "./.env", "sub/../.env", filepath.Join(c.Dir, ".env"),
		c.Dir + "/sub/..//.env", "~/p/.env", "~/p/x/../.env", "../p/.env", "~bob/../.env"} {
		reqs := requests(t, c, "read", m{"path": p})
		if got := reqs[len(reqs)-2:]; !reflect.DeepEqual(got, named(c, "read", ".env", false)) {
			t.Errorf("%s: %+v", p, got)
		}
		for _, name := range []string{"read", "edit", "write", "list"} {
			if got := deny.Decide(requests(t, c, name, m{"path": p})...).Effect; got != permission.Deny {
				t.Errorf("%s %s: %s", name, p, got)
			}
		}
		// Run opens the file that was checked.
		if r, err := run(t, "read", c.Dir, m{"path": p}); err != nil || r.Output != "1: K=1\n" {
			t.Errorf("read %s = %q, %v", p, r.Output, err)
		}
	}
}

func TestSubfolderOfRepo(t *testing.T) {
	c, home := inProject(t)
	put(t, home, ".git/HEAD", "")
	c.Project = project.Find(c.Dir)
	for _, p := range []string{"../b/x", "~/b/x", filepath.Join(home, "b/x")} {
		same(t, p, requests(t, c, "read", m{"path": p}), named(c, "read", "../b/x", false)...)
	}
	same(t, "shell", requests(t, c, "shell", m{"command": "cat ../b/x"})[:1],
		permission.Request{Action: "shell", Resources: []string{"cat ../b/x"}, Save: []string{"cat *"}})
}

func TestOutsideAddsExternal(t *testing.T) {
	c, home := inProject(t)
	put(t, home, "o/f", "x")
	o := filepath.Join(home, "o")
	f := filepath.Join(o, "f")
	for _, p := range []string{"~/o/f", "../o/f", f} {
		same(t, p, requests(t, c, "read", m{"path": p}), req("external_directory", o+"/*"), req("read", f))
	}
	same(t, "folder", requests(t, c, "read", m{"path": "~/o"}), req("external_directory", o+"/*"), req("read", o))
	same(t, "new file", requests(t, c, "write", m{"path": "~/o/n/new", "content": ""}),
		req("external_directory", o+"/n/*"), req("edit", o+"/n/new"), readDeny(o+"/n/new"))
	same(t, "edit", requests(t, c, "edit", m{"path": f}), req("external_directory", o+"/*"), req("edit", f), readDeny(f))
	same(t, "list", requests(t, c, "list", m{"path": o}), req("external_directory", o+"/*"), req("list", o), readDeny(o))
	same(t, "glob", requests(t, c, "glob", m{"pattern": "*.go", "path": o}), req("external_directory", o+"/*"), req("glob", "*.go"))
	same(t, "grep", requests(t, c, "grep", m{"pattern": "x+", "path": f}), req("external_directory", o+"/*"), req("read", f), req("grep", "x+"))
	same(t, "the root", requests(t, c, "list", m{"path": "/"}), req("external_directory", "/*"), req("list", "/"), readDeny("/"))
	same(t, "another home", requests(t, c, "read", m{"path": "~bob/x"}), join([]permission.Request{req("external_directory", "~bob/x")}, named(c, "read", "~bob/x", false))...)

	same(t, "inside", requests(t, c, "read", m{"path": "a"}), named(c, "read", "a", false)...)
	same(t, "inside glob", requests(t, c, "glob", m{"pattern": "*.go"}), req("glob", "*.go"))
}

func TestEditChecksReadDeny(t *testing.T) {
	c, _ := inProject(t)
	for _, name := range []string{"edit", "write"} {
		same(t, name, requests(t, c, name, m{"path": "s/a"}), join(named(c, "edit", "s/a", false), named(c, "read", "s/a", true))...)
	}
}

func TestListChecksReadDeny(t *testing.T) {
	c, _ := inProject(t)
	same(t, "path", requests(t, c, "list", m{"path": "s"}), join([]permission.Request{req("list", "s")}, named(c, "read", "s", true))...)
	same(t, "none", requests(t, c, "list", m{}), join([]permission.Request{req("list", ".")}, named(c, "read", ".", true))...)
}

func TestShellRequests(t *testing.T) {
	c, home := inProject(t)
	put(t, home, "o/f", "x")
	o := filepath.Join(home, "o")
	shell := func(texts, save []string) permission.Request {
		return permission.Request{Action: "shell", Resources: texts, Save: save}
	}
	never := func(q permission.Request) permission.Request {
		q.NoAlways = true
		return q
	}
	for _, tc := range []struct {
		command, workdir string
		want             []permission.Request
	}{
		{"git commit -m x && git commit -m y && ls", "", []permission.Request{
			shell([]string{"git commit -m x", "git commit -m y", "ls"}, []string{"git commit *", "ls *"})}},
		{"sudo rm x", "", []permission.Request{
			shell([]string{"sudo rm x"}, []string{}),
			{Action: "shell", Resources: []string{"rm x", "x"}, Inner: true}}},
		{"A=1", "", []permission.Request{never(shell([]string{"A=1"}, []string{}))}},
		{"export A=1", "", []permission.Request{never(shell([]string{"export A=1"}, []string{}))}},
		{"A=1 sudo rm x", "", []permission.Request{
			never(shell([]string{"sudo rm x"}, []string{})),
			never(permission.Request{Action: "shell", Resources: []string{"rm x", "x"}, Inner: true})}},
		{"[[ a ]]", "", []permission.Request{shell([]string{"[[ a ]]"}, []string{})}},
		{"cat ~/o/f ../o/f " + o, "", []permission.Request{
			req("external_directory", o+"/*"),
			shell([]string{"cat ~/o/f ../o/f " + o}, []string{"cat *"})}},
		{"cat $HOME/o/f /nosuch/f ~bob/f > out", "", []permission.Request{
			req("external_directory", o+"/*", "/nosuch/*", "~bob/f"),
			never(shell([]string{"cat $HOME/o/f /nosuch/f ~bob/f"}, []string{"cat *"}))}},
		// Paths start from the workdir.
		{"cat ../p/a", "../o", []permission.Request{
			req("external_directory", o+"/*"),
			shell([]string{"cat ../p/a"}, []string{"cat *"})}},
		{"cat ../a", "s", []permission.Request{shell([]string{"cat ../a"}, []string{"cat *"})}},
		{"cat ../f", "~/o/s", []permission.Request{
			req("external_directory", o+"/s/*", o+"/*"),
			shell([]string{"cat ../f"}, []string{"cat *"})}},
		// The shell expands ~bob itself.
		{"cat ~bob/../../x", "", []permission.Request{
			req("external_directory", "~bob/../../x"),
			shell([]string{"cat ~bob/../../x"}, []string{"cat *"})}},
		{"ls", "~bob", []permission.Request{
			req("external_directory", "~bob"),
			shell([]string{"ls"}, []string{"ls *"})}},
	} {
		same(t, tc.command, requests(t, c, "shell", m{"command": tc.command, "workdir": tc.workdir}), tc.want...)
	}
}

func TestShellOpaque(t *testing.T) {
	c, _ := inProject(t)
	reqs, err := requestsErr(c, "shell", m{"command": `eval "$x"`})
	var opaque *OpaqueError
	if reqs != nil || !errors.As(err, &opaque) || opaque.Reason == "" {
		t.Fatalf("%+v, %v", reqs, err)
	}
	same(t, "opaque", opaque.Requests,
		permission.Request{Action: "external_directory", Resources: []string{"*"}, NoAlways: true},
		permission.Request{Action: "shell", Resources: []string{`eval "$x"`}, NoAlways: true})
	for workdir, folder := range map[string]string{"..": filepath.Dir(c.Dir) + "/*", "~bob": "~bob", "s": ""} {
		_, err := requestsErr(c, "shell", m{"command": `eval "$x"`, "workdir": workdir})
		var o *OpaqueError
		if !errors.As(err, &o) {
			t.Fatal(err)
		}
		want := []permission.Request{{Action: "external_directory", Resources: []string{"*"}, NoAlways: true}}
		if folder != "" {
			want = append(want, permission.Request{Action: "external_directory", Resources: []string{folder}, NoAlways: true})
		}
		want = append(want, permission.Request{Action: "shell", Resources: []string{`eval "$x"`}, NoAlways: true})
		same(t, "workdir "+workdir, o.Requests, want...)
	}
	want := "This command can't be checked against your shell deny rules (" + opaque.Reason + "). Rewrite it without eval or other dynamic execution."
	if err.Error() != want {
		t.Errorf("error %q", err)
	}
}

func TestRequestsBadArguments(t *testing.T) {
	c, _ := inProject(t)
	for _, tl := range Builtins() {
		if reqs, err := tl.Requests(c, json.RawMessage(`{"path":3,"command":3,"pattern":3}`)); err == nil || reqs != nil {
			t.Errorf("%s: %+v, %v", tl.Name(), reqs, err)
		}
	}
	if _, err := requestsErr(c, "read", m{"path": "a", "limit": "x"}); err == nil {
		t.Error("read took a bad limit")
	}
	for name, want := range map[string]string{"shell": "command must not be empty", "grep": "pattern must not be empty"} {
		if _, err := requestsErr(c, name, m{}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	same(t, "glob", requests(t, c, "glob", m{}), req("glob", "*"))
}

// Saved prefixes don't settle a line that sets variables or writes files.
func TestSavedPrefixAndSideEffects(t *testing.T) {
	c, _ := inProject(t)
	saved, err := permission.OpenSaved(t.TempDir(), c.Project.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"ls *", "git log *", "echo *", "cat *", "wc *"} {
		if err := saved.Add([]permission.Rule{{Action: "shell", Resource: p, Effect: permission.Allow}}); err != nil {
			t.Fatal(err)
		}
	}
	mode := new(permission.Mode)
	mode.SetManual(true)
	decide := func(command string, global ...permission.Rule) permission.Decision {
		t.Helper()
		r := permission.NewRules(mode, permission.Set{Global: global}, saved)
		return r.Decide(requests(t, c, "shell", m{"command": command})...)
	}
	for _, command := range []string{
		`PATH=. ls`, `LD_PRELOAD=./e.so ls`, `GIT_PAGER='rm -rf x' git log`, `export PATH=.; ls`, `PATH=.:$PATH; ls`, `ls && export PATH=.`,
		`sh -c 'A=1 ls'`, `ls $(A=1 cmd)`,
		`echo x > .git/hooks/pre-commit`, `echo x >> f`, `echo x >| f`, `echo x &> f`, `echo x &>> f`, `echo x <> f`, `echo x 2> f`,
		`echo x > "$f"`, `ls $(echo x > f)`, `sh -c 'echo x > f'`,
	} {
		d := decide(command)
		if d.Effect != permission.Ask {
			t.Errorf("%s: %s", command, d.Effect)
		}
		for _, q := range d.Asks {
			if q.Action == "shell" && (!q.NoAlways || q.CanAlways()) {
				t.Errorf("%s: always is offered", command)
			}
		}
	}
	for _, command := range []string{`ls`, `ls -la | wc -l`, `ls > /dev/null`, `ls 2>&1`, `echo x >/dev/null 2>&1`, `ls &> /dev/null`, `cat < f`} {
		if d := decide(command); d.Effect != permission.Allow {
			t.Errorf("%s: %+v", command, d)
		}
	}
	// Not saved yet: always is offered.
	for _, command := range []string{`pwd > /dev/null`, `pwd 2>&1`, `pwd | head`} {
		if d := decide(command); len(d.Asks) != 1 || !d.Asks[0].CanAlways() {
			t.Errorf("%s: %+v", command, d)
		}
	}
	rule := func(resource, effect string) permission.Rule {
		return permission.Rule{Action: "shell", Resource: resource, Effect: effect}
	}
	if d := decide(`FOO=1 rm x`, rule("rm *", permission.Deny)); d.Effect != permission.Deny {
		t.Errorf("deny: %+v", d)
	}
	for _, command := range []string{`A=1 ls`, `ls > f`} {
		if d := decide(command, rule("ls *", permission.Allow)); d.Effect != permission.Allow {
			t.Errorf("allow %s: %+v", command, d)
		}
	}
}

// I5: xargs -I{} rm {} is checked as rm.
func TestXargsReplaceHitsRmDeny(t *testing.T) {
	c, _ := inProject(t)
	rules := permission.NewRules(nil, permission.Set{Global: []permission.Rule{{Action: "shell", Resource: "rm *", Effect: permission.Deny}}}, nil)
	for _, cmd := range []string{"xargs -I{} rm {}", "xargs -I {} rm {}", "xargs -n 1 -I % rm %", "fd -Hx rm x", "fd --exec=rm x"} {
		reqs, err := requestsErr(c, "shell", map[string]any{"command": cmd})
		if err != nil {
			t.Fatalf("%s: %v", cmd, err)
		}
		if d := rules.Decide(reqs...); d.Effect != permission.Deny {
			t.Errorf("%s: %s %+v", cmd, d.Effect, reqs)
		}
	}
}
