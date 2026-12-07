package ui

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/ui/sections"
)

// toolView is how tool output shows (tui.tool_output and
// tui.tool_output_lines). The zero value is the default: collapsed, 200 lines.
type toolView struct {
	output string
	lines  int
}

// mode is the effective tui.tool_output.
func (v toolView) mode() string {
	if v.output == "" {
		return config.ToolOutputCollapsed
	}
	return v.output
}

// capLines is how many lines an open row shows.
func (v toolView) capLines() int {
	if v.lines < config.MinToolOutputLines {
		return config.DefaultToolOutputLines
	}
	return v.lines
}

// cleanOutput is tool output made safe to draw: escape sequences are
// dropped, and so is every control character except tab and newline.
// (A carriage return would move the cursor and overwrite the line.)
func cleanOutput(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = ansi.Strip(s)
	if strings.Contains(s, "\r") {
		// A carriage return sends the cursor back: only what follows the last
		// one on a line stays visible.
		ls := strings.Split(s, "\n")
		for i, l := range ls {
			if j := strings.LastIndex(l, "\r"); j >= 0 {
				ls[i] = l[j+1:]
			}
		}
		s = strings.Join(ls, "\n")
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n':
			return r
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return -1
		}
		return r
	}, s)
}

// cleanLine is cleanOutput for a text that is drawn on one line.
func cleanLine(s string) string {
	return strings.ReplaceAll(cleanOutput(s), "\n", " ")
}

// exitCode is the code of a failed shell call: the shell tool ends its
// output with "[exit code N]". 0 when the call did not fail that way.
func exitCode(it *item) int {
	if it.name != "shell" {
		return 0
	}
	out := strings.TrimRight(it.output, " \r\n")
	i := strings.LastIndex(out, "\n") + 1
	last := out[i:]
	if !strings.HasPrefix(last, "[exit code ") || !strings.HasSuffix(last, "]") {
		return 0
	}
	n, err := strconv.Atoi(last[len("[exit code ") : len(last)-1])
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// shownOutput is the text a finished tool row shows as its output: the
// result's, except that todowrite shows the list it was given, as the
// sidebar does.
func shownOutput(it *item) string {
	if it.name == "question" && it.err == nil && it.args != "" {
		return shownQuestions(it)
	}
	if it.name != "todowrite" || it.err != nil || it.args == "" {
		return it.output
	}
	var in struct {
		Todos []struct{ Content, Status string }
	}
	if json.Unmarshal([]byte(it.args), &in) != nil || len(in.Todos) == 0 {
		return it.output
	}
	lines := make([]string, len(in.Todos))
	for i, t := range in.Todos {
		mark, _ := sections.TodoMarker(t.Status)
		lines[i] = mark + " " + strings.Join(strings.Fields(t.Content), " ")
	}
	return strings.Join(lines, "\n")
}

// shownQuestions is the question tool's row: each question with the answers
// the user gave, taken from the result text in the order the questions were
// asked. The result as it is when it does not fit.
func shownQuestions(it *item) string {
	var in struct {
		Questions []struct{ Question string }
	}
	const prefix, suffix = "User has answered your questions: ", `". You can now continue`
	rest, ok := strings.CutPrefix(it.output, prefix)
	if json.Unmarshal([]byte(it.args), &in) != nil || len(in.Questions) == 0 || !ok {
		return it.output
	}
	var lines []string
	for i, q := range in.Questions {
		head := `"` + q.Question + `"="`
		var rest2 string
		if rest2, ok = strings.CutPrefix(rest, head); !ok {
			return it.output
		}
		end := strings.Index(rest2, suffix)
		if i+1 < len(in.Questions) {
			end = strings.Index(rest2, `", "`+in.Questions[i+1].Question+`"="`)
		}
		if end < 0 {
			return it.output
		}
		lines = append(lines, cleanLine(q.Question), "  → "+cleanLine(rest2[:end]))
		rest = rest2[end:]
		if i+1 < len(in.Questions) {
			rest = strings.TrimPrefix(rest, `", `)
		}
	}
	return strings.Join(lines, "\n")
}

// toolFailed reports whether a finished call errored or its shell exited
// with a non-zero code.
func toolFailed(it *item) bool {
	return !it.running && (it.err != nil || exitCode(it) != 0)
}

// toolOpen reports whether a tool row shows all it has: the user's choice
// when they made one, else what tui.tool_output says.
func (c *chat) toolOpen(it *item) bool {
	switch {
	case it.name == "todowrite":
		return true // the list is the call's whole point: never folded
	case it.expanded:
		return true
	case it.toggled:
		return it.open
	case it.open:
		return true
	}
	switch c.toolOut.output {
	case config.ToolOutputExpanded:
		return true
	case config.ToolOutputErrors:
		return toolFailed(it)
	}
	return false
}

// toolHint is what a folded row says after its name: the first line of an
// error, "exit N", or how many lines are folded. "" when there is nothing
// to say.
func toolHint(it *item) string {
	switch {
	case it.err != nil:
		first, _, _ := strings.Cut(strings.TrimSpace(cleanOutput(it.err.Error())), "\n")
		return strings.TrimSpace(first)
	case exitCode(it) != 0:
		return "exit " + strconv.Itoa(exitCode(it))
	case it.diff != "":
		if n := len(splitLines(strings.TrimRight(it.diff, "\n"))); n > diffFoldAt {
			return "▸ " + strconv.Itoa(n) + " lines"
		}
	default:
		switch n := len(outputLines(shownOutput(it))); {
		case n == 1:
			return "▸ 1 line"
		case n > 1:
			return "▸ " + strconv.Itoa(n) + " lines"
		}
	}
	return ""
}
