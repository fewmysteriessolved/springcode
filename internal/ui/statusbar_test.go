package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/config"
)

// agentWithDir is an idle agent whose working directory is dir.
func agentWithDir(dir string) *agent.Agent {
	return &agent.Agent{Model: "meta/other", Rules: manualRules(nil), Dir: dir}
}

// statuslineApp builds an app whose agent works in dir and whose springcode
// file lives at path ("" for none). run is the turn runner; pass nil to never
// start a real turn. /statusline changes can be checked both in the view and
// on disk.
func statuslineApp(t *testing.T, sp config.Spring, dir, path string, run func(ctx context.Context, text string, out chan<- agent.Event)) *app {
	t.Helper()
	a := sized(t, Deps{Spring: sp, Agent: agentWithDir(dir), SpringPath: path, Run: run}, 140, 30)
	return a
}

// noTurn is a turn runner that does nothing; /statusline never reaches it.
func noTurn(ctx context.Context, text string, out chan<- agent.Event) {}

// statusbarLine renders just the bottom bar (not the sidebar, which also shows
// the working directory).
func statusbarLine(a *app) string { return plain(renderStatusbar(a.state(), a.statusItems(), a.width)) }

func TestStatuslineShowCurrentPath(t *testing.T) {
	path := springFile(t, "")
	sp := spring()
	a := statuslineApp(t, sp, "/proj", path, noTurn)

	// The default bar does not show the working directory.
	if strings.Contains(statusbarLine(a), "/proj") {
		t.Fatalf("path shown before it was enabled: %s", statusbarLine(a))
	}

	// /statusline show current path adds the path item and saves it.
	a.input.SetValue("/statusline show current path")
	a.submit()
	if got := strings.Join(a.deps.Spring.StatusbarItems, ","); !strings.HasSuffix(got, ",path") {
		t.Fatalf("items = %q, want trailing ,path", got)
	}
	if v := at(readJSON(t, path), "statusbar", "items"); v == nil {
		t.Fatal("statusbar.items not saved to the file")
	}

	// The bar now shows the working directory.
	if !strings.Contains(statusbarLine(a), "/proj") {
		t.Errorf("path item not rendered: %s", statusbarLine(a))
	}
	if !strings.Contains(plain(a.chat.View(80)), "statusline: showing path") {
		t.Error("no confirmation note in the chat")
	}
}

func TestStatuslineHideAndReset(t *testing.T) {
	path := springFile(t, "")
	sp := spring()
	a := statuslineApp(t, sp, "/proj", path, noTurn)

	a.input.SetValue("/statusline show current path")
	a.submit()
	if !strings.Contains(statusbarLine(a), "/proj") {
		t.Fatal("setup: path not shown after /statusline show current path")
	}

	a.input.SetValue("/statusline hide path")
	a.submit()
	if strings.Contains(statusbarLine(a), "/proj") {
		t.Error("path still shown after /statusline hide path")
	}
	if got := at(readJSON(t, path), "statusbar", "items"); got == nil {
		t.Fatal("hide not saved to the file")
	}

	a.input.SetValue("/statusline show current path")
	a.submit()
	a.input.SetValue("/statusline reset")
	a.submit()
	if strings.Contains(statusbarLine(a), "/proj") {
		t.Error("path still shown after /statusline reset")
	}
	want := "mode,model,ctx,speed,files,agents,mcp"
	if got := strings.Join(a.deps.Spring.StatusbarItems, ","); got != want {
		t.Errorf("reset items = %q, want %q", got, want)
	}
}

func TestStatuslineUnknownItem(t *testing.T) {
	path := springFile(t, "")
	a := statuslineApp(t, spring(), "/proj", path, noTurn)
	before := strings.Join(a.deps.Spring.StatusbarItems, ",")

	a.input.SetValue("/statusline show bogus")
	a.submit()
	if got := strings.Join(a.deps.Spring.StatusbarItems, ","); got != before {
		t.Errorf("items changed on unknown item: %q", got)
	}
	if !strings.Contains(plain(a.chat.View(80)), "unknown statusline item: bogus") {
		t.Error("no note for the unknown item")
	}
}

func TestStatuslineNoArgsShowsHelp(t *testing.T) {
	path := springFile(t, "")
	a := statuslineApp(t, spring(), "/proj", path, noTurn)
	before := strings.Join(a.deps.Spring.StatusbarItems, ",")

	a.input.SetValue("/statusline")
	a.submit()
	if got := strings.Join(a.deps.Spring.StatusbarItems, ","); got != before {
		t.Errorf("items changed by the no-arg form: %q", got)
	}
	out := plain(a.chat.View(80))
	for _, want := range []string{"bottom bar shows:", "available:", "/statusline show"} {
		if !strings.Contains(out, want) {
			t.Errorf("help missing %q:\n%s", want, out)
		}
	}
}

func TestStatusItemID(t *testing.T) {
	cases := map[string]string{
		"current path": "path", "dir": "path", "directory": "path", "cwd": "path",
		"path": "path", "mode": "mode", "model": "model", "name": "model",
		"context": "ctx", "speed": "speed", "files": "files", "mcp": "mcp",
	}
	for in, want := range cases {
		if got, ok := statusItemID(in); !ok || got != want {
			t.Errorf("statusItemID(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
	if _, ok := statusItemID("nope"); ok {
		t.Error("unknown name resolved")
	}
}

func TestRunSlashArgs(t *testing.T) {
	a := statuslineApp(t, spring(), "/proj", "", noTurn)
	// A known command with no args runs its plain form.
	if _, ok := a.runSlashArgs("/statusbar"); !ok {
		t.Error("bare /statusbar not handled")
	}
	// An argument-form command is handled and applied.
	a.input.SetValue("")
	if cmd, ok := a.runSlashArgs("/statusline show current path"); !ok || cmd != nil {
		t.Errorf("runSlashArgs(/statusline ...) = %v,%v", cmd, ok)
	}
	if !contains(a.statusItems(), "path") {
		t.Error("path not added by runSlashArgs")
	}
	// A known command with text it does not take is left for the agent.
	if _, ok := a.runSlashArgs("/model foo"); ok {
		t.Error("/model foo should be sent as a message, not handled")
	}
	// Unknown commands are never handled.
	if _, ok := a.runSlashArgs("/definitely-not-a-command x"); ok {
		t.Error("unknown command was handled")
	}
	// Non-slash text is never handled.
	if _, ok := a.runSlashArgs("hello world"); ok {
		t.Error("plain message was handled as a command")
	}
}

func TestEffortCommand(t *testing.T) {
	m := New(Deps{Agent: &agent.Agent{}})
	a := m.(*app)
	for _, c := range []struct{ in, want string }{
		{"/effort High", "high"}, {"/effort bad value", "high"}, {"/effort off", ""}, {"/effort xhigh", "xhigh"},
	} {
		if _, ok := a.runSlashArgs(c.in); !ok || a.deps.Agent.Effort != c.want {
			t.Errorf("%s: handled %v, effort %q, want %q", c.in, ok, a.deps.Agent.Effort, c.want)
		}
	}
	a.running = true
	a.runSlashArgs("/effort low")
	if a.deps.Agent.Effort != "xhigh" {
		t.Errorf("changed during a turn: %q", a.deps.Agent.Effort)
	}
}

func TestVersionInBottomRightCorner(t *testing.T) {
	last := func(width int) string {
		a := sized(t, Deps{Spring: spring(), Agent: agentWithDir("/proj"), Version: "v1.2.3", Run: noTurn}, width, 30)
		lines := strings.Split(plain(a.View()), "\n")
		return lines[len(lines)-1]
	}
	if l := last(140); !strings.HasSuffix(l, " v1.2.3") || textCells(l) != 140 {
		t.Errorf("bottom row = %q", l)
	}
	if l := last(30); strings.Contains(l, "v1.2.3") || textCells(l) > 30 {
		t.Errorf("narrow bottom row = %q", l)
	}
}
