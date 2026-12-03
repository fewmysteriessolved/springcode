package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// customLabel is the last entry of every question: it opens a one-line input.
const customLabel = "Type your own answer"

// questionDialog is the question tool's dialog. It rides in a permDialog, so
// it queues, arms (waits until the user stops typing) and is dropped with
// the turn like a permission request.
type questionDialog struct {
	ev      agent.QuestionEvent
	idx     int        // the question that shows
	cursor  int        // row in the options; len(options) is the custom entry
	picked  []string   // answers of a multiple question so far, custom text included
	answers [][]string // finished questions
	typing  bool       // the one-line input is open
	input   textinput.Model
}

func newQuestionDialog(ev agent.QuestionEvent) *questionDialog {
	ti := textinput.New()
	ti.Prompt = "> "
	ti.CharLimit = 500
	return &questionDialog{ev: ev, input: ti}
}

func (q *questionDialog) cur() tool.Question { return q.ev.Questions[q.idx] }

// rows is the number of entries: the options and the custom one.
func (q *questionDialog) rows() int { return len(q.cur().Options) + 1 }

// openQuestion queues the main agent's questions.
func (a *app) openQuestionDialog(ev agent.QuestionEvent) {
	a.queuePerm(&permDialog{q: newQuestionDialog(ev)})
}

// questionView renders the open question as a box above the input.
func (a *app) questionView() string {
	q := a.perm.q
	inner := max(a.chatWidth()-stylePermBox.GetHorizontalFrameSize(), 10)
	cq := q.cur()
	var rows []string
	title := cq.Header
	if n := len(q.ev.Questions); n > 1 {
		title = fmt.Sprintf("%s (%d/%d)", cq.Header, q.idx+1, n)
	}
	rows = append(rows, styleToolName.Render(truncate(oneLine(printable(title)), inner)))
	for _, l := range hardwrap(oneLine(printable(cq.Question)), inner) {
		rows = append(rows, l)
	}
	rows = append(rows, "")
	line := func(i int, label, desc string) {
		mark := "  "
		if i == q.cursor {
			mark = "› "
		}
		box := ""
		if cq.Multiple {
			box = "[ ] "
			if slices.Contains(q.picked, label) {
				box = "[x] "
			}
		}
		text := printable(oneLine(label))
		if d := oneLine(printable(desc)); d != "" {
			text += styleDim.Render(" — " + d)
		}
		row := truncate(mark+box+text, inner)
		if i == q.cursor {
			row = styleOK.Render(truncate(mark+box+printable(oneLine(label)), inner))
			if d := oneLine(printable(desc)); d != "" && len(mark+box+label) < inner {
				row += styleDim.Render(truncate(" — "+d, inner-len([]rune(mark+box+label))))
			}
		}
		rows = append(rows, row)
	}
	for i, o := range cq.Options {
		line(i, o.Label, o.Description)
	}
	line(len(cq.Options), customLabel, "")
	if cq.Multiple {
		for _, p := range q.picked {
			if !slices.ContainsFunc(cq.Options, func(o tool.QuestionOption) bool { return o.Label == p }) {
				rows = append(rows, styleDim.Render(truncate("  [x] "+oneLine(printable(p)), inner)))
			}
		}
	}
	rows = append(rows, "")
	switch {
	case q.typing:
		q.input.Width = max(inner-4, 4)
		rows = append(rows, q.input.View(), styleDim.Render("[enter] ok  [esc] back to the options"))
	case cq.Multiple:
		rows = append(rows, styleDim.Render("[↑/↓] move  [space] toggle  [enter] confirm  [esc] dismiss"))
	default:
		rows = append(rows, styleDim.Render("[↑/↓] move  [enter] choose  [esc] dismiss"))
	}
	if !a.perm.armed {
		rows = append(rows, styleDim.Render(unarmedLine))
	}
	return stylePermBox.Width(a.chatWidth() - stylePermBox.GetHorizontalBorderSize()).Render(strings.Join(rows, "\n"))
}

// onQuestionKey handles a key while the question shows.
func (a *app) onQuestionKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	q := a.perm.q
	cq := q.cur()
	if m.String() == "ctrl+c" {
		a.cancelled, a.stopped = true, true
		if a.cancel != nil {
			a.cancel()
		}
		return a, a.answerQuestion(agent.QuestionReply{Dismissed: true})
	}
	if q.typing {
		switch m.Type {
		case tea.KeyEsc:
			q.typing = false
			q.input.Blur()
			q.input.SetValue("")
		case tea.KeyEnter:
			text := strings.TrimSpace(q.input.Value())
			if text == "" {
				return a, nil
			}
			q.typing = false
			q.input.Blur()
			q.input.SetValue("")
			if cq.Multiple {
				if !slices.Contains(q.picked, text) {
					q.picked = append(q.picked, text)
				}
				a.layout()
				return a, nil
			}
			return a, a.finishQuestion([]string{text})
		default:
			var cmd tea.Cmd
			q.input, cmd = q.input.Update(m)
			a.layout()
			return a, cmd
		}
		a.layout()
		return a, nil
	}
	switch m.String() {
	case "up", "k":
		q.cursor = (q.cursor + q.rows() - 1) % q.rows()
	case "down", "j":
		q.cursor = (q.cursor + 1) % q.rows()
	case "esc":
		return a, a.answerQuestion(agent.QuestionReply{Dismissed: true})
	case " ":
		if cq.Multiple && q.cursor < len(cq.Options) {
			l := cq.Options[q.cursor].Label
			if i := slices.Index(q.picked, l); i >= 0 {
				q.picked = slices.Delete(q.picked, i, i+1)
			} else {
				q.picked = append(q.picked, l)
			}
		}
	case "enter":
		switch {
		case q.cursor == len(cq.Options):
			q.typing = true
			return a, q.input.Focus()
		case cq.Multiple:
			return a, a.finishQuestion(a.orderedPicks())
		default:
			return a, a.finishQuestion([]string{cq.Options[q.cursor].Label})
		}
	}
	a.layout()
	return a, nil
}

// orderedPicks is the chosen answers: the options in their order, then typed ones.
func (a *app) orderedPicks() []string {
	q := a.perm.q
	var out []string
	for _, o := range q.cur().Options {
		if slices.Contains(q.picked, o.Label) {
			out = append(out, o.Label)
		}
	}
	for _, p := range q.picked {
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// finishQuestion stores the answer of the shown question and shows the next
// one, or sends all answers after the last.
func (a *app) finishQuestion(ans []string) tea.Cmd {
	q := a.perm.q
	q.answers = append(q.answers, ans)
	if q.idx+1 < len(q.ev.Questions) {
		q.idx++
		q.cursor, q.picked = 0, nil
		a.layout()
		return nil
	}
	return a.answerQuestion(agent.QuestionReply{Answers: q.answers})
}

// answerQuestion replies, closes the dialog and resumes reading the turn's
// events (the agent was blocked, so no wait was pending).
func (a *app) answerQuestion(r agent.QuestionReply) tea.Cmd {
	a.perm.q.ev.Reply <- r // buffered
	a.nextPerm()
	return a.wait(a.events)
}
