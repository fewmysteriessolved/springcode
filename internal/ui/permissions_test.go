package ui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// savedApp is a dialog app in manual mode whose shell answers are saved under
// the returned data dir.
func savedApp(t *testing.T) (*app, *agent.Agent, string) {
	t.Helper()
	data := t.TempDir()
	saved, err := permission.OpenSaved(data, "/proj")
	if err != nil {
		t.Fatal(err)
	}
	m, ag := newDialogApp(t, nil)
	mode := new(permission.Mode)
	mode.SetManual(true)
	ag.Rules = permission.NewRules(mode, permission.Set{}, saved)
	a := m.(*app)
	a.deps.Saved = saved
	return a, ag, data
}

// savedIn is what another process finds saved.
func savedIn(t *testing.T, data string) string {
	t.Helper()
	s, err := permission.OpenSaved(data, "/proj")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range s.Rules() {
		out = append(out, r.Resource)
	}
	return strings.Join(out, ", ")
}

func shellAsk(save []string, resources ...string) permission.Request {
	return permission.Request{Action: "shell", Resources: resources, Save: save}
}

var externalAsk = permission.Request{Action: "external_directory", Resources: []string{"/etc/*"}}

// ask shows a prompt of the main agent.
func ask(a *app, asks ...permission.Request) chan bool {
	reply := make(chan bool, 1)
	main := asks[len(asks)-1]
	a.Update(agentMsg{ev: agent.PermissionEvent{ID: "p", Action: main.Action, Resource: strings.Join(main.Resources, "; "), Asks: asks, Reply: reply}})
	return reply
}

func TestAlwaysShellShowsPrefix(t *testing.T) {
	for _, c := range []struct {
		want string
		asks []permission.Request
	}{
		{"[y] yes  [a] always in this project: git commit *, ls *  [n] no",
			[]permission.Request{shellAsk([]string{"git commit *", "ls *"}, "git commit -m x", "ls")}},
		{"[y] yes  [a] always in this project: git commit *; this session: external_directory  [n] no",
			[]permission.Request{externalAsk, shellAsk([]string{"git commit *"}, "git commit -m x")}},
		{"[y] yes  [a] always this session: external_directory, edit  [n] no",
			[]permission.Request{externalAsk, {Action: "edit", Resources: []string{"/etc/x"}}}},
		{"[y] yes  [a] always this session  [n] no", []permission.Request{externalAsk}},
	} {
		a, _, _ := savedApp(t)
		a.Update(tea.WindowSizeMsg{Width: 160, Height: 30})
		ask(a, c.asks...)
		if v := plain(a.View()); !strings.Contains(v, c.want) {
			t.Errorf("missing %q:\n%s", c.want, v)
		}
	}
}

// Every prefix shows, on further lines when they don't fit in one; when they
// can't all show, "always" isn't offered.
func TestAlwaysManyPrefixes(t *testing.T) {
	for _, n := range []int{8, 200} {
		a, _, data := savedApp(t)
		a.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
		var save, cmds []string
		for i := range n {
			cmds = append(cmds, fmt.Sprintf("command-%03d", i))
			save = append(save, cmds[i]+" *")
		}
		reply := ask(a, shellAsk(save, cmds...))
		v := plain(a.View())
		if h := strings.Count(v, "\n") + 1; h != 24 {
			t.Errorf("%d: view is %d lines", n, h)
		}
		if !strings.Contains(v, "[y] yes  [n] no") {
			t.Errorf("%d: no keys:\n%s", n, v)
		}
		flat := strings.Join(strings.Fields(strings.ReplaceAll(v, "│", "")), " ")
		offered := n == 8
		if got := strings.Contains(flat, "[a] always in this project: "+strings.Join(save, ", ")); got != offered || strings.Contains(v, "[a]") != offered {
			t.Errorf("%d: offered %v:\n%s", n, got, v)
		}
		press(a, "a")
		if (len(reply) == 1) != offered || (savedIn(t, data) != "") != offered {
			t.Errorf("%d: a answered %d, saved %q", n, len(reply), savedIn(t, data))
		}
	}
}

func TestAlwaysLongPrefixShown(t *testing.T) {
	a, _, _ := savedApp(t)
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	p := strings.Repeat("x", 120) + "END"
	ask(a, shellAsk([]string{p + " *"}, p))
	v := plain(a.View())
	at := strings.Index(v, "[a] always")
	if at < 0 || !strings.Contains(strings.NewReplacer("│", "", "\n", "", " ", "").Replace(v[at:]), p+"*") {
		t.Errorf("cut:\n%s", v)
	}
}

func TestAlwaysShellPersists(t *testing.T) {
	a, ag, data := savedApp(t)
	reply := ask(a, externalAsk, shellAsk([]string{"git commit *", "ls *"}, "git commit -m x", "ls"))
	press(a, "a")
	if !<-reply {
		t.Error("not allowed")
	}
	if got := savedIn(t, data); got != "git commit *, ls *" {
		t.Errorf("saved %q", got)
	}
	for resource, want := range map[string]string{"git commit -m y": "allow", "ls -l": "allow", "git push": "ask", "rm x": "ask"} {
		if got := decide(ag.Rules, "shell", resource); got != want {
			t.Errorf("%s: %s", resource, got)
		}
	}
	if decide(ag.Rules, "external_directory", "/usr/*") != "allow" || decide(ag.Rules, "edit", "x") != "ask" {
		t.Error("session grants wrong")
	}
}

func TestAlwaysEditSessionOnly(t *testing.T) {
	a, ag, data := savedApp(t)
	reply := ask(a, permission.Request{Action: "edit", Resources: []string{"a.go"}})
	press(a, "a")
	if !<-reply || decide(ag.Rules, "edit", "b.go") != "allow" || decide(ag.Rules, "shell", "ls") != "ask" {
		t.Error("not granted for the session")
	}
	if files, _ := filepath.Glob(filepath.Join(data, "permissions", "*.json")); len(files) > 0 {
		t.Errorf("wrote %v", files)
	}
}

func TestNoAlwaysWhenOpaque(t *testing.T) {
	inner := permission.Request{Action: "shell", Resources: []string{"rm x"}, Inner: true, NoAlways: true}
	for name, asks := range map[string][]permission.Request{
		"opaque":    {{Action: "shell", Resources: []string{`eval "$x"`}, NoAlways: true}},
		"inner":     {shellAsk([]string{"ls *"}, "ls"), inner},
		"no prefix": {shellAsk([]string{}, "sudo rm x")},
		"no save":   {shellAsk(nil, "ls")},
		"partial":   {shellAsk([]string{"ls *"}, "ls", "sudo rm x")},
		"folder":    {externalAsk, shellAsk([]string{}, "sudo cat /etc/x")},
	} {
		a, ag, data := savedApp(t)
		reply := ask(a, asks...)
		if v := plain(a.View()); strings.Contains(v, "[a]") || !strings.Contains(v, "[y] yes  [n] no") {
			t.Errorf("%s:\n%s", name, v)
		}
		press(a, "a")
		if a.perm == nil || len(reply) > 0 {
			t.Errorf("%s: a answered", name)
		}
		if savedIn(t, data) != "" || decide(ag.Rules, "shell", "ls") != "ask" || decide(ag.Rules, "external_directory", "/etc/*") != "ask" {
			t.Errorf("%s: a granted", name)
		}
	}
	// A prompt that names nothing to remember.
	a, _, _ := savedApp(t)
	a.Update(agentMsg{ev: agent.PermissionEvent{Action: "shell", Resource: "ls", Reply: make(chan bool, 1)}})
	if strings.Contains(plain(a.View()), "[a]") {
		t.Error("offered without asks")
	}
}

// A save that fails allows the call, grants nothing and is noted.
func TestAlwaysSaveFails(t *testing.T) {
	a, ag, data := savedApp(t)
	if err := os.Chmod(filepath.Join(data, "permissions"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(data, "permissions"), 0o700) })
	reply := ask(a, externalAsk, shellAsk([]string{"ls *"}, "ls"))
	press(a, "a")
	if !<-reply {
		t.Error("not allowed")
	}
	if n := lastNote(a); !strings.Contains(n, "allowed once") || !strings.Contains(n, "permission denied") {
		t.Errorf("note %q", n)
	}
	if decide(ag.Rules, "shell", "ls") != "ask" || decide(ag.Rules, "external_directory", "/etc/*") != "ask" {
		t.Error("granted")
	}
}

// Another process that holds the lock doesn't hold up the UI.
func TestAlwaysLockHeld(t *testing.T) {
	a, ag, data := savedApp(t)
	locks, _ := filepath.Glob(filepath.Join(data, "permissions", "*.lock"))
	f, err := os.OpenFile(locks[0], os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	reply := ask(a, externalAsk, shellAsk([]string{"ls *"}, "ls"))
	start := time.Now()
	press(a, "a")
	if took := time.Since(start); took > time.Second {
		t.Errorf("took %v", took)
	}
	if !<-reply || !strings.Contains(lastNote(a), "not saved, allowed once") {
		t.Errorf("note %q", lastNote(a))
	}
	if decide(ag.Rules, "shell", "ls") != "ask" || decide(ag.Rules, "external_directory", "/etc/*") != "ask" {
		t.Error("granted")
	}
}

func TestAlwaysControlCharacterRefused(t *testing.T) {
	a, _, data := savedApp(t)
	reply := ask(a, shellAsk([]string{"a\x1b[8m *"}, "a\x1b[8m"))
	if strings.Contains(a.View(), "\x1b[8m") {
		t.Error("an escape sequence reached the terminal")
	}
	press(a, "a")
	if !<-reply || savedIn(t, data) != "" || !strings.Contains(lastNote(a), "allowed once") || strings.Contains(lastNote(a), "\x1b") {
		t.Errorf("saved %q, note %q", savedIn(t, data), lastNote(a))
	}
}

// A sub-agent's answer goes to the Runner, never to the main agent's rules.
func TestAlwaysSubagent(t *testing.T) {
	env := newAgentsApp(t, nil)
	a := env.a
	a.Update(subEv("gone", "muse", agent.SubStateEvent{ID: "gone", State: agent.StateRunning}))
	reply := make(chan bool, 1)
	a.Update(subEv("gone", "muse", agent.PermissionEvent{ID: "q", Action: "edit", Resource: "x", Reply: reply,
		Asks: []permission.Request{{Action: "edit", Resources: []string{"x"}}}}))
	press(a, "a")
	if !<-reply || decide(env.ag.Rules, "edit", "x") != "ask" {
		t.Error("the main agent got the grant")
	}
	if n := lastNote(a); n != `✗ not saved, allowed once: unknown sub-agent session "gone"` {
		t.Errorf("note %q", n)
	}
}

func TestSessionGrantsEnd(t *testing.T) {
	for name, change := range map[string]func(a *app, first string){
		"new":    func(a *app, _ string) { a.newSession() },
		"resume": func(a *app, first string) { a.resume(first) },
	} {
		a, ag, _ := savedApp(t)
		first := ag.Session.Meta.ID
		ag.Rules.SetSwitch("read", permission.Deny)
		ask(a, permission.Request{Action: "edit", Resources: []string{"a"}})
		press(a, "a")
		ask(a, shellAsk([]string{"ls *"}, "ls"))
		press(a, "a")
		if decide(ag.Rules, "edit", "a") != "allow" || decide(ag.Rules, "shell", "ls") != "allow" {
			t.Fatal("not granted")
		}
		change(a, first)
		if decide(ag.Rules, "edit", "a") != "ask" {
			t.Errorf("%s: grant kept", name)
		}
		if decide(ag.Rules, "shell", "ls") != "allow" || decide(ag.Rules, "read", "a") != "deny" || !ag.Rules.Mode().Manual() {
			t.Errorf("%s: more than the grants went", name)
		}
	}
	// Under a primary agent, BUILD's grants end too.
	env := newAgentsApp(t, nil)
	a := env.a
	if err := env.ag.Rules.Always([]permission.Request{{Action: "srv_do"}}); err != nil {
		t.Fatal(err)
	}
	press(a, "tab")
	press(a, "tab")
	if _, ok := a.primary(a.applied); !ok {
		t.Fatalf("mode %s", a.applied)
	}
	if err := env.ag.Rules.Always([]permission.Request{{Action: "srv_do"}}); err != nil {
		t.Fatal(err)
	}
	a.newSession()
	if decide(env.ag.Rules, "srv_do", "a") != "ask" {
		t.Error("primary agent's grant kept")
	}
	a.setMode(modeBuild)
	if decide(env.ag.Rules, "srv_do", "a") != "ask" {
		t.Error("BUILD's grant kept")
	}
}

func TestPermissionsDialogRemove(t *testing.T) {
	a, ag, data := savedApp(t)
	child := ag.Rules.With(nil)
	for _, p := range []string{"git commit *", "ls *", "go test *"} {
		if err := ag.Rules.Always([]permission.Request{shellAsk([]string{p}, strings.TrimSuffix(p, " *"))}); err != nil {
			t.Fatal(err)
		}
	}
	runCommand(a, "permissions")
	v := plain(a.View())
	if n, l, o := strings.Index(v, "go test *"), strings.Index(v, "ls *"), strings.Index(v, "git commit *"); n < 0 || n > l || l > o || !strings.Contains(v, "Saved always answers") {
		t.Fatalf("not listed, newest first:\n%s", v)
	}
	a.Update(kp("down"))
	a.Update(kp("d"))
	if got := savedIn(t, data); got != "git commit *, go test *" {
		t.Errorf("saved %q", got)
	}
	if decide(ag.Rules, "shell", "ls") != "ask" || decide(child, "shell", "ls") != "ask" || decide(child, "shell", "go test ./...") != "allow" {
		t.Error("the removed answer still counts")
	}
	a.Update(kp("d")) // the next one took its place
	a.Update(kp("d")) // the last row
	a.Update(kp("d")) // nothing
	if v := plain(a.View()); !strings.Contains(v, "no saved answers in this project") || savedIn(t, data) != "" {
		t.Errorf("not empty:\n%s", v)
	}
	a.Update(kp("esc"))
	if a.pmv != nil || strings.Contains(plain(a.View()), "no saved answers") {
		t.Error("esc did not close it")
	}
}

func TestPermissionsDialogRemoveFails(t *testing.T) {
	a, ag, data := savedApp(t)
	if err := ag.Rules.Always([]permission.Request{shellAsk([]string{"ls *"}, "ls")}); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(data, "permissions", "*.json"))
	if err := os.WriteFile(files[0], []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCommand(a, "permissions")
	a.Update(kp("d"))
	if v := plain(a.View()); !strings.Contains(v, "✗ not removed") || !strings.Contains(v, "ls *") {
		t.Errorf("no error:\n%s", v)
	}
}

func TestPermissionsDialogScrolls(t *testing.T) {
	a, _, _ := savedApp(t)
	var rules []permission.Rule
	for i := range 60 {
		rules = append(rules, permission.Rule{Action: "shell", Resource: fmt.Sprintf("cmd%02d *", i), Effect: permission.Allow})
	}
	if err := a.deps.Saved.Add(rules); err != nil {
		t.Fatal(err)
	}
	runCommand(a, "permissions")
	a.Update(kp("up")) // wraps to the oldest
	v := plain(a.View())
	if h := strings.Count(v, "\n") + 1; h != 30 || !strings.Contains(v, "> cmd00 *") || !strings.Contains(v, "esc close") {
		t.Errorf("%d lines:\n%s", h, v)
	}
}

func TestPermissionsWithoutSaved(t *testing.T) {
	m, _ := newDialogApp(t, nil)
	a := m.(*app)
	runCommand(a, "permissions")
	a.Update(kp("d"))
	if v := plain(a.View()); !strings.Contains(v, "no saved answers in this project") {
		t.Errorf("%s", v)
	}
	// Someone asks: the box gives way.
	ask(a, externalAsk)
	if a.pmv != nil {
		t.Error("/permissions hides the prompt")
	}
	// Without a place to save, a allows once.
	press(a, "n")
	reply := ask(a, shellAsk([]string{"ls *"}, "ls"))
	press(a, "a")
	if !<-reply || !strings.Contains(lastNote(a), "allowed once") {
		t.Errorf("note %q", lastNote(a))
	}
}

// What the shell tool asks for a line that sets a variable or writes a file is
// for this call alone.
func TestNoAlwaysForSideEffects(t *testing.T) {
	sh, _ := tool.NewRegistry(tool.Builtins()...).Get("shell")
	for command, offered := range map[string]bool{
		`GIT_PAGER='rm -rf x' git log`: false, `echo x > f`: false, `export A=1; ls`: false,
		`git log`: true, `git log > /dev/null 2>&1`: true,
	} {
		args, _ := json.Marshal(map[string]string{"command": command})
		reqs, err := sh.Requests(tool.Context{Dir: "/proj", Project: project.Project{Dir: "/proj", Root: "/proj"}}, args)
		if err != nil {
			t.Fatal(err)
		}
		a, ag, data := savedApp(t)
		d := ag.Rules.Decide(reqs...)
		if d.Effect != permission.Ask {
			t.Fatalf("%s: %s", command, d.Effect)
		}
		reply := ask(a, d.Asks...)
		if v := plain(a.View()); strings.Contains(v, "[a]") != offered {
			t.Errorf("%s:\n%s", command, v)
		}
		press(a, "a")
		if (len(reply) == 1) != offered || (savedIn(t, data) != "") != offered {
			t.Errorf("%s: a answered %d, saved %q", command, len(reply), savedIn(t, data))
		}
	}
}
