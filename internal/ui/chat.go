package ui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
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
	itemThink   // per-request timing row; collapsible when it holds reasoning
	itemAgent   // a sub-agent: one row, collapsible to its transcript
	itemCompact // a summary of the conversation: running, then collapsible to the summary
	itemUndo    // an undo or redo: the label, collapsible to the files, then extra lines
	itemFooter  // end of a turn: "◇ model 2m 14s"
)

// thinkMaxLines caps an expanded reasoning text.
const thinkMaxLines = 200

// toolFoldAt is how many log lines a running background job shows.
const toolFoldAt = 10

type item struct {
	kind     itemKind
	text     string // user/assistant text, note text, or tool title
	id       string // tool call id
	name     string // tool name
	running  bool
	err      error
	diff     string
	args     string // tool call: raw JSON arguments
	output   string // tool call: what the tool returned
	expanded bool
	toggled  bool // tool row: the user opened or closed it; open holds the choice
	final    bool // assistant text is complete: render markdown, once per width

	open      bool   // think row or group is expanded
	reasoning string // think row: the request's reasoning text (UI only)
	sub       *subAgent
	summary   string   // compact row: the summary, shown as markdown when open
	files     []string // undo row: the restored paths, shown when open
	lines     []string // undo row: lines that always show under it

	// markdown render cache for assistant items
	cacheWidth int
	cacheText  string
	cacheOut   string

	// unwrapped plain render, for finding soft wraps (selection.go)
	wideOK    bool
	wideText  string
	wideFinal bool
	wideOut   []string
}

// restyle drops every cached render so the next View draws with the
// current palette, sub-agent transcripts included.
func (c *chat) restyle() {
	for _, it := range c.items {
		it.cacheWidth, it.cacheText, it.cacheOut = 0, "", ""
		if it.sub != nil {
			it.sub.chat.restyle()
		}
	}
	for _, it := range c.draft {
		it.cacheWidth, it.cacheText, it.cacheOut = 0, "", ""
	}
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

	reqSet   bool
	reqAfter *item     // the last row before the request in flight; its think row goes right after it
	retry    *retryRow // the request failed and is waiting to be sent again
	draft    []*item   // the assistant text of the request in flight: a retry takes it back

	dir        string // project dir: tool paths under it are shown relative
	liveThink  *item
	reasonBuf  strings.Builder                   // reasoning of the request in flight
	sel        int                               // 1 + index of the selected collapsible row; 0 none
	cursorLine int                               // first view line of the cursor row, set by View
	spans      []lineSpan                        // first and last view line of each item, set by View
	mark       *selection                        // the marked text; while set, View records lines
	lines      []lineRec                         // what each view line shows, recorded while mark is set
	viewW      int                               // width of the last tool row drawn
	boxFrom    int                               // renderTool: first line of the output box, or -1
	toolOut    toolView                          // how tool output shows
	jobs       func(id string) (*tool.Job, bool) // finds a background shell job; nil means none
}

// lineSpan is the view lines an item occupies, both ends included.
type lineSpan struct{ first, last int }

// itemAt is the index of the item drawn on view line n, or -1 (a blank
// separator line, or past the end).
func (c *chat) itemAt(n int) int {
	for i, sp := range c.spans {
		if n >= sp.first && n <= sp.last && i < len(c.items) {
			return i
		}
	}
	return -1
}

// ClickLine selects the item drawn on view line n and, when it is
// collapsible, opens or closes it. It returns the item index, or -1 when
// the line holds no collapsible row (nothing changes then).
func (c *chat) ClickLine(n int) int {
	i := c.itemAt(n)
	if i < 0 || !c.collapsible(c.items[i]) {
		return -1
	}
	c.sel = i + 1
	c.flip(c.items[i])
	return i
}

// retryRow is the wait before a failed request is sent again.
type retryRow struct {
	until        time.Time
	attempt, max int
	reason       string
}

// text is "retrying in 4s (2/10)": whole seconds, rounded up, never below
// 0. With no fixed number of tries (no network) it is "(12)".
func (r *retryRow) text(now time.Time) string {
	secs := max(int((r.until.Sub(now)+time.Second-1)/time.Second), 0)
	n := itoa(r.attempt)
	if r.max > 0 {
		n += "/" + itoa(r.max)
	}
	return fmt.Sprintf("retrying in %ds (%s)", secs, n)
}

// clearRetry removes the retry row: the next attempt is streaming.
func (c *chat) clearRetry() { c.retry = nil }

// dropPartial takes back what the failed request showed: every row of its
// text, wherever other rows landed meanwhile, and its reasoning. The other
// rows keep their order and the cursor stays on its row. (Tool-call
// fragments are never shown.)
func (c *chat) dropPartial() {
	c.liveThink = nil
	c.reasonBuf.Reset()
	if len(c.draft) == 0 {
		return
	}
	gone := map[*item]bool{}
	for _, it := range c.draft {
		gone[it] = true
	}
	c.draft = nil
	var sel *item
	if i := c.Selected(); i >= 0 {
		sel = c.items[i]
	}
	kept := c.items[:0:0]
	for _, it := range c.items {
		if !gone[it] {
			kept = append(kept, it)
		}
	}
	c.items, c.sel = kept, 0
	for i, it := range c.items {
		if it == sel {
			c.sel = i + 1
		}
	}
}

// reset replaces the transcript (resume, /new) and clears the cursor.
func (c *chat) reset(items []*item) {
	c.liveThink = nil
	c.items, c.sel, c.waiting, c.retry, c.draft = items, 0, false, nil, nil
	c.reasonBuf.Reset()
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

// startWaiting marks the start of a model request: the thinking row shows,
// and reasoning from an earlier request that never finished is dropped.
func (c *chat) startWaiting() {
	if c.liveThink != nil {
		c.removeItem(c.liveThink)
		c.liveThink = nil
	}
	c.waiting, c.waitSince = true, c.clock()
	c.reasonBuf.Reset()
	c.draft = nil
	c.reqAfter, c.reqSet = c.last(), true
}

// tools yields every tool item.
func (c *chat) tools(f func(*item) bool) {
	for _, it := range c.items {
		if it.kind == itemTool && f(it) {
			return
		}
	}
}

func (c *chat) toolRunning() bool {
	running := false
	c.tools(func(it *item) bool { running = it.running; return running })
	return running
}

// last is the trailing top-level item, or nil.
func (c *chat) last() *item {
	if n := len(c.items); n > 0 {
		return c.items[n-1]
	}
	return nil
}

// addTool appends a tool call: every call is its own block.
func (c *chat) addTool(t *item) {
	c.items = append(c.items, t)
}

func (c *chat) Apply(ev agent.Event) {
	switch ev.(type) {
	case agent.TextEvent:
		c.waiting = false
		c.retry = nil
	case agent.ToolStartEvent, agent.TurnDoneEvent:
		c.waiting = false
		c.retry = nil
		c.draft = nil // the request's text is final
	case agent.UsageEvent:
		c.retry = nil
		c.draft = nil
	case agent.ToolEndEvent:
		defer func() {
			if !c.toolRunning() {
				c.startWaiting()
			}
		}()
	}
	switch e := ev.(type) {
	case agent.CompactEvent:
		c.applyCompact(e)
	case agent.RetryEvent:
		// The next attempt replaces this request as a whole.
		c.dropPartial()
		until := c.clock().Add(e.Delay)
		c.retry = &retryRow{until: until, attempt: e.Attempt, max: e.Max, reason: oneLine(e.Reason)}
		c.waiting, c.waitSince = true, until
	case agent.TextEvent:
		if n := len(c.items); n > 0 && c.items[n-1].kind == itemAssistant && !c.items[n-1].final {
			c.items[n-1].text += e.Text
			return
		}
		it := &item{kind: itemAssistant, text: e.Text}
		c.items = append(c.items, it)
		c.draft = append(c.draft, it)
	case agent.StallEvent:
		c.finishAssistant()
		c.items = append(c.items, &item{kind: itemNote, text: stallLabel(e.Reason)})
	case agent.ToolStartEvent:
		c.finishAssistant()
		c.addTool(&item{kind: itemTool, id: e.ID, name: e.Name, args: e.Args, running: true})
	case agent.ToolEndEvent:
		// Ids can repeat across turns: the end belongs to the newest call
		// still running, else to the newest call with that id.
		var hit *item
		for i := len(c.items) - 1; i >= 0; i-- {
			it := c.items[i]
			if it.kind != itemTool || it.id != e.ID {
				continue
			}
			if it.running {
				hit = it
				break
			}
			if hit == nil {
				hit = it
			}
		}
		if hit != nil {
			hit.running = false
			hit.err = e.Err
			hit.text = e.Result.Title
			hit.diff = e.Result.Diff
			hit.output = e.Result.Output
		}
	case agent.TurnDoneEvent:
		if c.liveThink != nil {
			c.liveThink.text = "Thinking"
			c.liveThink = nil
		}
		c.reasonBuf.Reset()
		c.finishAssistant()
		c.dropRunningCompact()
		switch {
		case e.Interrupted:
			c.items = append(c.items, &item{kind: itemNote, text: "[interrupted]"})
		case e.Err != nil:
			c.items = append(c.items, &item{kind: itemNote, text: "✗ " + e.Err.Error()})
		}
	}
}

// applyCompact shows a compaction: a running row while the summary is
// written, which then becomes the collapsible row. A failure is one dim row
// (a cancel and a quiet failure, which the end of the turn reports, leave
// none).
func (c *chat) applyCompact(e agent.CompactEvent) {
	if e.Running {
		c.waiting, c.retry = false, nil
		c.finishAssistant()
		c.items = append(c.items, &item{kind: itemCompact, running: true})
		return
	}
	var row *item
	for _, it := range c.items {
		if it.kind == itemCompact && it.running {
			row = it
		}
	}
	if e.Err == nil {
		if row == nil {
			row = &item{kind: itemCompact}
			c.items = append(c.items, row)
		}
		row.running = false
		row.text = tokens.CompactLabel(e.Before, e.After, e.Estimated)
		row.summary = e.Summary
		return
	}
	if row != nil {
		c.removeItem(row)
	}
	if !errors.Is(e.Err, context.Canceled) && !e.Quiet {
		c.items = append(c.items, &item{kind: itemNote, text: "compaction failed: " + agent.FailReason(e.Err)})
	}
}

// dropRunningCompact removes a row whose compaction never reported its end
// (the turn ended first).
func (c *chat) dropRunningCompact() {
	for _, it := range c.items {
		if it.kind == itemCompact && it.running {
			c.removeItem(it)
			return
		}
	}
}

// removeItem takes a top-level row out; the cursor stays on its row.
func (c *chat) removeItem(gone *item) {
	var sel *item
	if i := c.Selected(); i >= 0 {
		sel = c.items[i]
	}
	kept := c.items[:0:0]
	for _, it := range c.items {
		if it != gone {
			kept = append(kept, it)
		}
	}
	c.items, c.sel = kept, 0
	for i, it := range c.items {
		if it == sel {
			c.sel = i + 1
		}
	}
}

// placeAgent puts an agent row where the parent's subagent tool call toolID
// is, so the call is not shown twice. The row leaves any earlier place (a
// follow-up moves it down); without that call it is appended. It reports
// whether the call was found.
func (c *chat) placeAgent(toolID string, row *item) bool {
	at := -1
	for i, it := range c.items {
		if it.kind == itemTool && it.id == toolID {
			at = i
		}
	}
	if at < 0 {
		return false
	}
	sel := c.Selected()
	var selItem *item
	if sel >= 0 {
		selItem = c.items[sel]
	}
	if c.reqAfter == c.items[at] {
		c.reqAfter = row
	}
	c.items[at] = row
	for i, it := range c.items {
		if it == row && i != at {
			c.items = append(c.items[:i], c.items[i+1:]...)
			break
		}
	}
	c.sel = 0
	for i, it := range c.items {
		if it == selItem {
			c.sel = i + 1
		}
	}
	return true
}

// finishAssistant marks the trailing assistant text complete, so it is
// rendered as markdown (once) instead of as plain streaming text.
func (c *chat) finishAssistant() {
	if n := len(c.items); n > 0 && c.items[n-1].kind == itemAssistant {
		c.items[n-1].final = true
	}
}

// AddReasoning collects reasoning text of the request in flight. It is shown
// only when its think row is expanded, and never stored or sent anywhere.
func (c *chat) AddReasoning(text string) {
	c.retry = nil
	if text == "" {
		return
	}
	c.reasonBuf.WriteString(text)
	if c.liveThink == nil {
		if strings.TrimSpace(text) == "" {
			return
		}
		c.liveThink = &item{kind: itemThink, text: "Thinking"}
		c.items = append(c.items, c.liveThink)
		c.draft = append(c.draft, c.liveThink)
	}
	c.liveThink.reasoning = c.reasonBuf.String()
}

// AddThink adds the request's timing row and attaches its reasoning.
func (c *chat) AddThink(summary string) {
	c.finishAssistant()
	if c.liveThink != nil {
		c.liveThink.text = summary
		c.liveThink = nil
		c.reasonBuf.Reset()
		return
	}
	c.reasonBuf.Reset()
	row := &item{kind: itemThink, text: summary}
	// The row belongs to the request: it sits before what that request
	// produced (its reply and tool calls), after the rows of earlier requests.
	at := len(c.items)
	if c.reqSet {
		at = 0
		if c.reqAfter != nil {
			at = -1
			for i, it := range c.items {
				if it == c.reqAfter {
					at = i + 1
				}
			}
		}
		if at < 0 {
			at = len(c.items)
		}
	}
	sel := c.Selected()
	c.items = append(c.items, nil)
	copy(c.items[at+1:], c.items[at:])
	c.items[at] = row
	if sel >= at && c.sel > 0 {
		c.sel++
	}
}

// AddFooter ends a turn with its footer: the model ref ("provider/model")
// and how long the turn took. A turn that showed no answer and no tool call
// since the last user message gets none.
func (c *chat) AddFooter(ref string, took time.Duration) {
	answered := false
	for i := len(c.items) - 1; i >= 0 && c.items[i].kind != itemUser; i-- {
		if k := c.items[i].kind; k == itemAssistant || k == itemTool || k == itemAgent {
			answered = true
			break
		}
	}
	if !answered {
		return
	}
	c.items = append(c.items, &item{kind: itemFooter, name: ref, text: fmtElapsed(took)})
}

// fmtElapsed is a turn's length the way Crush shows it: "850ms", "12s",
// "2m 14s", "1h 3m".
func fmtElapsed(d time.Duration) string {
	switch {
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm %ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
}

// renderFooter is "◇ model via provider 2m 14s".
func renderFooter(it *item, width int) string {
	row := "  " + styleSpin.Render("◇")
	if it.name != "" {
		prov, model, ok := strings.Cut(it.name, "/")
		if !ok {
			prov, model = "", it.name
		}
		row += " " + styleToolName.Render(model)
		if prov != "" {
			row += styleDim.Render(" via " + prov)
		}
	}
	row += " " + styleDim.Render(it.text)
	return truncate(row, max(width, 10))
}

// ExpandDiffs unfolds every folded diff.
func (c *chat) ExpandDiffs() {
	for _, it := range c.items {
		it.expanded = true
	}
}

// collapsible reports whether a top-level row can be opened.
func (c *chat) collapsible(it *item) bool {
	switch it.kind {
	case itemTool:
		return c.toolFoldable(it)
	case itemThink:
		return it.reasoning != ""
	case itemAgent:
		return true
	case itemCompact:
		return !it.running && it.summary != ""
	case itemUndo:
		return len(it.files) > 0
	}
	return false
}

// flip opens or closes a row; a tool row remembers the choice, whatever the
// output setting says.
func (c *chat) flip(it *item) {
	if it.kind == itemTool {
		it.open, it.toggled = !c.toolOpen(it), true
		return
	}
	it.open = !it.open
}

// SetOpen opens or closes every collapsible row (/expand, /collapse).
func (c *chat) SetOpen(open bool) {
	for _, it := range c.items {
		if c.collapsible(it) {
			it.open, it.toggled = open, true
		}
	}
}

// MoveCursor moves the selection to the previous (-1) or next (+1)
// collapsible row. From no selection it starts at the newest row.
func (c *chat) MoveCursor(dir int) {
	start := c.Selected()
	if start < 0 {
		start = len(c.items)
		if dir > 0 {
			start = -1
		}
	}
	for i := start + dir; i >= 0 && i < len(c.items); i += dir {
		if c.collapsible(c.items[i]) {
			c.sel = i + 1
			return
		}
	}
}

// Selected is the index of the selected row, or -1.
func (c *chat) Selected() int {
	if c.sel <= 0 || c.sel > len(c.items) {
		return -1
	}
	return c.sel - 1
}

// ClearCursor drops the selection; false when nothing was selected.
func (c *chat) ClearCursor() bool {
	had := c.Selected() >= 0
	c.sel = 0
	return had
}

// ToggleCursor opens or closes the selected row; false when nothing is selected.
func (c *chat) ToggleCursor() bool {
	i := c.Selected()
	if i < 0 {
		return false
	}
	c.flip(c.items[i])
	return true
}

// View renders the transcript: every message and tool block is separated
// by one blank line.
func (c *chat) View(width int) string {
	var b strings.Builder
	lines := 0
	c.spans = c.spans[:0]
	var rows []string
	c.lines = c.lines[:0]
	for i, it := range c.items {
		if i > 0 {
			rows = append(rows, "")
			lines += 2
			if c.mark != nil {
				p := c.spans[i-1]
				c.lines = append(c.lines, lineRec{item: i - 1, off: p.last - p.first + 1})
			}
		}
		c.boxFrom = -1
		row := c.render(it, width)
		if i == c.Selected() {
			c.cursorLine = lines
			row = styleSpin.Render("›") + strings.TrimPrefix(row, " ")
		}
		rows = append(rows, row)
		n := strings.Count(row, "\n")
		c.spans = append(c.spans, lineSpan{lines, lines + n})
		lines += n
		if c.mark != nil {
			c.lines = append(c.lines, c.itemRecs(i, it, row, c.boxFrom)...)
		}
	}
	if c.mark != nil && c.mark.ready {
		all := splitLines(strings.Join(rows, "\n"))
		c.paint(all)
		rows = []string{joinLines(all)}
	}
	for i, r := range rows {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(r)
	}
	if (c.waiting && c.liveThink == nil) || c.retry != nil {
		if len(c.items) > 0 {
			b.WriteString("\n\n")
		}
		if c.retry != nil {
			b.WriteString(c.retryRow(width))
		} else {
			b.WriteString(c.thinkingRow())
		}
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

// retryRow is "  ⠋ retrying in 4s (2/10): reason". The countdown comes from
// the clock at each redraw, so it only costs anything while it is visible.
func (c *chat) retryRow(width int) string {
	r := c.retry
	text := r.text(c.clock())
	if r.reason != "" {
		text += ": " + r.reason
	}
	return "  " + styleSpin.Render(c.frame) + " " + styleDim.Render(truncate(text, max(width-4, 10)))
}

func (c *chat) render(it *item, width int) string {
	switch it.kind {
	case itemUser:
		return bar(styleUserText.Render(wrap(it.text, width-2)), colSienna)
	case itemAssistant:
		return indentLines(strings.TrimRight(it.markdown(width-2), "\n "), "  ")
	case itemNote:
		return "  " + styleDim.Render(it.text)
	case itemThink:
		return c.renderThink(it, width, "  ")
	case itemAgent:
		return c.renderAgent(it, width)
	case itemCompact:
		return c.renderCompact(it, width)
	case itemUndo:
		return c.renderUndo(it, width)
	case itemFooter:
		return renderFooter(it, width)
	}
	return c.renderTool(it, width, "  ")
}

// renderCompact is "compacting…" with the spinner while it runs, then the
// row with its label; open, the summary follows as markdown under a dim
// label.
func (c *chat) renderCompact(it *item, width int) string {
	if it.running {
		return "  " + styleSpin.Render(c.frame) + " " + styleDim.Render("compacting…")
	}
	row := "  " + styleDim.Render(marker(it.summary != "", it.open)+it.text)
	if !it.open || it.summary == "" {
		return row
	}
	w := max(width-6, 10)
	if it.cacheOut == "" || it.cacheWidth != w || it.cacheText != it.summary {
		out := wrap(it.summary, w)
		if md, err := renderMarkdown(it.summary, w); err == nil {
			out = strings.Trim(md, "\n")
		}
		it.cacheWidth, it.cacheText, it.cacheOut = w, it.summary, out
	}
	out := []string{row, "    " + styleDim.Render("summary")}
	for _, l := range splitLines(it.cacheOut) {
		out = append(out, "    "+l)
	}
	return joinLines(out)
}

// renderUndo is the undo row: "▸ undone: 3 files restored"; open, the files
// follow. The extra lines (what was not restored, why only messages) always
// show.
func (c *chat) renderUndo(it *item, width int) string {
	w := max(width-6, 10)
	out := []string{"  " + styleDim.Render(truncate(marker(len(it.files) > 0, it.open)+it.text, max(width-4, 10)))}
	if it.open {
		for _, f := range it.files {
			out = append(out, "    "+styleDim.Render(truncate(f, w)))
		}
	}
	for _, l := range it.lines {
		out = append(out, "    "+styleDim.Render(truncate(l, w)))
	}
	return joinLines(out)
}

// marker is ▸ / ▾ for a collapsible row, or nothing.
func marker(collapsible, open bool) string {
	switch {
	case !collapsible:
		return ""
	case open:
		return "▾ "
	}
	return "▸ "
}

func (c *chat) renderThink(it *item, width int, indent string) string {
	row := indent + styleDim.Render(marker(it.reasoning != "", it.open)+it.text)
	if it == c.liveThink && c.waiting {
		row = indent + marker(true, it.open) + strings.TrimSpace(c.thinkingRow())
	}
	if !it.open || it.reasoning == "" {
		return row
	}
	lines := splitLines(wrap(it.reasoning, width-len(indent)-4))
	hidden := 0
	if len(lines) > thinkMaxLines {
		hidden = len(lines) - thinkMaxLines
		lines = lines[:thinkMaxLines]
	}
	out := []string{row}
	for _, l := range lines {
		out = append(out, indent+"  "+styleDim.Render(l))
	}
	if hidden > 0 {
		out = append(out, indent+"  "+styleDim.Render("… "+itoa(hidden)+" more lines"))
	}
	return joinLines(out)
}

// relPath shows a leading absolute path under dir relative to it.
func relPath(dir, title string) string {
	if dir == "" || !strings.HasPrefix(title, "/") {
		return title
	}
	prefix := strings.TrimRight(dir, "/") + "/"
	if strings.HasPrefix(title, prefix) {
		return strings.TrimPrefix(title, prefix)
	}
	return title
}

// toolLabel is a tool's display name: "read" → "Read", MCP names as they are.
func toolLabel(name string) string {
	if name == "" || strings.ContainsAny(name, "_.:") {
		return name
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// toolCommand is the shell command of a call, from its arguments.
func toolCommand(it *item) string {
	if it.name != "shell" || it.args == "" {
		return ""
	}
	var a struct{ Command string }
	if json.Unmarshal([]byte(it.args), &a) != nil {
		return ""
	}
	return strings.TrimSpace(a.Command)
}

// toolParam is what the header shows after the name: the result's title,
// or (still running, or rebuilt from history) the call's main argument.
func toolParam(it *item) string {
	if it.text != "" {
		return it.text
	}
	if it.args == "" {
		return ""
	}
	var a map[string]any
	if json.Unmarshal([]byte(it.args), &a) != nil {
		return ""
	}
	for _, k := range []string{"command", "path", "file_path", "pattern", "query", "url", "description"} {
		if v, ok := a[k].(string); ok && v != "" {
			return strings.SplitN(strings.TrimSpace(v), "\n", 2)[0]
		}
	}
	return ""
}

// outputLines is a tool's output as display lines: tabs expanded, trailing
// blank lines dropped.
func outputLines(out string) []string {
	out = strings.TrimRight(cleanOutput(out), "\n ")
	if strings.TrimSpace(out) == "" {
		return nil
	}
	return splitLines(strings.ReplaceAll(out, "\t", "    "))
}

// toolFoldable reports whether a tool block hides lines until opened.
func (c *chat) toolFoldable(it *item) bool {
	if it.name == "todowrite" {
		return false // always open: see toolOpen
	}
	if it.running {
		return true // the toggle is kept for when the output arrives
	}
	if it.err != nil {
		// A one-line error the header hint holds whole has nothing to open.
		w := c.viewW
		if w == 0 {
			w = 80
		}
		msg := strings.TrimSpace(cleanOutput(it.err.Error()))
		if strings.Contains(msg, "\n") || lipgloss.Width(msg) > max(w-lipgloss.Width(toolLabel(it.name))-lipgloss.Width(toolParam(it))-12, 8) {
			return true
		}
		if it.diff == "" && len(outputLines(shownOutput(it))) == 0 {
			return false
		}
	}
	if it.diff != "" {
		return len(splitLines(strings.TrimRight(it.diff, "\n"))) > diffFoldAt
	}
	// A closed row is its header alone, so any output, or a command the
	// header cuts short, is something to open.
	return len(outputLines(shownOutput(it))) > 0 || c.cmdCut(it)
}

// cmdCut reports whether the header row cannot hold the call's whole
// command: it has several lines or is wider than the room left.
func (c *chat) cmdCut(it *item) bool {
	w := c.viewW
	if w == 0 {
		w = 80
	}
	cmd := cleanOutput(toolCommand(it))
	room := max(w-lipgloss.Width(toolLabel(it.name))-4, 10)
	return cmd != "" && (strings.Contains(cmd, "\n") || lipgloss.Width(cmd) > room)
}

// renderTool is one tool block: "✓ Shell  title", the full command when the
// header can't hold it, then the output (or diff) in a shaded box. A closed
// row shows the header alone; a diff shows its first diffFoldAt lines.
func (c *chat) renderTool(it *item, width int, indent string) string {
	var icon string
	job := c.backgroundJob(it)
	var info tool.JobInfo
	if job != nil {
		info = job.Info()
	}
	switch {
	case job != nil && info.Running:
		icon = styleSpin.Render(c.frame)
	case job != nil && info.State != "exited 0" && info.State != tool.StateStopped:
		icon = styleErr.Render("✗")
	case job != nil:
		icon = styleOK.Render("✓")
	case it.running:
		icon = styleSpin.Render(c.frame)
	case it.err != nil:
		icon = styleErr.Render("✗")
	default:
		icon = styleOK.Render("✓")
	}
	c.viewW = width
	name := toolLabel(it.name)
	param := relPath(c.dir, cleanLine(toolParam(it)))
	room := max(width-len(indent)-lipgloss.Width(name)-4, 10)
	cmd := cleanOutput(toolCommand(it))
	showCmd := cmd != "" && (strings.Contains(cmd, "\n") || lipgloss.Width(cmd) > room)
	open := c.toolOpen(it)
	showCmd = showCmd && (open || it.running)
	row := indent + icon + " " + styleToolName.Render(name)
	if param != "" {
		row += " " + truncate(param, room)
	}
	if job != nil {
		row += " " + styleDim.Render(info.State+" · "+fmtElapsed(info.Elapsed))
	}
	body := indent + "  "
	bodyW := max(width-len(body), 10)
	var hintLine string
	if hint := toolHint(it); hint != "" && !open && !it.running && job == nil {
		if avail := width - lipgloss.Width(row) - 1; avail >= 8 {
			row += " " + styleDim.Render(truncate(hint, avail))
		} else {
			hintLine = body + styleDim.Render(truncate(hint, bodyW))
		}
	}
	out := []string{row}
	if hintLine != "" {
		out = append(out, hintLine)
	}
	if showCmd {
		for _, l := range splitLines(wrap(cmd, bodyW)) {
			out = append(out, body+styleUserText.Render(l))
		}
	}
	if job != nil {
		// A background call shows the last lines of its log, live.
		out = append(out, "")
		c.boxFrom = len(out)
		box := styleOutput.Width(max(bodyW, 10))
		for _, l := range job.Tail(toolFoldAt) {
			out = append(out, body+box.Render(" "+truncate(cleanLine(l), max(bodyW, 10)-2)))
		}
		return joinLines(out)
	}
	if it.err != nil && open {
		el := splitLines(wrap(strings.TrimSpace(cleanOutput(it.err.Error())), bodyW))
		more := 0
		if n := c.toolOut.capLines(); len(el) > n {
			more, el = len(el)-n, el[:n]
		}
		for _, l := range el {
			out = append(out, body+styleErr.Render(l))
		}
		if more > 0 {
			out = append(out, body+styleDim.Render("+"+itoa(more)+" more lines"))
		}
	}
	if it.running {
		return joinLines(out)
	}
	if it.diff != "" {
		if showCmd || (it.err != nil && open) {
			out = append(out, "")
		}
		diff, more := strings.TrimRight(it.diff, "\n"), 0
		if dl := splitLines(diff); open && len(dl) > c.toolOut.capLines() {
			more = len(dl) - c.toolOut.capLines()
			diff = joinLines(dl[:c.toolOut.capLines()])
		}
		out = append(out, indentLines(renderDiff(diff, open), indent))
		if more > 0 {
			out = append(out, indent+"  "+styleDim.Render("+"+itoa(more)+" more lines"))
		}
		return joinLines(out)
	}
	lines := outputLines(shownOutput(it))
	if len(lines) == 0 {
		return joinLines(out)
	}
	if !open {
		return joinLines(out) // the header's hint says how many lines wait
	}
	tail := ""
	switch {
	case len(lines) > c.toolOut.capLines():
		tail = "+" + itoa(len(lines)-c.toolOut.capLines()) + " more lines"
		lines = lines[:c.toolOut.capLines()]
	}
	boxW := max(bodyW, 10)
	box := styleOutput.Width(boxW)
	out = append(out, "")
	c.boxFrom = len(out)
	for _, l := range lines {
		out = append(out, body+box.Render(" "+truncate(l, boxW-2)))
	}
	if tail != "" {
		out = append(out, body+box.Render(" "+styleDim.Render(tail)))
	}
	return joinLines(out)
}

var shellIDRe = regexp.MustCompile(`shell ID: (sh\d+)`)

// backgroundJob is the job a finished background shell call started, while
// the chat still knows it; nil for any other row.
func (c *chat) backgroundJob(it *item) *tool.Job {
	if c.jobs == nil || it.name != "shell" || it.err != nil || it.running || !strings.Contains(it.args, `"background"`) {
		return nil
	}
	var a struct{ Background bool }
	if json.Unmarshal([]byte(it.args), &a) != nil || !a.Background {
		return nil
	}
	m := shellIDRe.FindStringSubmatch(it.output)
	if m == nil {
		return nil
	}
	j, _ := c.jobs(m[1])
	return j
}

// indentLines prefixes every non-empty line of s.
func indentLines(s, prefix string) string {
	lines := splitLines(s)
	for i, l := range lines {
		if l != "" {
			lines[i] = prefix + l
		}
	}
	return joinLines(lines)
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
	r, err := glamour.NewTermRenderer(glamour.WithStyles(markdownStyle()), glamour.WithWordWrap(width))
	if err != nil {
		return "", err
	}
	out, err := r.Render(text)
	if err != nil {
		return "", err
	}
	lines := splitLines(out)
	for i, l := range lines {
		lines[i] = trimPadding(l)
	}
	return joinLines(lines), nil
}

// markdownStyle is glamour's dark style without the document margin: the
// chat indents messages itself.
func markdownStyle() ansi.StyleConfig {
	st := styles.DarkStyleConfig
	zero := uint(0)
	st.Document.Margin = &zero
	st.Document.BlockPrefix, st.Document.BlockSuffix = "", ""
	// An inline code span is a colour only: no background, no padding.
	st.Code = ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Color: &codeSpanColor}}
	return st
}

// padTail matches the styled spaces glamour pads each line with.
var padTail = regexp.MustCompile(`(?:\x1b\[[0-9;]*m| )+$`)

// trimPadding drops a line's trailing padding, then resets the style.
func trimPadding(l string) string {
	t := padTail.ReplaceAllString(l, "")
	if t == l || t == "" {
		return t
	}
	return t + "\x1b[0m"
}

// markdown renders the assistant text with glamour, falling back to plain
// text on failure, cached per width and source. While it streams, only the
// complete lines go through glamour (once per new line, not per delta, since
// glamour re-parses everything); the partial last line is rendered on its own.
// A code fence still open is closed for the render, so code shows
// highlighted as it arrives instead of switching style at the end.
func (it *item) markdown(width int) string {
	if width < 10 {
		width = 10
	}
	if it.final {
		return it.cachedMarkdown(it.text, width)
	}
	done, tail := "", it.text
	if cut := strings.LastIndexByte(it.text, '\n'); cut >= 0 {
		done, tail = it.text[:cut], it.text[cut+1:]
	}
	var parts []string
	if done != "" {
		src := done
		if at := openFenceAt(done); at >= 0 {
			open, _, _ := strings.Cut(done[at:], "\n")
			open = strings.TrimRight(open, "\r")
			k, ch, _ := fenceOpen(open)
			closer := strings.Repeat(string(ch), k)
			src += "\n" + closer
			if tail != "" { // a partial code line: a one-line block in the same fence
				tail = open + "\n" + tail + "\n" + closer
			}
		}
		parts = append(parts, strings.Trim(it.cachedMarkdown(src, width), "\n"))
	}
	if tail != "" {
		t := wrap(tail, width)
		if len(tail) <= maxLiveTail { // short, so rendering it on every delta is cheap
			t = strings.Trim(renderAssistant(tail, width, true), "\n")
		}
		parts = append(parts, t)
	}
	return strings.Join(parts, "\n")
}

// maxLiveTail is the longest partial line rendered as markdown while
// streaming; a longer one (a paragraph with no line breaks) stays plain
// until it ends, so the cost per delta stays bounded.
const maxLiveTail = 512

// cachedMarkdown is renderAssistant's final form of src, cached on the item.
func (it *item) cachedMarkdown(src string, width int) string {
	if it.cacheOut != "" && it.cacheWidth == width && it.cacheText == src {
		return it.cacheOut
	}
	out := renderAssistant(src, width, true)
	it.cacheWidth, it.cacheText, it.cacheOut = width, src, out
	return out
}

// renderAssistant is the one place that turns a reply into display lines
// (the chat view and the selection's unwrapped copy both use it).
func renderAssistant(text string, width int, final bool) string {
	if !final {
		at := openFenceAt(text)
		if at < 0 {
			return wrap(text, width)
		}
		head := strings.TrimRight(text[:at], "\n")
		rest := text[at:]
		_, rest, _ = strings.Cut(rest, "\n")
		out := codeBox(rest, width)
		if head != "" {
			out = wrap(head, width) + "\n\n" + out
		}
		return out
	}
	var blocks []string
	for _, p := range splitLeakedToolCalls(text) {
		if p.leaked {
			blocks = append(blocks, codeBox(strings.TrimSpace(p.text), width)+"\n"+styleDim.Render(leakedNote))
			continue
		}
		md := wrap(p.text, width)
		if r, err := renderMarkdown(escapeStrayBackticks(p.text), width); err == nil {
			md = r
		}
		if md = strings.Trim(md, "\n"); md != "" {
			blocks = append(blocks, md)
		}
	}
	return strings.Join(blocks, "\n\n")
}

// codeBox is text as a dim, shaded block (the look of tool output).
func codeBox(text string, width int) string {
	w := max(width, 10)
	box := styleOutput.Width(w)
	var out []string
	for _, l := range splitLines(wrap(strings.TrimRight(text, "\n"), w-2)) {
		out = append(out, box.Render(" "+l))
	}
	return joinLines(out)
}

// agentPlacement is a sub-agent row and the parent tool call it replaces.
type agentPlacement struct {
	callID string
	row    *item
}

// placeAgentsInOrder places rows (oldest first) where their parent tool calls
// are. Tool-call ids can repeat across turns, so the newest row is placed
// first and takes the newest call; each older row then takes the next one.
// Rows without a call are appended in their original order.
func (c *chat) placeAgentsInOrder(ps []agentPlacement) {
	var loose []*item
	for i := len(ps) - 1; i >= 0; i-- {
		if ps[i].callID == "" || !c.placeAgent(ps[i].callID, ps[i].row) {
			loose = append(loose, ps[i].row)
		}
	}
	for i := len(loose) - 1; i >= 0; i-- {
		c.items = append(c.items, loose[i])
	}
}

// stallLabel is the dim row that says the stall check made the agent go on.
func stallLabel(reason string) string { return "stall check: continued — " + reason }
