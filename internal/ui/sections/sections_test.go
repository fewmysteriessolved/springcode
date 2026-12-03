package sections

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/fewmysteriessolved/springcode/internal/snapshot"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/ui/panel"
)

func view(id string, s panel.State, w int) string {
	for _, sec := range panel.Sections([]string{id}) {
		return ansi.Strip(sec.View(s, w))
	}
	return "MISSING " + id
}

func TestContextSection(t *testing.T) {
	s := panel.State{Window: 32768, Breakdown: tokens.Breakdown{System: 1100, Tools: 2300, Chat: 15000, Total: 18400}}
	out := view("context", s, 60)
	for _, want := range []string{"18.4k / 32.8k", "56%"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	rows := strings.Split(out, "\n")
	if len(rows) != 5 {
		t.Fatalf("want 5 rows, got %d:\n%s", len(rows), out)
	}
	for i, p := range [][2]string{{"system", "1.1k"}, {"tools", "2.3k"}, {"chat", "15.0k"}} {
		r := rows[2+i]
		if !strings.HasPrefix(r, p[0]) || !strings.HasSuffix(r, p[1]) || ansi.StringWidth(r) != 60 {
			t.Errorf("row %q: want %s left, %s right, width 60", r, p[0], p[1])
		}
	}
	// At the real sidebar width the breakdown must not wrap.
	narrow := strings.Split(view("context", s, 29), "\n")
	if len(narrow) != 5 {
		t.Errorf("breakdown wraps at width 29: %d rows", len(narrow))
	}
	if bar := strings.Split(out, "\n")[1]; len([]rune(bar)) != 60 {
		t.Errorf("bar is %d cells, want 60", len([]rune(bar)))
	}
}

func TestContextUnknown(t *testing.T) {
	s := panel.State{Breakdown: tokens.Breakdown{Total: 18400}}
	out := view("context", s, 40)
	if !strings.Contains(out, "18.4k / ?") || strings.Contains(out, "%") {
		t.Errorf("unexpected:\n%s", out)
	}
	if strings.Contains(out, "█") {
		t.Errorf("bar should be empty:\n%s", out)
	}
}

func TestFilesSection(t *testing.T) {
	s := panel.State{Files: []snapshot.FileStat{
		{Path: "a.go", Added: 24, Removed: 3},
		{Path: "internal/very/long/path/to/some/file.go", Added: 1, Removed: 0},
	}}
	lines := strings.Split(view("files", s, 28), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "a.go") || !strings.HasSuffix(lines[0], "+24 -3") {
		t.Fatalf("bad rows: %q", lines)
	}
	if !strings.HasPrefix(lines[1], "…") || !strings.HasSuffix(lines[1], "file.go        +1 -0") && !strings.Contains(lines[1], "file.go") {
		t.Errorf("long path not truncated from the left: %q", lines[1])
	}
	if w := ansi.StringWidth(lines[1]); w != 28 {
		t.Errorf("row width %d, want 28", w)
	}
}

func TestFilesEmpty(t *testing.T) {
	if out := view("files", panel.State{}, 30); !strings.Contains(out, "no changes yet") {
		t.Errorf("got %q", out)
	}
	out := view("files", panel.State{FilesErr: errors.New("git not found")}, 30)
	if !strings.Contains(out, "git not found") {
		t.Errorf("got %q", out)
	}
}

func TestModelSection(t *testing.T) {
	out := view("model", panel.State{ModelName: "qwen", ProviderName: "local"}, 30)
	if out != "qwen\nlocal" {
		t.Errorf("got %q", out)
	}
}

func TestSectionOrder(t *testing.T) {
	got := panel.Sections([]string{"files", "nope", "model"})
	if len(got) != 2 || got[0].ID() != "files" || got[1].ID() != "model" {
		t.Errorf("got %v", got)
	}
}

const wantLogo = `╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱
 code
█▀▀▀ █▀▀█ █▀▀█ ▀█▀ █▄ █ █▀▀▀
▀▀▀█ █▀▀▀ █▀█▀  █  █ ▀█ █ ▀█
▀▀▀▀ ▀    ▀  ▀ ▀▀▀ ▀  ▀ ▀▀▀▀
╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱╱`

func TestLogoArt(t *testing.T) {
	if got := view("logo", panel.State{}, 32); got != wantLogo {
		t.Errorf("got:\n%s\nwant:\n%s", got, wantLogo)
	}
	for _, sec := range panel.Sections([]string{"logo"}) {
		if sec.Title() != "" {
			t.Errorf("logo title = %q, want none", sec.Title())
		}
	}
}

func TestLogoNarrow(t *testing.T) {
	if got := view("logo", panel.State{}, 20); got != "spring" {
		t.Errorf("got %q", got)
	}
}

func TestLogoGradient(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)
	var raw string
	for _, sec := range panel.Sections([]string{"logo"}) {
		raw = sec.View(panel.State{}, 32)
	}
	rows := strings.Split(raw, "\n")
	row := rows[2]
	i := strings.Index(row, "█")     // first letter column
	j := strings.LastIndex(row, "▀") // last letter column
	// The escape sequence just before each glyph carries its colour.
	colour := func(row string, at int) string { return row[strings.LastIndex(row[:at], "\x1b["):at] }
	if a, b := colour(row, i), colour(row, j); a == b || a == "" || b == "" {
		t.Errorf("first and last columns share a colour: %q %q", a, b)
	}
}

func TestSessionSection(t *testing.T) {
	home, _ := os.UserHomeDir()
	got := view("session", panel.State{SessionTitle: "fix the bug", Dir: home + "/code/app"}, 29)
	if got != "fix the bug\n~/code/app" {
		t.Errorf("got %q", got)
	}
	got = view("session", panel.State{Dir: "/srv/x"}, 29)
	if got != "new session\n/srv/x" {
		t.Errorf("got %q", got)
	}
	got = view("session", panel.State{SessionTitle: "a very long title that does not fit at all", Dir: home + "/projects/deep/nested/myapp"}, 16)
	if got != "a very long tit…\n~/…/nested/myapp" {
		t.Errorf("got %q", got)
	}
	if got := view("session", panel.State{Dir: "/a/b/c/d/e/f/g/hhhhhhhhhh"}, 12); ansi.StringWidth(strings.Split(got, "\n")[1]) > 12 {
		t.Errorf("path too wide: %q", got)
	}
}

func TestMCPSection(t *testing.T) {
	if out := view("mcp", panel.State{}, 29); out != "None" {
		t.Fatalf("empty = %q", out)
	}
	s := panel.State{
		MCPs: []panel.MCPServer{
			{Name: "github", Kind: "stdio", State: "running", Tools: 5},
			{Name: "context7", Kind: "remote", State: "off"},
			{Name: "fs", Kind: "stdio", State: "failed", Reason: "exec: npx: not found"},
			{Name: "slow", Kind: "stdio", State: "starting"},
		},
		Breakdown: tokens.Breakdown{ToolsBy: map[string]int{"builtin": 1400, "github": 1234}},
	}
	rows := strings.Split(view("mcp", s, 29), "\n")
	if len(rows) != 5 {
		t.Fatalf("want 5 rows (4 servers + error line), got %d:\n%s", len(rows), view("mcp", s, 29))
	}
	if !strings.HasPrefix(rows[0], "●") || !strings.Contains(rows[0], "github") || !strings.HasSuffix(rows[0], "running · 1.2k") {
		t.Errorf("running row: %q", rows[0])
	}
	for i, r := range rows {
		if w := ansi.StringWidth(r); w > 29 {
			t.Errorf("row %d width %d > 29: %q", i, w, r)
		}
	}
	if w := ansi.StringWidth(rows[0]); w != 29 {
		t.Errorf("row width %d, want 29", w)
	}
	if !strings.HasPrefix(rows[1], "○") || !strings.Contains(rows[1], "context7") || !strings.HasSuffix(rows[1], "off") {
		t.Errorf("off row: %q", rows[1])
	}
	if !strings.HasPrefix(rows[2], "✗") || !strings.Contains(rows[2], "fs") || !strings.HasSuffix(rows[2], "failed") {
		t.Errorf("failed row: %q", rows[2])
	}
	if !strings.Contains(rows[3], "npx: not found") {
		t.Errorf("error detail missing: %q", rows[3])
	}
	if !strings.HasPrefix(rows[4], "◐") || !strings.HasSuffix(rows[4], "starting") {
		t.Errorf("starting row: %q", rows[4])
	}
}

// With an MCP server running, the tools row is split by source: builtin
// first, then each running server.
func TestContextSectionPerServer(t *testing.T) {
	s := panel.State{
		Window: 32768,
		Breakdown: tokens.Breakdown{System: 1100, Tools: 2600, Chat: 100, Total: 3800,
			ToolsBy: map[string]int{"builtin": 1400, "filesystem": 1200}},
		MCPs: []panel.MCPServer{
			{Name: "filesystem", State: "running", Tools: 3},
			{Name: "off-one", State: "off"},
		},
	}
	rows := strings.Split(view("context", s, 29), "\n")
	if len(rows) != 7 {
		t.Fatalf("want 7 rows, got %d:\n%s", len(rows), strings.Join(rows, "\n"))
	}
	want := [][2]string{{"system", "1.1k"}, {"tools", "2.6k"}, {"  builtin", "1.4k"}, {"  filesystem", "1.2k"}, {"chat", "100"}}
	for i, p := range want {
		r := rows[2+i]
		if !strings.HasPrefix(r, p[0]) || !strings.HasSuffix(r, p[1]) || ansi.StringWidth(r) != 29 {
			t.Errorf("row %q: want %q left, %q right, width 29", r, p[0], p[1])
		}
	}
	// No running server: no split.
	s.MCPs[0].State = "failed"
	if rows := strings.Split(view("context", s, 29), "\n"); len(rows) != 5 {
		t.Errorf("split shown with no server running:\n%s", strings.Join(rows, "\n"))
	}
}

// The skill tool gets its own sub-row, with or without an MCP server.
func TestContextSectionSkillsRow(t *testing.T) {
	s := panel.State{
		Window: 32768,
		Breakdown: tokens.Breakdown{System: 1100, Tools: 1700, Chat: 100, Total: 2900,
			ToolsBy: map[string]int{"builtin": 1400, "skills": 300}},
	}
	rows := strings.Split(view("context", s, 29), "\n")
	want := [][2]string{{"system", "1.1k"}, {"tools", "1.7k"}, {"  builtin", "1.4k"}, {"  skills", "300"}, {"chat", "100"}}
	if len(rows) != 2+len(want) {
		t.Fatalf("want %d rows, got %d:\n%s", 2+len(want), len(rows), strings.Join(rows, "\n"))
	}
	for i, p := range want {
		r := rows[2+i]
		if !strings.HasPrefix(r, p[0]) || !strings.HasSuffix(r, p[1]) || ansi.StringWidth(r) != 29 {
			t.Errorf("row %q: want %q left, %q right, width 29", r, p[0], p[1])
		}
	}
	// With a server running too: builtin, skills, then the server.
	s.Breakdown.ToolsBy["github"] = 1200
	s.MCPs = []panel.MCPServer{{Name: "github", State: "running"}}
	rows = strings.Split(view("context", s, 29), "\n")
	if len(rows) != 8 || !strings.HasPrefix(rows[4], "  builtin") || !strings.HasPrefix(rows[5], "  skills") || !strings.HasPrefix(rows[6], "  github") {
		t.Errorf("rows wrong:\n%s", strings.Join(rows, "\n"))
	}
}

func TestModelSectionLast(t *testing.T) {
	s := panel.State{ModelName: "m", ProviderName: "p"}
	if out := view("model", s, 30); strings.Contains(out, "last:") {
		t.Errorf("last shown before first request:\n%s", out)
	}
	s.Speed = panel.Speed{Has: true, Think: 3200 * time.Millisecond, TokPerSec: 41.3}
	if out := view("model", s, 30); !strings.Contains(out, "last: 3.2s · 41.3 tok/s") {
		t.Errorf("missing last line:\n%s", out)
	}
}

func TestContextInstructionsRow(t *testing.T) {
	s := panel.State{Window: 32768, Breakdown: tokens.Breakdown{System: 1100, Instructions: 700, Tools: 2300, Chat: 15000, Total: 19100}}
	rows := strings.Split(view("context", s, 40), "\n")
	if len(rows) != 6 {
		t.Fatalf("want 6 rows, got %d:\n%s", len(rows), strings.Join(rows, "\n"))
	}
	for i, p := range [][2]string{{"system", "1.1k"}, {"instructions", "700"}, {"tools", "2.3k"}, {"chat", "15.0k"}} {
		if r := rows[2+i]; !strings.HasPrefix(r, p[0]) || !strings.HasSuffix(r, p[1]) {
			t.Errorf("row %d %q: want %s ... %s", i, r, p[0], p[1])
		}
	}
	// Hidden at 0 (TestContextSection has five rows), and it fits the sidebar.
	if n := len(strings.Split(view("context", s, 29), "\n")); n != 6 {
		t.Errorf("wraps at width 29: %d rows", n)
	}
}

func TestAgentIconRetrying(t *testing.T) {
	if icon, _ := AgentIcon("retrying in 4s (2/10)"); icon != "◐" {
		t.Fatalf("icon %q", icon)
	}
}

func todoState(n int) panel.State {
	var s panel.State
	for i := 0; i < n; i++ {
		s.Todos = append(s.Todos, panel.Todo{Content: "item " + string(rune('a'+i)), Status: "pending"})
	}
	return s
}

func TestTodoSectionHiddenWhenEmpty(t *testing.T) {
	if out := view("todo", panel.State{}, 40); out != "" {
		t.Errorf("empty list shows %q", out)
	}
}

func TestTodoSectionMarkers(t *testing.T) {
	s := panel.State{Todos: []panel.Todo{
		{Content: "done thing", Status: "completed"}, {Content: "doing thing", Status: "in_progress"}, {Content: "later thing", Status: "pending"}, {Content: "dropped thing", Status: "cancelled"},
	}}
	for _, w := range []int{60, 29} {
		rows := strings.Split(view("todo", s, w), "\n")
		want := []string{"[x] done thing", "[•] doing thing", "[ ] later thing", "[-] dropped thing"}
		if len(rows) != len(want) {
			t.Fatalf("width %d: %d rows:\n%v", w, len(rows), rows)
		}
		for i, r := range rows {
			if strings.TrimRight(r, " ") != want[i] {
				t.Errorf("width %d row %d: %q, want %q", w, i, r, want[i])
			}
		}
	}
	if sec := panel.Sections([]string{"todo"}); len(sec) != 1 || sec[0].Title() != "Todo" {
		t.Error("section title")
	}
}

func TestTodoSectionHighlightsInProgress(t *testing.T) {
	prev := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(prev)
	s := panel.State{Todos: []panel.Todo{{Content: "a", Status: "pending"}, {Content: "b", Status: "in_progress"}}}
	for _, sec := range panel.Sections([]string{"todo"}) {
		rows := strings.Split(sec.View(s, 30), "\n")
		if rows[0] == ansi.Strip(rows[0]) && rows[1] == ansi.Strip(rows[1]) || rows[0] == rows[1] {
			t.Skip("no colour in this environment")
		}
		if ansi.Strip(rows[1]) != "[•] b" || strings.Count(rows[1], "\x1b") <= strings.Count(rows[0], "\x1b") {
			t.Errorf("in-progress row not highlighted: %q vs %q", rows[1], rows[0])
		}
	}
}

func TestTodoSectionTruncatesAndCaps(t *testing.T) {
	long := panel.State{Todos: []panel.Todo{{Content: "a very long todo item that cannot fit in the sidebar column", Status: "pending"}}}
	for _, w := range []int{29, 12} {
		row := view("todo", long, w)
		if ansi.StringWidth(row) > w || !strings.HasSuffix(row, "…") {
			t.Errorf("width %d: %q", w, row)
		}
	}
	for _, w := range []int{60, 29} {
		rows := strings.Split(view("todo", todoState(10), w), "\n")
		if len(rows) != 10 || strings.Contains(strings.Join(rows, ""), "more") {
			t.Errorf("width %d: ten items need no cap: %d rows", w, len(rows))
		}
		rows = strings.Split(view("todo", todoState(14), w), "\n")
		if len(rows) != 10 || strings.TrimSpace(rows[9]) != "+5 more" || !strings.HasSuffix(rows[8], "item i") {
			t.Errorf("width %d: %d rows, last %q", w, len(rows), rows[len(rows)-1])
		}
	}
}
