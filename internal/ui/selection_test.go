package ui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
)

// captureCopy replaces the OSC 52 writer and returns what was sent.
func captureCopy(t *testing.T) *[]string {
	t.Helper()
	var got []string
	old := writeOSC52
	writeOSC52 = func(s string) { got = append(got, s) }
	t.Cleanup(func() { writeOSC52 = old })
	return &got
}

func selApp(t *testing.T, width int, items ...*item) *app {
	t.Helper()
	a := newTestApp(func(_ context.Context, _ string, out chan<- agent.Event) { out <- agent.TurnDoneEvent{} }).(*app)
	a.Update(tea.WindowSizeMsg{Width: width, Height: 40})
	a.chat.items = append(a.chat.items, items...)
	a.chat.waiting = false
	a.refresh()
	return a
}

func drag(a *app, x0, y0, x1, y1 int) {
	mouse(a, x0, y0, tea.MouseActionPress, tea.MouseButtonLeft)
	mouse(a, x1, y1, tea.MouseActionMotion, tea.MouseButtonLeft)
	mouse(a, x1, y1, tea.MouseActionRelease, tea.MouseButtonLeft)
}

func reply(text string) *item { return &item{kind: itemAssistant, text: text, final: true} }

func TestDragCopiesPlainReplyWithoutBar(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120, &item{kind: itemUser, text: "hello there"}, reply("The quick brown fox"))
	y0, y1 := screenRow(t, a, "hello there"), screenRow(t, a, "The quick")
	drag(a, 0, y0, 60, y1)
	if len(*got) != 1 || (*got)[0] != "hello there\n\nThe quick brown fox" {
		t.Fatalf("copied %q", *got)
	}
}

func TestWrappedParagraphCopiesAsOneLine(t *testing.T) {
	const para = "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu nu xi omicron pi rho sigma tau upsilon"
	copyAt := func(width int) string {
		got := captureCopy(t)
		a := selApp(t, width, reply(para))
		y0 := screenRow(t, a, "alpha")
		y1 := screenRow(t, a, "upsilon")
		drag(a, 0, y0, a.view.Width-1, y1)
		if len(*got) != 1 {
			t.Fatalf("width %d: copied %q", width, *got)
		}
		return (*got)[0]
	}
	narrow, wide := copyAt(70), copyAt(300)
	if narrow != para || wide != para {
		t.Fatalf("narrow %q wide %q", narrow, wide)
	}
	a := selApp(t, 70, reply(para))
	if screenRow(t, a, "upsilon") == screenRow(t, a, "alpha") {
		t.Fatal("setup: paragraph did not wrap")
	}
}

func TestDragAcrossReplyToolAndCode(t *testing.T) {
	got := captureCopy(t)
	code := "Here:\n\n```go\nfunc main() {\n\treturn\n}\n```\n\ndone"
	a := selApp(t, 120, reply("first reply"), &item{kind: itemTool, name: "read", id: "x", text: "a.go", output: "one\ntwo", open: true}, reply(code))
	y0, y1 := screenRow(t, a, "first reply"), screenRow(t, a, "done")
	drag(a, 0, y0, 80, y1)
	if len(*got) != 1 {
		t.Fatalf("copied %q", *got)
	}
	s := (*got)[0]
	for _, bad := range []string{"▌", "✓", "✗", "▸", "▾", "›"} {
		if strings.Contains(s, bad) {
			t.Fatalf("copy has %q: %q", bad, s)
		}
	}
	order := []string{"first reply", "\nRead a.go\n", "one\ntwo", "Here:", "func main() {", "\treturn", "}", "done"}
	pos := 0
	for _, w := range order {
		i := strings.Index(s[pos:], w)
		if i < 0 {
			t.Fatalf("%q not in order in %q", w, s)
		}
		pos += i + len(w)
	}
	for _, l := range strings.Split(s, "\n") {
		if l != strings.TrimRight(l, " ") {
			t.Fatalf("trailing space in %q", l)
		}
	}
}

func TestClickDoesNotCopyButToggles(t *testing.T) {
	got := captureCopy(t)
	a := tidyApp(t)
	a.follow = false
	a.view.GotoTop()
	y := screenRow(t, a, "thought 1.0s")
	click(a, 3, y)
	if len(*got) != 0 {
		t.Fatalf("click copied %q", *got)
	}
	if !strings.Contains(plain(a.View()), "r1") {
		t.Fatal("click did not toggle")
	}
}

func TestDragFromHeaderDoesNotToggle(t *testing.T) {
	got := captureCopy(t)
	a := tidyApp(t)
	a.follow = false
	a.view.GotoTop()
	y := screenRow(t, a, "thought 1.0s")
	drag(a, 3, y, 20, y)
	if strings.Contains(plain(a.View()), "r1") {
		t.Fatal("drag toggled the row")
	}
	if len(*got) != 1 {
		t.Fatalf("copied %q", *got)
	}
}

func TestZeroLengthDragCopiesNothing(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120, reply("some words here"))
	y := screenRow(t, a, "some words")
	mouse(a, 5, y, tea.MouseActionPress, tea.MouseButtonLeft)
	mouse(a, 9, y, tea.MouseActionMotion, tea.MouseButtonLeft)
	mouse(a, 5, y, tea.MouseActionMotion, tea.MouseButtonLeft)
	mouse(a, 5, y, tea.MouseActionRelease, tea.MouseButtonLeft)
	if len(*got) != 0 || a.copyNote != "" {
		t.Fatalf("copied %q note %q", *got, a.copyNote)
	}
}

func TestSelectionWheelStillScrolls(t *testing.T) {
	a := selApp(t, 120)
	for i := 0; i < 40; i++ {
		a.chat.items = append(a.chat.items, reply("para "+itoa(i)))
	}
	a.refresh()
	off := a.view.YOffset
	mouse(a, 3, 3, tea.MouseActionPress, tea.MouseButtonWheelUp)
	if a.view.YOffset >= off {
		t.Fatal("wheel did not scroll")
	}
}

func TestDragAtBottomEdgeScrollsAndExtends(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120)
	for i := 0; i < 60; i++ {
		a.chat.items = append(a.chat.items, reply("para "+itoa(i)))
	}
	a.refresh()
	a.follow = false
	a.view.GotoTop()
	mouse(a, 0, 1, tea.MouseActionPress, tea.MouseButtonLeft)
	last := a.view.Height - 1
	_, cmd := a.Update(tea.MouseMsg{X: 30, Y: last, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft, Type: tea.MouseLeft})
	if cmd == nil {
		t.Fatal("no edge tick started")
	}
	for i := 0; i < 5; i++ {
		a.Update(selTickMsg{})
	}
	if a.view.YOffset != 5 {
		t.Fatalf("offset %d, want 5", a.view.YOffset)
	}
	vl := strings.Split(plain(a.view.View()), "\n")[:a.view.Height] // before the note takes a row
	mouse(a, 30, last, tea.MouseActionRelease, tea.MouseButtonLeft)
	if len(*got) != 1 {
		t.Fatalf("copied %q", *got)
	}
	// the last copied row is the one now under the pointer
	rows := strings.Split((*got)[0], "\n")
	want := ""
	for i := len(vl) - 1; i >= 0 && want == ""; i-- {
		want = strings.TrimSpace(vl[i])
	}
	if rows[len(rows)-1] != want {
		t.Fatalf("last row %q, want the one under the pointer %q ", rows[len(rows)-1], want)
	}
}

func TestSelectionSurvivesChatGrowth(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120, reply("stable one"), reply("stable two"))
	y0, y1 := screenRow(t, a, "stable one"), screenRow(t, a, "stable two")
	mouse(a, 0, y0, tea.MouseActionPress, tea.MouseButtonLeft)
	mouse(a, 30, y1, tea.MouseActionMotion, tea.MouseButtonLeft)
	a.chat.items = append(a.chat.items, reply("late arrival"))
	a.chat.Apply(agent.TextEvent{Text: "streaming"})
	a.refresh()
	mouse(a, 30, y1, tea.MouseActionRelease, tea.MouseButtonLeft)
	if len(*got) != 1 || (*got)[0] != "stable one\n\nstable two" {
		t.Fatalf("copied %q", *got)
	}
}

func TestCopyNoteShowsAndExpires(t *testing.T) {
	captureCopy(t)
	a := selApp(t, 120, reply("twelve chars"))
	y := screenRow(t, a, "twelve")
	drag(a, 0, y, 40, y)
	if !strings.Contains(plain(a.View()), "copied 12 characters") {
		t.Fatalf("no note:\n%s", plain(a.View()))
	}
	a.Update(copyNoteMsg{seq: a.copySeq - 1}) // stale timer
	if a.copyNote == "" {
		t.Fatal("stale timer cleared the note")
	}
	a.Update(copyNoteMsg{seq: a.copySeq})
	if strings.Contains(plain(a.View()), "copied 12") {
		t.Fatal("note did not expire")
	}
}

func TestSelectionIgnoredWithDialog(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120, reply("hidden text"))
	y := screenRow(t, a, "hidden")
	a.dlg = &listDialog{}
	drag(a, 0, y, 40, y)
	if len(*got) != 0 || a.chat.mark != nil {
		t.Fatal("selection ran under a dialog")
	}
}

func TestSelectionClearsOnKeyAndWheel(t *testing.T) {
	captureCopy(t)
	a := selApp(t, 120, reply("highlight me"))
	y := screenRow(t, a, "highlight")
	drag(a, 0, y, 40, y)
	if !strings.Contains(a.chat.View(a.chatWidth()), "\x1b[7m") {
		t.Fatal("no reverse video on the selection")
	}
	tap(a, "esc")
	if a.chat.mark != nil || strings.Contains(a.view.View(), "\x1b[7m") {
		t.Fatal("key did not clear the selection")
	}
}

func TestCellsText(t *testing.T) {
	cases := []struct {
		name   string
		line   string
		lo, hi int
		want   string
		wantLo int
		wantHi int
	}{
		{"ascii", "hello world", 2, 7, "llo w", 2, 7},
		{"cjk whole", "ab日本語cd", 2, 6, "日本", 2, 6},
		{"cjk half cell start", "ab日本語cd", 3, 5, "日本", 2, 6},
		{"cjk half cell end", "ab日本語cd", 2, 3, "日", 2, 4},
		{"ansi", "\x1b[1mbold\x1b[0m plain", 2, 8, "ld pla", 2, 8},
		{"past end", "abc", 1, 99, "bc", 1, 3},
	}
	for _, c := range cases {
		got, lo, hi := cellsText(c.line, c.lo, c.hi)
		if got != c.want || lo != c.wantLo || hi != c.wantHi {
			t.Errorf("%s: got %q [%d,%d) want %q [%d,%d)", c.name, got, lo, hi, c.want, c.wantLo, c.wantHi)
		}
	}
}

func TestCopyKeepsSelectedBlankLines(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120, reply("top"), reply("bottom"))
	y0, y1 := screenRow(t, a, "top"), screenRow(t, a, "bottom")
	// from the middle of "top" to the middle of "bottom": the blank row between stays
	drag(a, 2, y0, 20, y1)
	if len(*got) != 1 || (*got)[0] != "top\n\nbottom" {
		t.Fatalf("copied %q", *got)
	}
	// ends resting on blank rows add nothing
	*got = nil
	drag(a, 0, y0+1, 10, y1)
	if len(*got) != 1 || (*got)[0] != "bottom" {
		t.Fatalf("copied %q", *got)
	}
}

func TestCopyStripsToolIconAndCursor(t *testing.T) {
	got := captureCopy(t)
	a := selApp(t, 120, &item{kind: itemTool, name: "read", id: "x", text: "a.go", output: "one"})
	a.chat.sel = 1 // the cursor marker shows on the row
	a.refresh()
	y := screenRow(t, a, "Read a.go")
	drag(a, 0, y, 60, y)
	if len(*got) != 1 || (*got)[0] != "Read a.go" {
		t.Fatalf("copied %q", *got)
	}
}

func TestWideRenderIsCachedWhileSelecting(t *testing.T) {
	captureCopy(t)
	a := selApp(t, 120, reply("one **bold** reply"), reply("two"))
	y := screenRow(t, a, "one")
	mouse(a, 0, y, tea.MouseActionPress, tea.MouseButtonLeft)
	mouse(a, 20, y, tea.MouseActionMotion, tea.MouseButtonLeft)
	old := renderMarkdown
	calls := 0
	renderMarkdown = func(text string, w int) (string, error) { calls++; return old(text, w) }
	defer func() { renderMarkdown = old }()
	for i := 0; i < 5; i++ {
		mouse(a, 20+i, y, tea.MouseActionMotion, tea.MouseButtonLeft)
		a.refresh()
	}
	if calls != 0 {
		t.Fatalf("renderMarkdown ran %d times during a held selection", calls)
	}
}

func TestSelectionDoesNotChangeLayout(t *testing.T) {
	captureCopy(t)
	a := selApp(t, 120, reply("one"), reply("two"), reply("three"))
	before := strings.Count(a.chat.View(a.chatWidth()), "\n")
	y0, y1 := screenRow(t, a, "one"), screenRow(t, a, "three")
	mouse(a, 0, y0, tea.MouseActionPress, tea.MouseButtonLeft)
	mouse(a, 20, y1, tea.MouseActionMotion, tea.MouseButtonLeft)
	if got := strings.Count(a.chat.View(a.chatWidth()), "\n"); got != before {
		t.Fatalf("selection changed the line count %d -> %d", before, got)
	}
	if !strings.Contains(a.chat.View(a.chatWidth()), "\x1b[7m") {
		t.Fatal("no highlight")
	}
}
