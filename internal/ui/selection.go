package ui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Text selection in the chat. A press records an anchor in text coordinates
// (item, line within the item, screen column), so it follows the text when
// the chat grows or scrolls; dragging extends it; releasing after a drag
// copies the selected text as displayed (no sidebar, bar, indents or box
// padding, soft-wrapped lines rejoined) through the OSC 52 writer.

const (
	selTick        = 60 * time.Millisecond // edge-scroll step while the button is held
	copyNoteWindow = 2 * time.Second
	copyMax        = 100_000 // terminals drop larger OSC 52 sequences
	wideWrap       = 4000    // width of the unwrapped render used to find soft wraps
)

// selTickMsg is one edge-scroll step.
type selTickMsg struct{}

// copyNoteMsg clears the "copied N characters" note.
type copyNoteMsg struct{ seq int }

// lineRec is what one view line shows, as text.
type lineRec struct {
	item, off  int    // owner and line within it (off == height: the blank line after)
	text       string // the line without ANSI
	start, end int    // cells where the content starts and ends
	cont       bool   // soft-wrap continuation of the line above
	sep        string // joiner to the line above when cont
}

// selPoint is a position in text coordinates.
type selPoint struct{ item, off, col int }

// selection is the marked range. ready is false between the press and the
// render that resolves the anchor.
type selection struct {
	anchor, head selPoint
	ready        bool
}

// itemStart is the cell where an item's content starts on each line.
func itemStart(k itemKind) int { return 2 }

// runeCells is the cells a rune takes; a tab counts as one.
func runeCells(r rune) int {
	if r == '\t' {
		return 1
	}
	return ansi.StringWidth(string(r))
}

func textCells(s string) int {
	n := 0
	for _, r := range s {
		n += runeCells(r)
	}
	return n
}

// cellsText is the text on line (ANSI ignored) in cells [lo, hi). A wide
// character half covered is included whole; lo2 and hi2 are the cells it
// really covers.
func cellsText(line string, lo, hi int) (text string, lo2, hi2 int) {
	var b strings.Builder
	pos, lo2, hi2, in := 0, -1, -1, false
	for _, r := range ansi.Strip(line) {
		w := runeCells(r)
		if w == 0 {
			if in {
				b.WriteRune(r)
			}
			continue
		}
		in = pos < hi && pos+w > lo
		if in {
			if lo2 < 0 {
				lo2 = pos
			}
			hi2 = pos + w
			b.WriteRune(r)
		}
		pos += w
	}
	if lo2 < 0 {
		return "", lo, lo
	}
	return b.String(), lo2, hi2
}

// highlight draws cells [lo, hi) of a styled line in reverse video, keeping
// the line's own styles.
func highlight(line string, lo, hi int) string {
	var b strings.Builder
	pos, on := 0, false
	for i := 0; i < len(line); {
		if line[i] == 0x1b {
			j := escEnd(line, i)
			b.WriteString(line[i:j])
			if on && strings.HasPrefix(line[i:j], "\x1b[") && strings.HasSuffix(line[i:j], "m") {
				b.WriteString("\x1b[7m") // a reset inside the range would end the reverse
			}
			i = j
			continue
		}
		r, n := utf8.DecodeRuneInString(line[i:])
		w := runeCells(r)
		if w > 0 {
			want := pos < hi && pos+w > lo
			if want && !on {
				b.WriteString("\x1b[7m")
			} else if !want && on {
				b.WriteString("\x1b[27m")
			}
			on = want
			pos += w
		}
		b.WriteString(line[i : i+n])
		i += n
	}
	if on {
		b.WriteString("\x1b[27m")
	}
	return b.String()
}

// escEnd is the index just past the escape sequence starting at s[i].
func escEnd(s string, i int) int {
	if i+1 >= len(s) {
		return len(s)
	}
	switch s[i+1] {
	case '[':
		for j := i + 2; j < len(s); j++ {
			if s[j] >= 0x40 && s[j] <= 0x7e {
				return j + 1
			}
		}
	case ']':
		for j := i + 2; j < len(s); j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
				return j + 2
			}
		}
	default:
		return i + 2
	}
	return len(s)
}

// softWraps finds which lines of narrow are continuations of the line above
// by lining the render up with the same text rendered unwrapped. ok is false
// when they do not line up; nothing is then a continuation.
func softWraps(narrow, wide []string) (cont []bool, sep []string, ok bool) {
	cont, sep = make([]bool, len(narrow)), make([]string, len(narrow))
	i, j := 0, 0
	for i < len(narrow) {
		if j >= len(wide) {
			return nil, nil, false
		}
		n, w := strings.TrimRight(narrow[i], " "), strings.TrimRight(wide[j], " ")
		i++
		j++
		if n == w {
			continue
		}
		if n == "" || !strings.HasPrefix(w, n) {
			return nil, nil, false
		}
		rest := w[len(n):]
		for strings.TrimSpace(rest) != "" {
			if i >= len(narrow) {
				return nil, nil, false
			}
			t := strings.TrimLeft(strings.TrimRight(narrow[i], " "), " ")
			tr := strings.TrimLeft(rest, " ")
			if t == "" || !strings.HasPrefix(tr, t) {
				return nil, nil, false
			}
			cont[i] = true
			if len(tr) < len(rest) {
				sep[i] = " "
			}
			rest = tr[len(t):]
			i++
		}
	}
	return cont, sep, true
}

// wideLines is an item's text rendered unwrapped, as plain lines with the
// item's own indent removed.
func (c *chat) wideLines(it *item) []string {
	if it.wideOK && it.wideText == it.text && it.wideFinal == it.final {
		return it.wideOut
	}
	var out string
	switch it.kind {
	case itemUser:
		out = wrap(it.text, wideWrap)
	case itemAssistant:
		out = renderAssistant(it.text, wideWrap, it.final)
	default:
		return nil
	}
	lines := splitLines(ansi.Strip(out))
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	it.wideOK, it.wideText, it.wideFinal, it.wideOut = true, it.text, it.final, lines
	return lines
}

func firstText(p string, start, end int) string {
	t, _, _ := cellsText(p, start, end)
	return t
}

// decoration is a row's status icon or collapse marker, not text.
func decoration(r rune) bool {
	switch r {
	case '✓', '✗', '▸', '▾', '›':
		return true
	}
	return r >= 0x2800 && r <= 0x28ff // spinner frames
}

// itemRecs describes the lines of one rendered item. box is the first line
// of a tool's shaded output box, or -1.
func (c *chat) itemRecs(idx int, it *item, row string, box int) []lineRec {
	lines := splitLines(row)
	recs := make([]lineRec, len(lines))
	for k, l := range lines {
		p := ansi.Strip(l)
		start := itemStart(it.kind)
		if it.kind == itemTool || it.kind == itemAgent {
			if k > 0 {
				start = 4
			}
			if box >= 0 && k >= box && it.kind == itemTool {
				start = 5 // the box's own left pad
			}
		}
		end := textCells(strings.TrimRight(p, " "))
		if k == 0 && it.kind != itemUser && it.kind != itemAssistant {
			// drop the status icon and markers: "✓ Read a.go" copies "Read a.go"
			for n := 0; n < 3; n++ {
				rs := []rune(firstText(p, start, end))
				if len(rs) < 2 || !decoration(rs[0]) || rs[1] != ' ' {
					break
				}
				start += runeCells(rs[0]) + 1
			}
			// and the trailing "▸ N lines" a closed tool row ends with
			if hint := toolHint(it); it.kind == itemTool && strings.HasPrefix(hint, "▸ ") {
				if t := strings.TrimRight(p, " "); strings.HasSuffix(t, " "+hint) {
					end = textCells(strings.TrimSuffix(t, " "+hint))
				}
			}
		}
		recs[k] = lineRec{item: idx, off: k, text: p, start: min(start, end), end: end}
	}
	if it.kind == itemAssistant {
		codeStarts(it.text, recs)
	}
	if it.kind == itemUser || it.kind == itemAssistant {
		var narrow []string
		for _, r := range recs {
			t, _, _ := cellsText(r.text, r.start, r.end)
			narrow = append(narrow, t)
		}
		if cont, sep, ok := softWraps(narrow, c.wideLines(it)); ok {
			for k := range recs {
				recs[k].cont, recs[k].sep = cont[k], sep[k]
			}
		}
	}
	return recs
}

// resolve is the view line a point is on, clamped to what exists.
func (c *chat) resolve(p selPoint) int {
	if len(c.spans) == 0 {
		return 0
	}
	i := min(max(p.item, 0), len(c.spans)-1)
	sp := c.spans[i]
	return min(sp.first+max(p.off, 0), sp.last+1)
}

// pointAt is the text coordinate under view line n, column col.
func (c *chat) pointAt(n, col int) (selPoint, bool) {
	if len(c.lines) == 0 {
		return selPoint{}, false
	}
	if n >= len(c.lines) {
		n, col = len(c.lines)-1, 1<<20
	}
	r := c.lines[max(n, 0)]
	return selPoint{r.item, r.off, col}, true
}

// bounds orders the selection by position; empty is true when it holds
// nothing (a single cell).
func (c *chat) bounds() (p0, p1 selPoint, l0, l1 int, empty bool) {
	m := c.mark
	p0, p1 = m.anchor, m.head
	l0, l1 = c.resolve(p0), c.resolve(p1)
	if l0 > l1 || (l0 == l1 && p0.col > p1.col) {
		p0, p1, l0, l1 = p1, p0, l1, l0
	}
	return p0, p1, l0, l1, l0 == l1 && p0.col == p1.col
}

// segment is the selected cells of view line n: nil when none.
func (c *chat) segment(n int, p0, p1 selPoint, l0, l1 int) (text string, lo, hi int, ok bool) {
	if n >= len(c.lines) || n < l0 || n > l1 {
		return "", 0, 0, false
	}
	r := c.lines[n]
	lo, hi = r.start, r.end
	if n == l0 {
		lo = max(lo, p0.col)
	}
	if n == l1 {
		hi = min(hi, p1.col+1)
	}
	if hi <= lo {
		return "", 0, 0, false
	}
	text, lo, hi = cellsText(r.text, lo, hi)
	return text, lo, hi, text != ""
}

// selectedText is the marked text as displayed.
func (c *chat) selectedText() string {
	if c.mark == nil || !c.mark.ready {
		return ""
	}
	p0, p1, l0, l1, empty := c.bounds()
	if empty {
		return ""
	}
	var out []string
	prev := false // the line above was selected
	for n := l0; n <= l1 && n < len(c.lines); n++ {
		r := c.lines[n]
		seg, _, _, ok := c.segment(n, p0, p1, l0, l1)
		if !ok {
			// a blank line the user selected stays; one where an end of the
			// range sits is only the boundary falling outside the text
			if strings.TrimSpace(r.text) == "" && n != l0 && n != l1 {
				out = append(out, "")
			}
			prev = false
			continue
		}
		if r.cont && prev && len(out) > 0 {
			out[len(out)-1] += r.sep + strings.TrimLeft(seg, " ")
		} else {
			out = append(out, seg)
		}
		prev = true
	}
	for i, l := range out {
		out[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(out, "\n")
}

// paint draws the selection on the rendered rows (one string per view line).
func (c *chat) paint(lines []string) {
	if c.mark == nil || !c.mark.ready {
		return
	}
	p0, p1, l0, l1, empty := c.bounds()
	if empty {
		return
	}
	for n := l0; n <= l1 && n < len(lines); n++ {
		if _, lo, hi, ok := c.segment(n, p0, p1, l0, l1); ok {
			lines[n] = highlight(lines[n], lo, hi)
		}
	}
}

// --- app side ---

func (a *app) inChat(x, y int) bool {
	return x >= 0 && x < a.view.Width && y >= 0 && y < a.view.Height
}

// selPointAt maps a pointer position, clamped to the chat area, to a point.
func (a *app) selPointAt(x, y int) (selPoint, bool) {
	x = min(max(x, 0), a.view.Width-1)
	y = min(max(y, 0), a.view.Height-1)
	return a.chat.pointAt(a.view.YOffset+y, x)
}

func (a *app) clearSelection() {
	if a.chat.mark == nil {
		return
	}
	a.chat.mark, a.chat.lines = nil, nil
	a.selDown, a.selDrag = false, false
	a.refresh()
}

// selPress starts a selection at a left press inside the chat.
func (a *app) selPress(x, y int) {
	a.clearSelection()
	a.selDown, a.selDrag = false, false
	if !a.inChat(x, y) {
		return
	}
	a.chat.mark = &selection{}
	a.refresh() // records the lines the anchor lives on
	p, ok := a.selPointAt(x, y)
	if !ok {
		a.chat.mark = nil
		return
	}
	a.chat.mark.anchor, a.chat.mark.head, a.chat.mark.ready = p, p, true
	a.selDown = true
}

// selMove extends the selection to the pointer. It returns the edge tick
// when the pointer sits on the first or last chat row.
func (a *app) selMove(x, y int) tea.Cmd {
	a.selDrag = true
	a.selX, a.selY = x, y
	a.selExtend()
	if (y <= 0 || y >= a.view.Height-1) && !a.selTicking {
		a.selTicking = true
		return tea.Tick(selTick, func(time.Time) tea.Msg { return selTickMsg{} })
	}
	return nil
}

func (a *app) selExtend() {
	if p, ok := a.selPointAt(a.selX, a.selY); ok && a.chat.mark != nil {
		a.chat.mark.head = p
	}
	a.follow = a.view.AtBottom()
	a.refresh()
}

// onSelTick scrolls one line while the pointer rests on an edge row.
func (a *app) onSelTick() tea.Cmd {
	y := a.selY
	if !a.selDown || !a.selDrag || (y > 0 && y < a.view.Height-1) {
		a.selTicking = false
		return nil
	}
	if y <= 0 {
		a.view.ScrollUp(1)
	} else {
		a.view.ScrollDown(1)
	}
	a.selExtend()
	return tea.Tick(selTick, func(time.Time) tea.Msg { return selTickMsg{} })
}

// selRelease ends a drag: it copies what is marked.
func (a *app) selRelease(x, y int) tea.Cmd {
	a.selX, a.selY = x, y
	if p, ok := a.selPointAt(x, y); ok && a.chat.mark != nil {
		a.chat.mark.head = p
	}
	a.selDown, a.selDrag, a.selTicking = false, false, false
	text := a.chat.selectedText()
	if text == "" {
		a.clearSelection()
		return nil
	}
	a.refresh()
	return a.copyText(text)
}

// copyText puts text on the clipboard and says so above the input.
func (a *app) copyText(text string) tea.Cmd {
	if len(text) > copyMax {
		return a.setCopyNote(fmt.Sprintf("selection too large to copy (%d KB; limit %d KB)", len(text)/1000, copyMax/1000))
	}
	writeOSC52(text)
	return a.setCopyNote(fmt.Sprintf("copied %d characters", utf8.RuneCountInString(text)))
}

// setCopyNote shows a note above the input for copyNoteWindow.
func (a *app) setCopyNote(s string) tea.Cmd {
	a.copyNote = s
	a.copySeq++
	seq := a.copySeq
	a.layout()
	return tea.Tick(copyNoteWindow, func(time.Time) tea.Msg { return copyNoteMsg{seq: seq} })
}

// codeStarts moves the content start of fenced code lines in recs to where
// the code itself begins: the renderer indents a code block, and that margin
// is not part of the code. Lines are matched to the source in order.
func codeStarts(src string, recs []lineRec) {
	var code []string
	fence := ""
	for _, l := range splitLines(src) {
		t := strings.TrimSpace(l)
		switch {
		case fence == "" && (strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~")):
			fence = t[:3]
		case fence != "" && strings.HasPrefix(t, fence):
			fence = ""
		case fence != "" && t != "":
			code = append(code, l)
		}
	}
	for k := range recs {
		if len(code) == 0 {
			return
		}
		content, _, _ := cellsText(recs[k].text, recs[k].start, recs[k].end)
		if strings.TrimSpace(content) == strings.TrimSpace(code[0]) {
			if lead := len(content) - len(code[0]); lead >= 0 && strings.HasSuffix(content, code[0]) {
				recs[k].start = min(recs[k].start+lead, recs[k].end)
			}
			code = code[1:]
		}
	}
}
