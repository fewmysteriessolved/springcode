package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/glamour"

	"github.com/fewmysteriessolved/springcode/internal/agent"
)

const (
	diffFoldAt   = 40
	diffFoldKeep = 20
)

type itemKind int

const (
	itemUser itemKind = iota
	itemAssistant
	itemTool
	itemNote
	itemFooter // per-request timing row, sits directly under the output
)

type item struct {
	kind     itemKind
	text     string // user/assistant text, note text, or tool title
	id       string // tool call id
	name     string // tool name
	running  bool
	err      error
	diff     string
	expanded bool
	final    bool // assistant text is complete: render markdown, once per width

	// markdown render cache for assistant items
	cacheWidth int
	cacheText  string
	cacheOut   string
}

// chat is the conversation transcript.
type chat struct {
	items []*item
	frame string // spinner frame shown on running tools and while thinking

	// waiting is true while the model works but nothing streams yet: after a
	// user message and after each tool finishes. View shows a thinking row.
	waiting   bool
	waitSince time.Time
	now       func() time.Time // injectable clock; nil means time.Now
}

func (c *chat) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *chat) AddUser(text string) {
	c.items = append(c.items, &item{kind: itemUser, text: text})
	c.startWaiting()
}

func (c *chat) startWaiting() { c.waiting, c.waitSince = true, c.clock() }

func (c *chat) toolRunning() bool {
	for _, it := range c.items {
		if it.kind == itemTool && it.running {
			return true
		}
	}
	return false
}

func (c *chat) Apply(ev agent.Event) {
	switch ev.(type) {
	case agent.TextEvent, agent.ToolStartEvent, agent.TurnDoneEvent:
		c.waiting = false
	case agent.ToolEndEvent:
		defer func() {
			if !c.toolRunning() {
				c.startWaiting()
			}
		}()
	}
	switch e := ev.(type) {
	case agent.TextEvent:
		if n := len(c.items); n > 0 && c.items[n-1].kind == itemAssistant && !c.items[n-1].final {
			c.items[n-1].text += e.Text
			return
		}
		c.items = append(c.items, &item{kind: itemAssistant, text: e.Text})
	case agent.ToolStartEvent:
		c.finishAssistant()
		c.items = append(c.items, &item{kind: itemTool, id: e.ID, name: e.Name, running: true})
	case agent.ToolEndEvent:
		for i := len(c.items) - 1; i >= 0; i-- {
			it := c.items[i]
			if it.kind == itemTool && it.id == e.ID {
				it.running = false
				it.err = e.Err
				it.text = e.Result.Title
				it.diff = e.Result.Diff
				return
			}
		}
	case agent.TurnDoneEvent:
		c.finishAssistant()
		switch {
		case e.Interrupted:
			c.items = append(c.items, &item{kind: itemNote, text: "[interrupted]"})
		case e.Err != nil:
			c.items = append(c.items, &item{kind: itemNote, text: "✗ " + e.Err.Error()})
		}
	}
}

// finishAssistant marks the trailing assistant text complete, so it is
// rendered as markdown (once) instead of as plain streaming text.
func (c *chat) finishAssistant() {
	if n := len(c.items); n > 0 && c.items[n-1].kind == itemAssistant {
		c.items[n-1].final = true
	}
}

// AddFooter adds the dim timing row under the request's output.
func (c *chat) AddFooter(text string) {
	c.finishAssistant()
	c.items = append(c.items, &item{kind: itemFooter, text: text})
}

// ExpandDiffs unfolds every folded diff.
func (c *chat) ExpandDiffs() {
	for _, it := range c.items {
		it.expanded = true
	}
}

func (c *chat) View(width int) string {
	var b strings.Builder
	for i, it := range c.items {
		if i > 0 {
			b.WriteString("\n")
			if it.kind != itemFooter {
				b.WriteString("\n")
			}
		}
		b.WriteString(c.render(it, width))
	}
	if c.waiting {
		if len(c.items) > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(c.thinkingRow())
	}
	return b.String()
}

// thinkingRow is "  ⠋ thinking… 12s": spinner in the accent colour, the
// seconds appear once the wait passes one second.
func (c *chat) thinkingRow() string {
	text := "thinking…"
	if s := int(c.clock().Sub(c.waitSince).Seconds()); s >= 1 {
		text += fmt.Sprintf(" %ds", s)
	}
	return "  " + styleSpin.Render(c.frame) + " " + styleDim.Render(text)
}

func (c *chat) render(it *item, width int) string {
	switch it.kind {
	case itemUser:
		return bar(styleUserText.Render(wrap(it.text, width-2)), colSienna)
	case itemAssistant:
		return bar(strings.TrimRight(it.markdown(width-2), "\n "), colAccent)
	case itemNote:
		return styleDim.Render(it.text)
	case itemFooter:
		return styleDim.Render("  " + it.text)
	}
	return c.renderTool(it, width)
}

func (c *chat) renderTool(it *item, width int) string {
	row := "  " + styleToolName.Render(it.name)
	switch {
	case it.running:
		row += "  " + styleDim.Render(c.frame)
	case it.err != nil:
		row += "  " + styleErr.Render("✗ "+it.err.Error())
	default:
		row += "  " + it.text
	}
	if it.diff == "" || it.running {
		return row
	}
	return row + "\n" + renderDiff(it.diff, it.expanded)
}

func renderDiff(diff string, expanded bool) string {
	lines := splitLines(strings.TrimRight(diff, "\n"))
	hidden := 0
	if !expanded && len(lines) > diffFoldAt {
		hidden = len(lines) - diffFoldKeep
		lines = lines[:diffFoldKeep]
	}
	out := make([]string, 0, len(lines)+1)
	for _, l := range lines {
		out = append(out, "  "+styleDiffLine(l))
	}
	if hidden > 0 {
		out = append(out, "  "+styleDim.Render("… "+itoa(hidden)+" more lines (enter to expand)"))
	}
	return joinLines(out)
}

func styleDiffLine(l string) string {
	switch {
	case strings.HasPrefix(l, "@@"):
		return styleHunk.Render(l)
	case strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
		return styleDim.Render(l)
	case strings.HasPrefix(l, "+"):
		return styleAdd.Render(l)
	case strings.HasPrefix(l, "-"):
		return styleDel.Render(l)
	}
	return l
}

// renderMarkdown renders text with glamour. A variable so tests can count calls.
var renderMarkdown = func(text string, width int) (string, error) {
	r, err := glamour.NewTermRenderer(glamour.WithStandardStyle("dark"), glamour.WithWordWrap(width))
	if err != nil {
		return "", err
	}
	return r.Render(text)
}

// markdown renders the assistant text. While it is still streaming it is
// plain wrapped text (glamour re-parses everything, which would make a long
// answer quadratic). Once final it is rendered with glamour, falling back to
// plain text on failure, and cached per width and text.
func (it *item) markdown(width int) string {
	if width < 10 {
		width = 10
	}
	if !it.final {
		return wrap(it.text, width)
	}
	if it.cacheOut != "" && it.cacheWidth == width && it.cacheText == it.text {
		return it.cacheOut
	}
	out := wrap(it.text, width)
	if md, err := renderMarkdown(it.text, width); err == nil {
		out = strings.Trim(md, "\n")
	}
	it.cacheWidth, it.cacheText, it.cacheOut = width, it.text, out
	return out
}
