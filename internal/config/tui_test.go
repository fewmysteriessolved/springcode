package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func loadTUI(t *testing.T, body string) Spring {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	writeFile(t, filepath.Join(dir, "springcode.jsonc"), body)
	_, s, err := LoadAll(LoadOptions{OpencodeGlobal: filepath.Join(dir, "none.json"), SpringGlobal: filepath.Join(dir, "springcode.jsonc"), ProjectDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTUIDefaults(t *testing.T) {
	s := loadTUI(t, `{}`)
	if s.ToolOutput != "collapsed" || s.ToolOutputLines != 200 || len(s.TUINotes) != 0 {
		t.Fatalf("got %q %d %v", s.ToolOutput, s.ToolOutputLines, s.TUINotes)
	}
}

func TestTUIValues(t *testing.T) {
	for _, mode := range []string{"collapsed", "expanded", "errors"} {
		s := loadTUI(t, `{"tui": {"tool_output": "`+mode+`", "tool_output_lines": 10}}`)
		if s.ToolOutput != mode || s.ToolOutputLines != 10 || len(s.TUINotes) != 0 {
			t.Fatalf("%s: got %q %d %v", mode, s.ToolOutput, s.ToolOutputLines, s.TUINotes)
		}
	}
}

func TestTUIBadValuesFallBackWithNote(t *testing.T) {
	for _, body := range []string{
		`{"tui": {"tool_output": "wide"}}`,
		`{"tui": {"tool_output": 3}}`,
		`{"tui": {"tool_output_lines": 9}}`,
		`{"tui": {"tool_output_lines": 12.5}}`,
		`{"tui": {"tool_output_lines": "50"}}`,
		`{"tui": "yes"}`,
	} {
		s := loadTUI(t, body)
		if s.ToolOutput != "collapsed" || s.ToolOutputLines != 200 {
			t.Errorf("%s: got %q %d", body, s.ToolOutput, s.ToolOutputLines)
		}
		if len(s.TUINotes) != 1 || !strings.Contains(s.TUINotes[0], "tui") {
			t.Errorf("%s: notes %v", body, s.TUINotes)
		}
	}
}

func TestTUIOneBadKeyKeepsTheOther(t *testing.T) {
	s := loadTUI(t, `{"tui": {"tool_output": "expanded", "tool_output_lines": 3}}`)
	if s.ToolOutput != "expanded" || s.ToolOutputLines != 200 || len(s.TUINotes) != 1 {
		t.Fatalf("got %q %d %v", s.ToolOutput, s.ToolOutputLines, s.TUINotes)
	}
}
