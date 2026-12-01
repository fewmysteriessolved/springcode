// Package frontmatter splits the YAML front matter off a markdown file and
// repairs the unquoted values other tools accept, as opencode does.
package frontmatter

import (
	"encoding/json"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// Result is a markdown text split in front matter and body.
type Result struct {
	Front, Body string
	// Has says the text starts with a closed front matter. Unclosed says it
	// starts with an opening fence that nothing closes: Front is then all
	// the text after the fence and Body is empty.
	Has, Unclosed bool
	// Lead is how many blank lines came before the opening fence.
	Lead int
}

// fence reports whether line is a ---, with spaces or tabs after it.
func fence(line string) bool {
	return strings.TrimRight(line, " \t") == "---" && strings.HasPrefix(line, "---")
}

// Split separates a leading ---/--- block from the body. Blank lines may come
// before the opening fence. The fences may have
// trailing spaces or tabs. A file without a front matter is all body.
func Split(s string) Result {
	s = strings.ReplaceAll(strings.TrimPrefix(s, "\ufeff"), "\r\n", "\n")
	lines := strings.Split(s, "\n")
	lead := 0
	for lead < len(lines) && strings.TrimSpace(lines[lead]) == "" {
		lead++
	}
	if lead == len(lines) || !fence(lines[lead]) {
		return Result{Body: s}
	}
	lines = lines[lead:]
	for i := 1; i < len(lines); i++ {
		if fence(lines[i]) {
			return Result{Front: strings.Join(lines[1:i], "\n"), Body: strings.Join(lines[i+1:], "\n"), Has: true, Lead: lead}
		}
	}
	return Result{Front: strings.Join(lines[1:], "\n"), Unclosed: true, Lead: lead}
}

var ruleKey = regexp.MustCompile(`^(?:(permissions?|tools)|"(permissions?|tools)"|'(permissions?|tools)')[ \t]*:`)

// RuleKey is the first top-level key of text that carries rules (permission,
// permissions or tools, quoted or not) and its line, counted from the first
// line of text, 1-based; "" when there is none.
func RuleKey(text string) (key string, line int) {
	for i, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if m := ruleKey.FindStringSubmatch(l); m != nil {
			return m[1] + m[2] + m[3], i + 1
		}
	}
	return "", 0
}

var entry = regexp.MustCompile(`^([a-zA-Z_][a-zA-Z0-9_]*)\s*:\s*(.*)$`)

// Sanitize is front with its top-level scalar values that contain a colon
// (and the flow collections with text after them) quoted, as opencode's
// fallback does after a YAML error. A value's indented continuation lines go
// into the quoted value as lines of it, as opencode's block scalar takes
// them. Every line stays one line, so line numbers do not move. The lines of
// permission, permissions and tools, and those below them, are never
// changed: a rule that does not parse must not become text.
func Sanitize(front string) string {
	var flow *flowState
	lines := strings.Split(front, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if flow != nil {
			st, _ := scanFlow(line, *flow)
			flow = st
			continue
		}
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") || t == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		m := entry.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		rules := ruleKey.MatchString(line)
		value := strings.TrimSpace(m[2])
		if value == "" || value[0] == '"' || value[0] == '\'' {
			continue
		}
		if value[0] == '[' || value[0] == '{' {
			st, status := scanFlow(value, flowState{})
			if status == open {
				flow = st
			}
			if status != trailing || rules {
				continue
			}
		} else if rules || !strings.Contains(value, ":") || validYAML(line) {
			continue
		}
		i = rewrite(lines, i, m[1], value)
	}
	return strings.Join(lines, "\n")
}

// rewrite replaces the entry at lines[i] and its continuation lines by one
// double-quoted value over the same number of lines; it returns the index
// of the last line it took.
func rewrite(lines []string, i int, key, value string) int {
	end := i
	for j := i + 1; j < len(lines); j++ {
		if strings.HasPrefix(lines[j], "  ") && strings.TrimSpace(lines[j]) != "" {
			end = j
		} else if strings.TrimSpace(lines[j]) != "" {
			break
		}
	}
	if end == i {
		lines[i] = key + ": " + quote(value)
		return i
	}
	inner := func(s string) string { q := quote(s); return q[1 : len(q)-1] }
	lines[i] = key + ": \"" + inner(value) + `\n\`
	for j := i + 1; j <= end; j++ {
		text := strings.TrimPrefix(lines[j], "  ")
		if strings.TrimSpace(text) == "" {
			text = ""
		}
		out := inner(text)
		if strings.HasPrefix(out, " ") {
			out = `\` + out
		}
		if j < end {
			out += `\n\`
		} else {
			out += `"`
		}
		lines[j] = out
	}
	return end
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func validYAML(line string) bool {
	var v any
	return yaml.Unmarshal([]byte(line), &v) == nil
}

type flowState struct {
	stack []byte
	quote byte
}

type flowStatus int

const (
	open flowStatus = iota
	closed
	trailing
	invalid
)

func scanFlow(text string, in flowState) (*flowState, flowStatus) {
	stack := append([]byte(nil), in.stack...)
	q := in.quote
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if q == '"' {
			if ch == '\\' {
				i++
			} else if ch == '"' {
				q = 0
			}
			continue
		}
		if q == '\'' {
			if ch == '\'' {
				if i+1 < len(text) && text[i+1] == '\'' {
					i++
					continue
				}
				q = 0
			}
			continue
		}
		if (ch == '"' || ch == '\'') && (i == 0 || strings.IndexByte(" \t[{,:", text[i-1]) >= 0) {
			q = ch
			continue
		}
		if ch == '#' && (i == 0 || text[i-1] == ' ' || text[i-1] == '\t') {
			break
		}
		switch ch {
		case '[':
			stack = append(stack, ']')
		case '{':
			stack = append(stack, '}')
		case ']', '}':
			if len(stack) == 0 || stack[len(stack)-1] != ch {
				return nil, invalid
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				rest := strings.TrimSpace(text[i+1:])
				if rest == "" || rest[0] == '#' {
					return nil, closed
				}
				return nil, trailing
			}
		}
	}
	return &flowState{stack, q}, open
}
