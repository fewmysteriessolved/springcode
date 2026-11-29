package sections

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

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
