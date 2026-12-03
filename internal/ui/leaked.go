package ui

import (
	"encoding/json"
	"regexp"
	"strings"
)

// textPart is a piece of an assistant reply: ordinary text, or text a model
// meant as a tool call but wrote into the reply.
type textPart struct {
	text   string
	leaked bool
}

// leakedNote is the dim line shown under a leaked tool call.
const leakedNote = "tool call written as text, not run"

var leakedCall = regexp.MustCompile(`(?is)<<<tool_call>>>.*?<<<end_tool_call>>>|<tool_call>.*?</tool_call>`)

// splitLeakedToolCalls cuts a reply into ordinary and leaked-tool-call parts,
// in order. A leak is a <<<Tool_CALL>>>…<<<END_Tool_CALL>>> or
// <tool_call>…</tool_call> span (any case), or a reply that is nothing but a
// JSON object with "name" and "arguments". The text itself is never changed:
// the parts joined give the input back (surrounding blank space aside).
func splitLeakedToolCalls(text string) []textPart {
	if onlyToolCallJSON(text) {
		return []textPart{{text: text, leaked: true}}
	}
	var parts []textPart
	last := 0
	code := codeRanges(text)
	for _, m := range leakedCall.FindAllStringIndex(text, -1) {
		if m[0] < last || inRanges(code, m[0]) {
			continue
		}
		if before := text[last:m[0]]; strings.TrimSpace(before) != "" {
			parts = append(parts, textPart{text: before})
		}
		parts = append(parts, textPart{text: text[m[0]:m[1]], leaked: true})
		last = m[1]
	}
	if rest := text[last:]; strings.TrimSpace(rest) != "" || len(parts) == 0 {
		parts = append(parts, textPart{text: rest})
	}
	return parts
}

// onlyToolCallJSON reports whether text is one JSON object that has both a
// "name" and an "arguments" member and nothing else around it.
func onlyToolCallJSON(text string) bool {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "{") || !strings.HasSuffix(t, "}") {
		return false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(t), &obj) != nil {
		return false
	}
	_, hasName := obj["name"]
	_, hasArgs := obj["arguments"]
	return hasName && hasArgs
}

// fenceOpen reports whether a line opens a fenced code block (``` or ~~~),
// with the fence character and its length.
func fenceOpen(line string) (n int, ch byte, ok bool) {
	t := strings.TrimLeft(line, " ")
	if len(line)-len(t) > 3 || t == "" || (t[0] != '`' && t[0] != '~') {
		return 0, 0, false
	}
	ch = t[0]
	n = len(t) - len(strings.TrimLeft(t, string(ch)))
	if n < 3 || (ch == '`' && strings.Contains(t[n:], "`")) {
		return 0, 0, false
	}
	return n, ch, true
}

// fenceClose reports whether a line closes a fence opened with n of ch.
func fenceClose(line string, n int, ch byte) bool {
	t := strings.TrimSpace(line)
	return len(t) >= n && strings.Trim(t, string(ch)) == ""
}

// openFenceAt is the byte offset of the line that opens a fence still open
// at the end of text, or -1.
func openFenceAt(text string) int {
	off, open, n, ch := 0, -1, 0, byte(0)
	for _, l := range strings.SplitAfter(text, "\n") {
		line := strings.TrimRight(l, "\r\n")
		if open >= 0 {
			if fenceClose(line, n, ch) {
				open = -1
			}
		} else if k, c, ok := fenceOpen(line); ok {
			open, n, ch = off, k, c
		}
		off += len(l)
	}
	return open
}

// escapeStrayBackticks makes a backtick run that has no closing run of the
// same length in its paragraph literal text (escaped for Markdown). Fenced
// blocks are left alone.
func escapeStrayBackticks(text string) string {
	var out, para []string
	flush := func() {
		if len(para) > 0 {
			out = append(out, escapeParagraph(strings.Join(para, "\n")))
			para = nil
		}
	}
	fence, fch := 0, byte(0)
	for _, line := range strings.Split(text, "\n") {
		switch {
		case fence > 0:
			if fenceClose(line, fence, fch) {
				fence = 0
			}
			out = append(out, line)
		case strings.TrimSpace(line) == "":
			flush()
			out = append(out, line)
		default:
			if n, c, ok := fenceOpen(line); ok {
				flush()
				fence, fch = n, c
				out = append(out, line)
			} else {
				para = append(para, line)
			}
		}
	}
	flush()
	return strings.Join(out, "\n")
}

func escapeParagraph(p string) string {
	var b strings.Builder
	for i := 0; i < len(p); {
		switch {
		case p[i] == '\\' && i+1 < len(p):
			b.WriteString(p[i : i+2])
			i += 2
		case p[i] == '`':
			n := 1
			for i+n < len(p) && p[i+n] == '`' {
				n++
			}
			end := closingRun(p, i+n, n)
			if end < 0 {
				b.WriteString(strings.Repeat("\\`", n))
				i += n
			} else {
				b.WriteString(p[i:end])
				i = end
			}
		default:
			b.WriteByte(p[i])
			i++
		}
	}
	return b.String()
}

// closingRun finds the first run of exactly n backticks at or after from and
// returns the index just past it, or -1.
func closingRun(p string, from, n int) int {
	for i := from; i < len(p); {
		if p[i] != '`' {
			i++
			continue
		}
		k := 1
		for i+k < len(p) && p[i+k] == '`' {
			k++
		}
		if k == n {
			return i + k
		}
		i += k
	}
	return -1
}

// codeRanges are the byte ranges of text that are code: fenced blocks and
// inline code spans. A leaked-call marker inside one is an example, not a leak.
func codeRanges(text string) [][2]int {
	var rs [][2]int
	off, fence, fch, fstart := 0, 0, byte(0), 0
	paraStart := -1
	flush := func(end int) {
		if paraStart < 0 {
			return
		}
		p := text[paraStart:end]
		for i := 0; i < len(p); {
			switch {
			case p[i] == '\\' && i+1 < len(p):
				i += 2
			case p[i] == '`':
				n := 1
				for i+n < len(p) && p[i+n] == '`' {
					n++
				}
				if e := closingRun(p, i+n, n); e >= 0 {
					rs = append(rs, [2]int{paraStart + i, paraStart + e})
					i = e
				} else {
					i += n
				}
			default:
				i++
			}
		}
		paraStart = -1
	}
	for _, l := range strings.SplitAfter(text, "\n") {
		line := strings.TrimRight(l, "\r\n")
		switch {
		case fence > 0:
			if fenceClose(line, fence, fch) {
				rs = append(rs, [2]int{fstart, off + len(l)})
				fence = 0
			}
		case strings.TrimSpace(line) == "":
			flush(off)
		default:
			if n, c, ok := fenceOpen(line); ok {
				flush(off)
				fence, fch, fstart = n, c, off
			} else if paraStart < 0 {
				paraStart = off
			}
		}
		off += len(l)
	}
	if fence > 0 {
		rs = append(rs, [2]int{fstart, len(text)})
	}
	flush(len(text))
	return rs
}

func inRanges(rs [][2]int, at int) bool {
	for _, r := range rs {
		if at >= r[0] && at < r[1] {
			return true
		}
	}
	return false
}
