package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func toolChat(mode string, lines int) *chat {
	return &chat{toolOut: toolView{output: mode, lines: lines}}
}

func runTool(c *chat, id, name, out string, err error) {
	c.Apply(agent.ToolStartEvent{ID: id, Name: name, Args: `{"command":"x"}`})
	c.Apply(agent.ToolEndEvent{ID: id, Err: err, Result: tool.Result{Output: out, Title: id}})
}

func view(c *chat, w int) string { return plain(c.View(w)) }

func TestToolOutputModes(t *testing.T) {
	long := numbered(15)
	failed := long + "[exit code 2]"
	cases := []struct {
		mode                  string
		wantPassOpen, wantBad bool
	}{
		{"collapsed", false, false},
		{"", false, false},
		{"expanded", true, true},
		{"errors", false, true},
	}
	for _, tc := range cases {
		c := toolChat(tc.mode, 0)
		runTool(c, "ok", "shell", long, nil)
		runTool(c, "bad", "shell", failed, nil)
		out := view(c, 80)
		pass, bad := out[:strings.Index(out, "bad")], out[strings.Index(out, "bad"):]
		if got := strings.Contains(pass, "line 15"); got != tc.wantPassOpen {
			t.Errorf("%q passing call open = %v:\n%s", tc.mode, got, out)
		}
		if got := strings.Contains(bad, "line 15"); got != tc.wantBad {
			t.Errorf("%q failing call open = %v:\n%s", tc.mode, got, out)
		}
	}
}

func TestToolOutputErrorsModeOpensErroredCall(t *testing.T) {
	c := toolChat("errors", 0)
	runTool(c, "bad", "read", numbered(15), errors.New("boom\nsecond line"))
	if out := view(c, 80); !strings.Contains(out, "second line") || !strings.Contains(out, "line 15") {
		t.Fatalf("errored call not open:\n%s", out)
	}
}

func TestToolToggleKeepsUserState(t *testing.T) {
	c := toolChat("expanded", 0)
	runTool(c, "a", "shell", numbered(15), nil)
	if !strings.Contains(view(c, 80), "line 15") {
		t.Fatal("expanded mode should open the row")
	}
	c.sel = 1
	c.ToggleCursor() // the user closes it
	if strings.Contains(view(c, 80), "line 15") {
		t.Fatal("toggle did not close an expanded row")
	}
	c.toolOut.output = "collapsed"
	c.ToggleCursor()
	if !strings.Contains(view(c, 80), "line 15") {
		t.Fatal("toggle did not reopen")
	}
	c.toolOut.output = "errors"
	if !strings.Contains(view(c, 80), "line 15") {
		t.Fatal("the user's state was lost")
	}
}

func TestToolHints(t *testing.T) {
	c := toolChat("collapsed", 0)
	runTool(c, "out", "shell", numbered(15), nil)
	runTool(c, "exit", "shell", "boom\n[exit code 3]", nil)
	runTool(c, "err", "read", "", errors.New("no such file: a.go\nmore detail"))
	runTool(c, "none", "glob", "", nil)
	runTool(c, "short", "grep", "a:1\nb:2", nil)
	var lines []string
	row := func(id string) string {
		lines = strings.Split(view(c, 100), "\n")
		for _, l := range lines {
			if strings.Contains(l, " "+id) && (strings.Contains(l, "✓") || strings.Contains(l, "✗")) {
				return l
			}
		}
		t.Fatalf("no row %q in\n%s", id, strings.Join(lines, "\n"))
		return ""
	}
	if !strings.Contains(row("out"), "▸ 15 lines") {
		t.Errorf("output hint: %q", row("out"))
	}
	if !strings.Contains(row("exit"), "exit 3") {
		t.Errorf("exit hint: %q", row("exit"))
	}
	if !strings.Contains(row("err"), "no such file: a.go") || strings.Contains(row("err"), "more detail") {
		t.Errorf("error hint: %q", row("err"))
	}
	if strings.Contains(row("none"), "▸") || strings.Contains(row("none"), "exit") {
		t.Errorf("hint on an empty row: %q", row("none"))
	}
	// A hint shows only while collapsed.
	c.SetOpen(true)
	if strings.Contains(row("out"), "▸ 15 lines") {
		t.Errorf("hint on an open row: %q", row("out"))
	}
}

func TestToolErrorHintFitsWidth(t *testing.T) {
	c := toolChat("collapsed", 0)
	runTool(c, "e", "read", "", errors.New(strings.Repeat("long error ", 20)))
	for _, w := range []int{30, 60} {
		for _, l := range strings.Split(view(c, w), "\n") {
			if len([]rune(l)) > w {
				t.Errorf("width %d: line too wide: %q", w, l)
			}
		}
	}
}

func TestToolOutputCap(t *testing.T) {
	for _, tc := range []struct{ lines, total, shown, more int }{
		{10, 25, 10, 15},
		{200, 500, 200, 300},
		{200, 5000, 200, 4800},
		{200, 200, 200, 0},
	} {
		c := toolChat("expanded", tc.lines)
		runTool(c, "x", "shell", numbered(tc.total), nil)
		out := view(c, 80)
		if got := strings.Count(out, "line "); got != tc.shown {
			t.Errorf("%+v: %d lines shown", tc, got)
		}
		tail := fmt.Sprintf("+%d more lines", tc.more)
		if tc.more == 0 {
			tail = "more lines"
		}
		if got := strings.Contains(out, tail); got != (tc.more > 0) {
			t.Errorf("%+v: tail %q present = %v", tc, tail, got)
		}
	}
}

func TestToolOutputIsCleaned(t *testing.T) {
	c := toolChat("expanded", 0)
	out := "\x1b[31mred\x1b[0m text\r\n\x1b[2Jcleared\rprogress 50%\n10%\r50%\r100%\x07\x00\ttab\nplain"
	runTool(c, "x", "shell", out, nil)
	raw := c.View(80)
	for _, bad := range []string{"\x1b[2J", "\r", "\x07", "\x00", "\x1b[31m"} {
		if strings.Contains(raw, bad) {
			t.Errorf("view contains %q", bad)
		}
	}
	got := plain(raw)
	for _, want := range []string{"red text", "progress 50%", "100%", "tab", "plain"} {
		if !strings.Contains(got, want) {
			t.Errorf("view lost %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"cleared", "10%", "50%100%"} {
		if strings.Contains(got, gone) {
			t.Errorf("overwritten text %q still drawn:\n%s", gone, got)
		}
	}
	if c.items[0].output != out {
		t.Error("the stored output changed")
	}
}

func TestToolToggleWhileStreaming(t *testing.T) {
	c := toolChat("collapsed", 0)
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "shell", Args: `{"command":"x"}`})
	c.sel = 1
	c.ToggleCursor() // opened before any output
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Output: numbered(15)}})
	if !strings.Contains(view(c, 80), "line 15") {
		t.Fatalf("output after the toggle is hidden:\n%s", view(c, 80))
	}
}

func TestToolClickWhileRunning(t *testing.T) {
	c := toolChat("collapsed", 0)
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "shell", Args: `{"command":"x"}`})
	c.View(80)
	if i := c.ClickLine(c.spans[0].first); i != 0 {
		t.Fatalf("a running row cannot be clicked: %d", i)
	}
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Output: numbered(15)}})
	if !strings.Contains(view(c, 80), "line 15") {
		t.Fatal("output hidden")
	}
}

func TestToolRowsFromHistoryCollapse(t *testing.T) {
	msgs := []provider.Message{
		{Role: provider.User, Content: "go"},
		{Role: provider.Assistant, ToolCalls: []provider.ToolCall{{ID: "c1", Name: "shell", Args: `{"command":"seq 15"}`}}},
		{Role: provider.ToolRole, ToolCallID: "c1", Content: numbered(15) + "[exit code 1]"},
	}
	var b itemBuilder
	for _, m := range msgs {
		b.add(m)
	}
	c := toolChat("collapsed", 0)
	c.items = b.out
	out := view(c, 80)
	if strings.Contains(out, "line 15") || !strings.Contains(out, "exit 1") {
		t.Fatalf("history row not folded with a hint:\n%s", out)
	}
	c.sel = 0
	c.MoveCursor(-1)
	if c.Selected() < 0 {
		t.Fatal("history row is not collapsible")
	}
	c.ToggleCursor()
	if !strings.Contains(view(c, 80), "line 15") {
		t.Fatal("history row did not open")
	}
}

func TestToolToggleRoundTripKeepsLines(t *testing.T) {
	for _, w := range []int{30, 80} {
		c := toolChat("collapsed", 0)
		runTool(c, "a", "shell", numbered(15), nil)
		runTool(c, "b", "read", "", errors.New("a long error that wraps at narrow widths"))
		view := func(c *chat, w int) string { c.sel = 0; return view(c, w) } // the cursor mark would differ
		before := view(c, w)
		for _, i := range []int{1, 2} {
			c.sel = i
			c.ToggleCursor()
			opened := view(c, w)
			if opened == before {
				t.Errorf("width %d row %d: toggle changed nothing", w, i)
			}
			if strings.Count(opened, "✓ ")+strings.Count(opened, "✗ ") != 2 {
				t.Errorf("width %d: rows duplicated or lost:\n%s", w, opened)
			}
			c.sel = i
			c.ToggleCursor()
			if got := view(c, w); got != before {
				t.Errorf("width %d row %d: round trip differs:\n--before--\n%s\n--after--\n%s", w, i, before, got)
			}
		}
		if got := view(c, w); got != before {
			t.Errorf("width %d changed", w)
		}
	}
}

func TestToolDiffRowFollowsMode(t *testing.T) {
	var diff strings.Builder
	diff.WriteString("@@ -1 +1 @@\n")
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&diff, "+added %d\n", i)
	}
	c := toolChat("expanded", 0)
	c.Apply(agent.ToolStartEvent{ID: "1", Name: "edit"})
	c.Apply(agent.ToolEndEvent{ID: "1", Result: tool.Result{Title: "a.go", Diff: diff.String()}})
	if !strings.Contains(view(c, 80), "+added 59") {
		t.Fatal("expanded mode did not open the diff")
	}
	c.toolOut.output = "collapsed"
	if strings.Contains(view(c, 80), "+added 59") {
		t.Fatal("collapsed mode shows the whole diff")
	}
}

// The setting changes what is drawn, never what is stored or sent.
func TestToolOutputConfigDoesNotChangeSessionOrRequest(t *testing.T) {
	run := func(mode string, lines int) (msgs string, reqs []string) {
		t.Setenv("HOME", t.TempDir())
		root := t.TempDir()
		args, _ := json.Marshal(map[string]string{"path": filepath.Join(root, "a.txt"), "content": numbered(40)})
		call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
			"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
				"function": map[string]any{"name": "write", "arguments": string(args)}}}}}}})
		mock := testutil.NewMock(t,
			[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
			[]string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"})
		store := session.Store{Root: t.TempDir()}
		sess, err := store.New(root, "m")
		if err != nil {
			t.Fatal(err)
		}
		ag := &agent.Agent{
			Provider: provider.NewOpenAI(mock.URL, "", nil), Model: "m", Tools: tool.NewRegistry(tool.Builtins()...),
			Session: sess, Dir: root, Project: project.Project{Dir: root, Root: root},
			Rules: permission.NewRules(new(permission.Mode), permission.Set{}, nil),
		}
		sp := spring()
		sp.ToolOutput, sp.ToolOutputLines = mode, lines
		m, _ := New(Deps{Agent: ag, Store: store, Spring: sp, Config: testConfig()}).Update(tea.WindowSizeMsg{Width: 120, Height: 40})
		a := m.(*app)
		d := newDriver(a)
		d.start(a.Init())
		a.input.SetValue("write it")
		_, cmd := press(a, "enter")
		d.start(cmd)
		d.until(t, func() bool { return !a.running && strings.Contains(plain(a.chat.View(120)), "done") })
		j, _ := json.Marshal(sess.View())
		msgs = strings.ReplaceAll(string(j), root, "ROOT")
		for _, r := range mock.Requests() {
			reqs = append(reqs, strings.ReplaceAll(string(r), root, "ROOT"))
		}
		if _, err := os.Stat(filepath.Join(root, "a.txt")); err != nil {
			t.Fatal(err)
		}
		return msgs, reqs
	}
	m1, r1 := run("collapsed", 200)
	m2, r2 := run("expanded", 10)
	if m1 != m2 {
		t.Errorf("session differs:\n%s\n%s", m1, m2)
	}
	if strings.Join(r1, "\n") != strings.Join(r2, "\n") {
		t.Error("provider requests differ")
	}
}

func TestConfigShowsToolOutputValuesAndNotes(t *testing.T) {
	sp := spring()
	sp.ToolOutput, sp.ToolOutputLines = "errors", 50
	sp.TUINotes = []string{`springcode.jsonc: skipped tui.tool_output_lines: must be a whole number of at least 10; using 200`}
	a, _, _ := settingsApp(t, sp, nil)
	a.openConfig()
	out := plain(a.configViewBox())
	for _, want := range []string{"Tool output", "errors", "Tool output lines", "50", "skipped tui.tool_output_lines"} {
		if !strings.Contains(out, want) {
			t.Errorf("/config missing %q:\n%s", want, out)
		}
	}
	// Unset: the defaults show.
	b, _, _ := settingsApp(t, spring(), nil)
	b.openConfig()
	out = plain(b.configViewBox())
	if !strings.Contains(out, "collapsed") || !strings.Contains(out, "200") {
		t.Errorf("defaults missing:\n%s", out)
	}
}

func TestToolErrorCapAndEscapes(t *testing.T) {
	c := toolChat("errors", 10)
	runTool(c, "e", "read", "", errors.New(numbered(30)))
	out := view(c, 80)
	if !strings.Contains(out, "+") || !strings.Contains(out, "more lines") || strings.Contains(out, "line 30") {
		t.Errorf("error not capped:\n%s", out)
	}
	d := toolChat("collapsed", 0)
	d.Apply(agent.ToolStartEvent{ID: "1", Name: "shell", Args: "{\"command\":\"echo \\u001b[2Jhi\"}"})
	if strings.Contains(d.View(80), "\x1b[2J") {
		t.Error("escape in the command drawn raw")
	}
}

func TestToolShortErrorNotFoldable(t *testing.T) {
	c := toolChat("collapsed", 0)
	runTool(c, "e", "read", "", errors.New("no such file"))
	c.View(80)
	if c.collapsible(c.items[0]) {
		t.Error("a one-line error with no output should not fold")
	}
	runTool(c, "f", "read", "", errors.New(strings.Repeat("long ", 40)))
	c.View(80)
	if !c.collapsible(c.items[1]) {
		t.Error("a truncated error should fold")
	}
}
