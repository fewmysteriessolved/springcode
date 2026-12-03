package prompts

import (
	"fmt"
	"slices"
	"strings"
)

// Render fills the tool placeholders of a prompt text for the tools a request
// sends:
//
//	${TOOL:name}        the tool's name
//	${IF:name}text${END} text, kept only when name is in tools
//
// A dropped conditional that sits alone on its line(s) takes its newline
// with it. Conditionals do not nest. Other ${...} text (${DIR} and so on) is
// left for the caller, and malformed placeholders are left as they are; Check
// reports them. Text without placeholders comes back unchanged.
func Render(text string, tools []string) string {
	if !strings.Contains(text, "${TOOL:") && !strings.Contains(text, "${IF:") {
		return text
	}
	var b strings.Builder
	i := 0
	for i < len(text) {
		j := strings.Index(text[i:], "${")
		if j < 0 {
			break
		}
		j += i
		b.WriteString(text[i:j])
		rest := text[j:]
		switch {
		case strings.HasPrefix(rest, "${TOOL:"):
			end := strings.IndexByte(rest, '}')
			if end < 0 {
				b.WriteString(rest)
				return b.String()
			}
			b.WriteString(rest[len("${TOOL:"):end])
			i = j + end + 1
		case strings.HasPrefix(rest, "${IF:"):
			end := strings.IndexByte(rest, '}')
			endTag := strings.Index(rest, "${END}")
			if end < 0 || endTag < end {
				b.WriteString("${")
				i = j + 2
				continue
			}
			name := rest[len("${IF:"):end]
			body := rest[end+1 : endTag]
			i = j + endTag + len("${END}")
			if slices.Contains(tools, name) {
				b.WriteString(Render(body, tools))
				continue
			}
			// Dropped: take the line's newline too when the span stood alone.
			cur := b.String()
			atStart := cur == "" || strings.HasSuffix(cur, "\n")
			if atStart && strings.HasPrefix(text[i:], "\n") {
				i++
			}
			b.Reset()
			b.WriteString(cur)
		default:
			b.WriteString("${")
			i = j + 2
		}
	}
	b.WriteString(text[i:])
	return b.String()
}

// Check reports the first malformed tool placeholder in text: an unknown tool
// name (known says which names are fine), a placeholder without its closing
// brace, a nested ${IF, a ${IF without ${END} or a stray ${END}.
func Check(text string, known func(string) bool) error {
	open := false
	for i := 0; i < len(text); {
		j := strings.Index(text[i:], "${")
		if j < 0 {
			return endCheck(open)
		}
		rest := text[i+j:]
		i += j + 2
		switch {
		case strings.HasPrefix(rest, "${TOOL:"), strings.HasPrefix(rest, "${IF:"):
			end := strings.IndexByte(rest, '}')
			if end < 0 {
				return fmt.Errorf("unterminated placeholder %q", firstLine(rest))
			}
			isIf := strings.HasPrefix(rest, "${IF:")
			name := rest[strings.IndexByte(rest, ':')+1 : end]
			if !known(name) {
				return fmt.Errorf("unknown tool %q in %q", name, rest[:end+1])
			}
			if isIf {
				if open {
					return fmt.Errorf("nested ${IF:%s}", name)
				}
				open = true
			}
		case strings.HasPrefix(rest, "${END}"):
			if !open {
				return fmt.Errorf("stray ${END}")
			}
			open = false
		}
	}
	return endCheck(open)
}

func endCheck(open bool) error {
	if open {
		return fmt.Errorf("${IF} without ${END}")
	}
	return nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
