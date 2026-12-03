package tool

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

type editTool struct{}

func (editTool) Name() string          { return "edit" }
func (editTool) Def() provider.ToolDef { return def("edit") }
func (editTool) Requests(c Context, args json.RawMessage) ([]permission.Request, error) {
	var a editArgs
	if err := parse(args, &a); err != nil {
		return nil, err
	}
	return editRequests(c, a.Path), nil
}

type editArgs struct {
	Path, OldString, NewString string
	ReplaceAll                 bool
}

// editPlan is the outcome of applying an edit in memory.
type editPlan struct {
	before, after string // line endings normalised to \n
	disk          string // what to write, with the file's original line endings
	n             int    // replacements made
}

// planEdit applies the edit to the file's current content without writing.
func planEdit(c Context, a editArgs) (editPlan, error) {
	if a.OldString == a.NewString {
		return editPlan{}, errors.New("No changes to apply: oldString and newString are identical.")
	}
	if a.OldString == "" {
		return editPlan{}, errors.New("oldString must not be empty. Use write to create or overwrite a file.")
	}
	raw, err := os.ReadFile(resolve(c, a.Path))
	if err != nil {
		return editPlan{}, fmt.Errorf("File not found: %s", a.Path)
	}
	src := string(raw)
	crlf := strings.Contains(src, "\r\n")
	text, oldS, newS := src, a.OldString, a.NewString
	if crlf {
		text = strings.ReplaceAll(text, "\r\n", "\n")
		oldS = strings.ReplaceAll(oldS, "\r\n", "\n")
		newS = strings.ReplaceAll(newS, "\r\n", "\n")
	}
	n := strings.Count(text, oldS)
	switch {
	case n == 0:
		msg := fmt.Sprintf("Could not find oldString in %s. It must match exactly, including whitespace and indentation.", a.Path)
		if hint := closestLine(text, oldS); hint != "" {
			msg += "\n\nClosest line: " + hint
		}
		return editPlan{}, errors.New(msg)
	case n > 1 && !a.ReplaceAll:
		return editPlan{}, fmt.Errorf("oldString matches %d times, but expected exactly one. Add more surrounding context to make it unique, or set replaceAll to true to replace every occurrence.", n)
	}
	out := strings.ReplaceAll(text, oldS, newS)
	if !a.ReplaceAll {
		out = strings.Replace(text, oldS, newS, 1)
		n = 1
	}
	disk := out
	if crlf {
		disk = strings.ReplaceAll(out, "\n", "\r\n")
	}
	return editPlan{before: text, after: out, disk: disk, n: n}, nil
}

func (editTool) Preview(c Context, args json.RawMessage) string {
	var a editArgs
	if parse(args, &a) != nil {
		return ""
	}
	p, err := planEdit(c, a)
	if err != nil {
		return ""
	}
	diff, _, _ := unifiedDiff(a.Path, p.before, p.after)
	return diff
}

func (editTool) Run(c Context, args json.RawMessage) (Result, error) {
	var a editArgs
	if err := parse(args, &a); err != nil {
		return Result{}, err
	}
	p, err := planEdit(c, a)
	if err != nil {
		return Result{}, err
	}
	full := resolve(c, a.Path)
	if err := os.WriteFile(full, []byte(p.disk), 0o644); err != nil {
		return Result{}, err
	}
	diff, add, del := unifiedDiff(a.Path, p.before, p.after)
	return withDiagnostics(c, Result{
		Output: fmt.Sprintf("Edited %s (%d replacement%s)", a.Path, p.n, map[bool]string{true: "", false: "s"}[p.n == 1]),
		Title:  fmt.Sprintf("%s +%d -%d", a.Path, add, del),
		Diff:   diff,
	}, full), nil
}

// closestLine returns the file line most similar to the first non-blank line
// of want, formatted "N: text", or "" when nothing is reasonably close.
func closestLine(text, want string) string {
	target := ""
	for _, l := range strings.Split(want, "\n") {
		if t := strings.TrimSpace(l); t != "" {
			target = t
			break
		}
	}
	if target == "" {
		return ""
	}
	best, bestScore := -1, 0.0
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		d := levenshtein(target, t)
		score := 1 - float64(d)/float64(max(len(target), len(t)))
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 || bestScore < 0.5 {
		return ""
	}
	return fmt.Sprintf("%d: %s", best+1, lines[best])
}

func levenshtein(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}
