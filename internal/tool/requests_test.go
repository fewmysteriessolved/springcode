package tool

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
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

func TestSameFileSameResource(t *testing.T) {
	c, _ := inProject(t)
	put(t, c.Dir, ".env", "K=1\n")
	deny := permission.NewRules(nil, permission.Set{Global: []permission.Rule{{Action: "read", Resource: ".env", Effect: "deny"}}}, nil)
	for _, p := range []string{".env", "./.env", "sub/../.env", filepath.Join(c.Dir, ".env"),
		c.Dir + "/sub/..//.env", "~/p/.env", "~/p/x/../.env", "../p/.env", "~bob/../.env"} {
		reqs := requests(t, c, "read", m{"path": p})
		if got := reqs[len(reqs)-1]; !reflect.DeepEqual(got, req("read", ".env")) {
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
		same(t, p, requests(t, c, "read", m{"path": p}), req("read", "../b/x"))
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
	same(t, "grep", requests(t, c, "grep", m{"pattern": "x+", "path": f}), req("external_directory", o+"/*"), req("grep", "x+"))
	same(t, "the root", requests(t, c, "list", m{"path": "/"}), req("external_directory", "/*"), req("list", "/"), readDeny("/"))
	same(t, "another home", requests(t, c, "read", m{"path": "~bob/x"}), req("external_directory", "~bob/x"), req("read", "~bob/x"))

	same(t, "inside", requests(t, c, "read", m{"path": "a"}), req("read", "a"))
	same(t, "inside glob", requests(t, c, "glob", m{"pattern": "*.go"}), req("glob", "*.go"))
	same(t, "inside grep", requests(t, c, "grep", m{"pattern": "x", "path": "s"}), req("grep", "x"))
}

func TestEditChecksReadDeny(t *testing.T) {
	c, _ := inProject(t)
	for _, name := range []string{"edit", "write"} {
		same(t, name, requests(t, c, name, m{"path": "s/a"}), req("edit", "s/a"), readDeny("s/a"))
	}
}

func TestListChecksReadDeny(t *testing.T) {
	c, _ := inProject(t)
	same(t, "path", requests(t, c, "list", m{"path": "s"}), req("list", "s"), readDeny("s"))
	same(t, "none", requests(t, c, "list", m{}), req("list", "."), readDeny("."))
}

func TestShellRequests(t *testing.T) {
	c, home := inProject(t)
	put(t, home, "o/f", "x")
	o := filepath.Join(home, "o")
	shell := func(texts, save []string) permission.Request {
		return permission.Request{Action: "shell", Resources: texts, Save: save}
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
		{"A=1", "", []permission.Request{shell([]string{"A=1"}, []string{})}},
		{"export A=1", "", []permission.Request{shell([]string{"export A=1"}, []string{})}},
		{"[[ a ]]", "", []permission.Request{shell([]string{"[[ a ]]"}, []string{})}},
		{"cat ~/o/f ../o/f " + o, "", []permission.Request{
			req("external_directory", o+"/*"),
			shell([]string{"cat ~/o/f ../o/f " + o}, []string{"cat *"})}},
		{"cat $HOME/o/f /nosuch/f ~bob/f > out", "", []permission.Request{
			req("external_directory", o+"/*", "/nosuch/*", "~bob/f"),
			shell([]string{"cat $HOME/o/f /nosuch/f ~bob/f"}, []string{"cat *"})}},
		// Paths start from the workdir.
		{"cat ../p/a", "../o", []permission.Request{
			req("external_directory", o+"/*"),
			shell([]string{"cat ../p/a"}, []string{"cat *"})}},
		{"cat ../a", "s", []permission.Request{shell([]string{"cat ../a"}, []string{"cat *"})}},
		{"cat ../f", "~/o/s", []permission.Request{
			req("external_directory", o+"/s/*", o+"/*"),
			shell([]string{"cat ../f"}, []string{"cat *"})}},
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
