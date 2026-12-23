package ui

import (
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/key"
	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// Text selection in the prompt box. bubbles' textarea has none, so the app
// keeps the fixed end; the cursor is the other end.

// inputPos is a position in the prompt text: line and rune within it.
type inputPos struct{ row, col int }

func (p inputPos) before(q inputPos) bool {
	return p.row < q.row || (p.row == q.row && p.col < q.col)
}

type inputSelection struct {
	anchor inputPos
	value  string // the text it was made on; any other text voids it
}

// inputLine is one soft-wrapped line of the prompt box.
type inputLine struct {
	pos  inputPos // of its first rune
	text []rune
	last bool // the last one of its text line
}

func cursorPos(ta textarea.Model) inputPos {
	li := ta.LineInfo()
	return inputPos{ta.Line(), li.StartColumn + li.ColumnOffset}
}

// moveCursorTo sets the cursor. Going through the line's start or end makes
// each step cross a whole text line, not a soft-wrapped one.
func moveCursorTo(ta *textarea.Model, p inputPos) {
	for ta.Line() > p.row {
		ta.CursorStart()
		ta.CursorUp()
	}
	for ta.Line() < p.row && ta.Line() < ta.LineCount()-1 {
		ta.CursorEnd()
		ta.CursorDown()
	}
	ta.SetCursor(p.col)
}

// inputLines lists the soft-wrapped lines; ta is a copy, so its cursor is free
// to move.
func inputLines(ta textarea.Model) []inputLine {
	var out []inputLine
	for row, s := range strings.Split(ta.Value(), "\n") {
		text := []rune(s)
		moveCursorTo(&ta, inputPos{row, 0})
		for {
			li := ta.LineInfo()
			end := min(li.StartColumn+li.Width, len(text))
			last := li.RowOffset+1 >= li.Height
			out = append(out, inputLine{inputPos{row, li.StartColumn}, text[li.StartColumn:end], last})
			if last {
				break
			}
			ta.SetCursor(end)
		}
	}
	return out
}

// inputOffset is the first soft-wrapped line the box shows. The textarea does
// not export it, so a copy numbers its lines and the first one is read back.
func inputOffset(ta textarea.Model) int {
	ta.SetPromptFunc(0, func(i int) string { return strconv.Itoa(i) + "|" })
	n, _, _ := strings.Cut(ansi.Strip(ta.View()), "|")
	off, _ := strconv.Atoi(strings.TrimSpace(n))
	return off
}

// inputRange is the selected range in text order; ok is false without one.
func (a *app) inputRange() (from, to inputPos, ok bool) {
	if a.inputSel == nil || a.inputSel.value != a.input.Value() {
		return from, to, false
	}
	from, to = a.inputSel.anchor, cursorPos(a.input)
	if to.before(from) {
		from, to = to, from
	}
	return from, to, from != to
}

// cutInput splits the prompt text around the selection.
func (a *app) cutInput() (before, selected, after string) {
	from, to, ok := a.inputRange()
	if !ok {
		return a.input.Value(), "", ""
	}
	rows := strings.Split(a.input.Value(), "\n")
	index := func(p inputPos) int {
		n := len(string([]rune(rows[p.row])[:p.col]))
		for _, r := range rows[:p.row] {
			n += len(r) + 1
		}
		return n
	}
	v, i, j := a.input.Value(), index(from), index(to)
	return v[:i], v[i:j], v[j:]
}

func (a *app) inputSelected() string {
	_, s, _ := a.cutInput()
	return s
}

func (a *app) deleteInputSelection() {
	from, _, _ := a.inputRange()
	before, _, after := a.cutInput()
	a.input.SetValue(before + after)
	a.setInputCursor(from)
	a.inputSel = nil
}

// setInputCursor moves the cursor and scrolls the box to it.
func (a *app) setInputCursor(p inputPos) {
	moveCursorTo(&a.input, p)
	a.input, _ = a.input.Update(nil) // only Update scrolls
}

// selectionMove is the cursor key a selecting key stands for.
func selectionMove(m tea.KeyMsg) (tea.KeyMsg, bool) {
	switch m.Type {
	case tea.KeyShiftLeft:
		return tea.KeyMsg{Type: tea.KeyLeft, Alt: m.Alt}, true
	case tea.KeyShiftRight:
		return tea.KeyMsg{Type: tea.KeyRight, Alt: m.Alt}, true
	case tea.KeyCtrlShiftLeft:
		return tea.KeyMsg{Type: tea.KeyLeft, Alt: true}, true
	case tea.KeyCtrlShiftRight:
		return tea.KeyMsg{Type: tea.KeyRight, Alt: true}, true
	case tea.KeyShiftUp:
		return tea.KeyMsg{Type: tea.KeyUp}, true
	case tea.KeyShiftDown:
		return tea.KeyMsg{Type: tea.KeyDown}, true
	case tea.KeyShiftHome:
		return tea.KeyMsg{Type: tea.KeyHome}, true
	case tea.KeyShiftEnd:
		return tea.KeyMsg{Type: tea.KeyEnd}, true
	case tea.KeyCtrlShiftHome:
		return tea.KeyMsg{Type: tea.KeyCtrlHome}, true
	case tea.KeyCtrlShiftEnd:
		return tea.KeyMsg{Type: tea.KeyCtrlEnd}, true
	}
	return m, false
}

// onInputSelKey extends, copies or deletes the selection. A key that inserts
// text removes the selected text first and is then handled as usual; any
// other key only ends the selection.
func (a *app) onInputSelKey(m tea.KeyMsg) (cmd tea.Cmd, handled bool) {
	_, _, selected := a.inputRange()
	if move, ok := selectionMove(m); ok {
		if !selected {
			a.inputSel = &inputSelection{cursorPos(a.input), a.input.Value()}
		}
		_, cmd = a.updateInput(move)
		return cmd, true
	}
	if !selected {
		a.inputSel = nil
		return nil, false
	}
	km := a.input.KeyMap
	switch {
	case m.Type == tea.KeyCtrlC:
		cmd = a.copyText(a.expandPastes(a.inputSelected()))
		a.inputSel = nil
		return cmd, true
	case key.Matches(m, km.DeleteCharacterBackward, km.DeleteCharacterForward, km.DeleteWordBackward, km.DeleteWordForward):
		a.deleteInputSelection()
		a.lastKey = a.now()
		a.inputChanged()
		return nil, true
	case (m.Type == tea.KeyRunes || m.Type == tea.KeySpace) && !m.Alt, key.Matches(m, km.InsertNewline, km.Paste):
		a.deleteInputSelection()
	}
	a.inputSel = nil
	return nil, false
}

// inputCell maps a screen position to a cell of the box's text area; in is
// false outside of it.
func (a *app) inputCell(x, y int) (cx, cy int, in bool) {
	top := a.height - a.statusHeight() - inputHeight - styleInputBox.GetVerticalFrameSize()
	cx = x - styleInputBox.GetBorderLeftSize() - styleInputBox.GetPaddingLeft()
	cy = y - top - styleInputBox.GetBorderTopSize() - styleInputBox.GetPaddingTop()
	return cx, cy, x >= 0 && x < a.chatWidth() && cy >= 0 && cy < inputHeight
}

// inputPosAt is the character under a cell. One row above or below the box
// counts too, so that dragging there scrolls.
func (a *app) inputPosAt(cx, cy int) inputPos {
	lines := inputLines(a.input)
	n := inputOffset(a.input) + min(max(cy, -1), inputHeight)
	l := lines[min(max(n, 0), len(lines)-1)]
	i, cells := 0, 0
	for i < len(l.text) && cells+runeCells(l.text[i]) <= cx {
		cells += runeCells(l.text[i])
		i++
	}
	if !l.last {
		i = min(i, max(len(l.text)-1, 0)) // past it is the next line's start
	}
	return inputPos{l.pos.row, l.pos.col + i}
}

// pressInput puts the cursor under a left press in the box.
func (a *app) pressInput(x, y int) {
	a.inputSel = nil
	cx, cy, in := a.inputCell(x, y)
	a.inputDrag = in
	if in {
		p := a.inputPosAt(cx, cy)
		a.inputPress = inputSelection{p, a.input.Value()}
		a.setInputCursor(p)
	}
}

// dragInput selects from the pressed character to the one under the pointer,
// both included, as in the chat.
func (a *app) dragInput(x, y int) {
	if a.inputPress.value != a.input.Value() {
		a.inputDrag = false // the text changed under the drag
		return
	}
	cx, cy, _ := a.inputCell(x, y)
	anchor, head := a.inputPress.anchor, a.inputPosAt(cx, cy)
	end := &head
	if head.before(anchor) {
		end = &anchor
	}
	line := strings.Split(a.input.Value(), "\n")[end.row]
	end.col = min(end.col+1, utf8.RuneCountInString(line))
	a.inputSel = &inputSelection{anchor, a.input.Value()}
	a.setInputCursor(head)
}

// inputView is the prompt box's content with the selection highlighted.
func (a *app) inputView() string {
	from, to, ok := a.inputRange()
	if !ok {
		return a.input.View()
	}
	off := inputOffset(a.input)
	rows := strings.Split(a.input.View(), "\n")
	for i, l := range inputLines(a.input) {
		if i < off || i-off >= len(rows) {
			continue
		}
		lo, hi := 0, len(l.text)
		if from.row == l.pos.row {
			lo = min(max(from.col-l.pos.col, 0), hi)
		}
		if to.row == l.pos.row {
			hi = min(max(to.col-l.pos.col, 0), hi)
		}
		if l.pos.row >= from.row && l.pos.row <= to.row && lo < hi {
			rows[i-off] = highlight(rows[i-off], textCells(string(l.text[:lo])), textCells(string(l.text[:hi])))
		}
	}
	return strings.Join(rows, "\n")
}
