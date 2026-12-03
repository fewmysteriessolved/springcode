package config

import "math"

// Tool output display: how a tool call's output shows in the chat.
const (
	ToolOutputCollapsed = "collapsed" // folded after a few lines; the user opens a row
	ToolOutputExpanded  = "expanded"  // every row open
	ToolOutputErrors    = "errors"    // rows of failed calls open, the rest folded

	// DefaultToolOutputLines is how many lines an open row shows, and
	// MinToolOutputLines the lowest value that is accepted.
	DefaultToolOutputLines = 200
	MinToolOutputLines     = 10
)

func validToolOutput(s string) bool {
	return s == ToolOutputCollapsed || s == ToolOutputExpanded || s == ToolOutputErrors
}

// takeTUI checks the file's `tui` block. A bad value is left out with a note
// (kept in d.tuiNotes as well, for /config) and the default stays.
func (d *doc) takeTUI() {
	v, present := d.tree["tui"]
	if !present {
		return
	}
	t, ok := v.(map[string]any)
	if !ok {
		d.tuiNote("skipped tui: %s", notAn("an object", v))
		delete(d.tree, "tui")
		return
	}
	if v, ok := t["tool_output"]; ok {
		if s, isStr := v.(string); !isStr || !validToolOutput(s) {
			d.tuiNote("skipped tui.tool_output: must be collapsed, expanded or errors; using collapsed")
			delete(t, "tool_output")
		}
	}
	if v, ok := t["tool_output_lines"]; ok {
		n, isNum := v.(float64)
		if !isNum || n != math.Trunc(n) || n < MinToolOutputLines || n > math.MaxInt32 {
			d.tuiNote("skipped tui.tool_output_lines: must be a whole number of at least %d; using %d", MinToolOutputLines, DefaultToolOutputLines)
			delete(t, "tool_output_lines")
		}
	}
}

func (d *doc) tuiNote(format string, args ...any) {
	d.note(format, args...)
	d.tuiNotes = append(d.tuiNotes, d.notes[len(d.notes)-1])
}

// tuiSettings reads the merged `tui` block, whose values were checked.
func tuiSettings(tree map[string]any) (output string, lines int) {
	output, lines = ToolOutputCollapsed, DefaultToolOutputLines
	t, _ := tree["tui"].(map[string]any)
	if s, ok := t["tool_output"].(string); ok && validToolOutput(s) {
		output = s
	}
	if n, ok := t["tool_output_lines"].(float64); ok && n >= MinToolOutputLines {
		lines = int(n)
	}
	return output, lines
}
