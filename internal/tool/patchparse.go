package tool

import (
	"errors"
	"fmt"
	"strings"
)

// patchHunk is one file operation of a patch.
type patchHunk struct {
	kind   byte     // 'A' add, 'D' delete, 'U' update
	path   string   // as written
	move   string   // update only: the new path
	add    []string // add only: the lines of the new file
	chunks []patchChunk
	line   int // the line of the header, 1-based
}

// patchChunk is one change block of an update: the lines it expects in the
// file (context and removed) and the lines that replace them.
type patchChunk struct {
	ctx      string // the text after @@, which locates the block
	old, new []string
	eof      bool   // the block ends the file
	line     int    // where the block starts in the patch, 1-based
	kinds    []byte // ' ', '-' or '+' for each line in the order they were written
}

func patchErr(line int, format string, a ...any) error {
	return fmt.Errorf("patch verification failed: line %d: %s", line, fmt.Sprintf(format, a...))
}

// parsePatch reads the patch language of the apply_patch tool.
func parsePatch(text string) ([]patchHunk, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("patch rejected: empty patch")
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	if strings.TrimSpace(lines[0]) != "*** Begin Patch" {
		return nil, patchErr(1, "the patch must start with *** Begin Patch")
	}
	last := len(lines) - 1
	if last == 0 || strings.TrimSpace(lines[last]) != "*** End Patch" {
		return nil, patchErr(len(lines), "the patch must end with *** End Patch")
	}
	body := lines[1:last] // body[i] is line i+2
	var hunks []patchHunk
	for i := 0; i < len(body); {
		n := i + 2
		l := body[i]
		var h patchHunk
		switch {
		case strings.HasPrefix(l, "*** Add File:"):
			h = patchHunk{kind: 'A', line: n}
		case strings.HasPrefix(l, "*** Delete File:"):
			h = patchHunk{kind: 'D', line: n}
		case strings.HasPrefix(l, "*** Update File:"):
			h = patchHunk{kind: 'U', line: n}
		case strings.HasPrefix(l, "***"):
			return nil, patchErr(n, "unknown directive %s", strings.TrimSpace(l))
		default:
			return nil, patchErr(n, "expected *** Add File, *** Delete File or *** Update File")
		}
		_, p, _ := strings.Cut(l, ":")
		if h.path = strings.TrimSpace(p); h.path == "" {
			return nil, patchErr(n, "missing file path")
		}
		i++
		start := i
		for i < len(body) && !isHunkHeader(body[i]) {
			i++
		}
		var err error
		switch h.kind {
		case 'A':
			err = parseAdd(&h, body[start:i], start+2)
		case 'U':
			err = parseUpdate(&h, body[start:i], start+2)
		default:
			if i > start {
				err = patchErr(start+2, "*** Delete File takes no lines after it")
			}
		}
		if err != nil {
			return nil, err
		}
		hunks = append(hunks, h)
	}
	if len(hunks) == 0 {
		return nil, errors.New("patch rejected: empty patch")
	}
	return hunks, nil
}

func isHunkHeader(l string) bool {
	return strings.HasPrefix(l, "*** Add File:") || strings.HasPrefix(l, "*** Delete File:") ||
		strings.HasPrefix(l, "*** Update File:")
}

// parseAdd reads the lines of an added file; first is the line number of
// lines[0].
func parseAdd(h *patchHunk, lines []string, first int) error {
	if len(lines) == 0 {
		return patchErr(h.line, "*** Add File needs at least one + line")
	}
	for i, l := range lines {
		rest, ok := strings.CutPrefix(l, "+")
		if !ok && strings.HasPrefix(l, "***") {
			return patchErr(first+i, "unknown directive %s", strings.TrimSpace(l))
		}
		if !ok {
			return patchErr(first+i, "a line of an added file must start with +")
		}
		h.add = append(h.add, rest)
	}
	return nil
}

// parseUpdate reads the move and the change blocks of an updated file.
func parseUpdate(h *patchHunk, lines []string, first int) error {
	var cur *patchChunk
	for i, l := range lines {
		n := first + i
		switch {
		case strings.HasPrefix(l, "*** Move to:"):
			if i != 0 || h.move != "" {
				return patchErr(n, "*** Move to must follow *** Update File")
			}
			if h.move = strings.TrimSpace(strings.TrimPrefix(l, "*** Move to:")); h.move == "" {
				return patchErr(n, "missing file path")
			}
		case strings.HasPrefix(l, "*** End of File"):
			if cur == nil {
				return patchErr(n, "*** End of File must end a change block")
			}
			cur.eof = true
		case l == "@@" || strings.HasPrefix(l, "@@ "):
			h.chunks = append(h.chunks, patchChunk{ctx: strings.TrimSpace(strings.TrimPrefix(l, "@@")), line: n})
			cur = &h.chunks[len(h.chunks)-1]
		case strings.HasPrefix(l, "***"):
			return patchErr(n, "unknown directive %s", strings.TrimSpace(l))
		default:
			var kind byte = ' '
			text := l
			if l != "" {
				kind, text = l[0], l[1:]
			}
			if kind != ' ' && kind != '-' && kind != '+' {
				return patchErr(n, "a change line must start with a space, - or +")
			}
			if cur == nil || cur.eof {
				h.chunks = append(h.chunks, patchChunk{line: n})
				cur = &h.chunks[len(h.chunks)-1]
			}
			cur.kinds = append(cur.kinds, kind)
			if kind != '+' {
				cur.old = append(cur.old, text)
			}
			if kind != '-' {
				cur.new = append(cur.new, text)
			}
		}
	}
	if len(h.chunks) == 0 && h.move == "" {
		return patchErr(h.line, "*** Update File needs a change or *** Move to")
	}
	return nil
}
