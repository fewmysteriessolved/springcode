package prompts_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/prompts"
)

func known(name string) bool {
	return slices.Contains(tool.Names, name) || strings.HasPrefix(name, "mcp_") || name == "background"
}

func TestRenderTool(t *testing.T) {
	for _, c := range []struct {
		in, want string
		tools    []string
	}{
		{"use ${TOOL:read} now", "use read now", []string{"read"}},
		{"use ${TOOL:read} now", "use read now", nil},
		{"a ${TOOL:fancy_name}", "a fancy_name", []string{"fancy_name"}},
		{"keep ${DIR} ${DATE}", "keep ${DIR} ${DATE}", nil},
	} {
		if got := prompts.Render(c.in, c.tools); got != c.want {
			t.Errorf("Render(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestRenderIf(t *testing.T) {
	for _, c := range []struct {
		name, in, want string
		tools          []string
	}{
		{"kept", "a${IF:shell} b${END}.", "a b.", []string{"shell"}},
		{"dropped", "a${IF:shell} b${END}.", "a.", []string{"read"}},
		{"alone dropped", "x\n${IF:shell}gone\n${END}\ny", "x\ny", nil},
		{"alone dropped last", "x\n${IF:shell}gone${END}", "x\n", nil},
		{"alone kept", "x\n${IF:shell}stay${END}\ny", "x\nstay\ny", []string{"shell"}},
		{"two", "${IF:a}1${END}${IF:b}2${END}", "2", []string{"b"}},
	} {
		if got := prompts.Render(c.in, c.tools); got != c.want {
			t.Errorf("%s: Render = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRenderPlainTextUntouched(t *testing.T) {
	in := "plain $ { text } ${DIR}\nline"
	got := prompts.Render(in, []string{"read"})
	if got != in || prompts.Render(got, nil) != in {
		t.Fatalf("plain text changed: %q", got)
	}
}

func TestCheckRejects(t *testing.T) {
	for name, in := range map[string]string{
		"unknown tool":  "${TOOL:nope}",
		"unknown if":    "${IF:nope}x${END}",
		"missing end":   "${IF:read}x",
		"stray end":     "x${END}",
		"nested":        "${IF:read}${IF:edit}x${END}${END}",
		"unterminated":  "${TOOL:read",
		"unterminated2": "${IF:read",
	} {
		if err := prompts.Check(in, known); err == nil {
			t.Errorf("%s: Check(%q) = nil", name, in)
		}
	}
	for _, ok := range []string{"${TOOL:read} ${IF:shell}x${END}", "${TOOL:mcp_srv_do}", "${DIR} ${ID} ${AGENT}"} {
		if err := prompts.Check(ok, known); err != nil {
			t.Errorf("Check(%q) = %v", ok, err)
		}
	}
}

// Every embedded text uses placeholders correctly.
func TestEmbeddedTextsAreValid(t *testing.T) {
	var files []string
	for _, g := range []string{"*.txt", "tools/*.txt"} {
		m, _ := filepath.Glob(g)
		files = append(files, m...)
	}
	if len(files) < 10 {
		t.Fatalf("found only %d texts", len(files))
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if err := prompts.Check(string(b), known); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}

func TestStallPrompt(t *testing.T) {
	s := prompts.Stall()
	for _, want := range []string{"not the coding agent", `"stalled"`, "background task or a sub-agent"} {
		if !strings.Contains(s, want) {
			t.Errorf("stall.txt lacks %q", want)
		}
	}
	if got := prompts.Render(s, nil); got != s {
		t.Error("stall.txt has placeholders")
	}
}
