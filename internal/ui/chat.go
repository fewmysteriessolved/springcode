package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/glamour"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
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
	itemGroup   // consecutive read-only tool calls, collapsible
	itemAgent   // a sub-agent: one row, collapsible to its transcript
	itemCompact // a summary of the conversation: running, then collapsible to the summary
	itemUndo    // an undo or redo: the label, collapsible to the files, then extra lines
)

// thinkMaxLines caps an expanded reasoning text.
const thinkMaxLines = 200

// readOnly reports whether consecutive calls of a tool may be grouped: every
// tool except the ones that change things (edit, write, shell, and
// task/subagent for sub-agents), so read/list/glob/grep, skill and MCP tools
// fold into one row.
func readOnly(name string) bool {
	switch name {
	case "edit", "write", "shell", "task", "subagent":
		return false
	}
	return true
}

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

	open      bool    // think row or group is expanded
	reasoning string  // think row: the request's reasoning text (UI only)
	children  []*item // group: tool calls and think rows, in order
	sub       *subAgent
	summary   string   // compact row: the summary, shown as markdown when open
	files     []string // undo row: the restored paths, shown when open
	lines     []string // undo row: lines that always show under it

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

	retry *retryRow // the request failed and is waiting to be sent again
	draft []*item   // the assistant text of the request in flight: a retry takes it back

	dir        string          // project dir: tool paths under it are shown relative
	reasonBuf  strings.Builder // reasoning of the request in flight
	sel        int             // 1 + index of the selected collapsible row; 0 none
	cursorLine int             // first view line of the cursor row, set by View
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
	c.waiting, c.waitSince = true, c.clock()
	c.reasonBuf.Reset()
	c.draft = nil
}

// tools yields every tool item, including those inside groups.
func (c *chat) tools(f func(*item) bool) {
	for _, it := range c.items {
		if it.kind == itemTool && f(it) {
			return
		}
		for _, ch := range it.children {
			if ch.kind == itemTool && f(ch) {
				return
			}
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

// addTool appends a tool call, joining the trailing group (or promoting a
// trailing single read-only call to a group) when both are read-only.
func (c *chat) addTool(t *item) {
	l := c.last()
	if readOnly(t.name) && l != nil {
		switch {
		case l.kind == itemGroup:
			l.children = append(l.children, t)
			return
		case l.kind == itemTool && readOnly(l.name):
			c.items[len(c.items)-1] = &item{kind: itemGroup, children: []*item{l, t}}
			return
		}
	}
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
	case agent.ToolStartEvent:
		c.finishAssistant()
		c.addTool(&item{kind: itemTool, id: e.ID, name: e.Name, running: true})
	case agent.ToolEndEvent:
		c.tools(func(it *item) bool {
			if it.id != e.ID {
				return false
			}
			it.running = false
			it.err = e.Err
			it.text = e.Result.Title
			it.diff = e.Result.Diff
			return true
		})
	case agent.TurnDoneEvent:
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
	c.reasonBuf.WriteString(text)
}

// AddThink adds the request's timing row and attaches its reasoning. A
// request that produced no text lands inside a trailing tool group, so a run
// of tool-only steps stays one row.
func (c *chat) AddThink(summary string) {
	c.finishAssistant()
	t := &item{kind: itemThink, text: summary, reasoning: strings.TrimSpace(c.reasonBuf.String())}
	c.reasonBuf.Reset()
	if l := c.last(); l != nil && l.kind == itemGroup {
		l.children = append(l.children, t)
		return
	}
	if l := c.last(); l != nil && l.kind == itemTool && readOnly(l.name) {
		c.items[len(c.items)-1] = &item{kind: itemGroup, children: []*item{l, t}}
		return
	}
	c.items = append(c.items, t)
}

// ExpandDiffs unfolds every folded diff.
func (c *chat) ExpandDiffs() {
	for _, it := range c.items {
		it.expanded = true
		for _, ch := range it.children {
			ch.expanded = true
		}
	}
}

// collapsible reports whether a top-level row can be opened.
func (c *chat) collapsible(it *item) bool {
	switch it.kind {
	case itemGroup:
		return c.groupCalls(it) > 1 || len(it.children) > 1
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

// SetOpen opens or closes every collapsible row (/expand, /collapse).
func (c *chat) SetOpen(open bool) {
	for _, it := range c.items {
		if c.collapsible(it) {
			it.open = open
		}
		for _, ch := range it.children {
			if ch.kind == itemThink && ch.reasoning != "" {
				ch.open = open
			}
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
	c.items[i].open = !c.items[i].open
	return true
}

// View renders the transcript. Messages are separated by one blank line;
// tool rows and think rows sit directly under the message they belong to.
func (c *chat) View(width int) string {
	var b strings.Builder
	lines := 0
	for i, it := range c.items {
		if i > 0 {
			b.WriteString("\n")
			lines++
			if it.kind == itemUser || it.kind == itemAssistant || it.kind == itemNote {
				b.WriteString("\n")
				lines++
			}
		}
		row := c.render(it, width)
		if i == c.Selected() {
			c.cursorLine = lines
			row = styleSpin.Render("›") + strings.TrimPrefix(row, " ")
		}
		b.WriteString(row)
		lines += strings.Count(row, "\n")
	}
	if c.waiting || c.retry != nil {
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
		return bar(strings.TrimRight(it.markdown(width-2), "\n "), colAccent)
	case itemNote:
		return styleDim.Render(it.text)
	case itemThink:
		return c.renderThink(it, width, "  ")
	case itemGroup:
		return c.renderGroup(it, width)
	case itemAgent:
		return c.renderAgent(it, width)
	case itemCompact:
		return c.renderCompact(it, width)
	case itemUndo:
		return c.renderUndo(it, width)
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

// groupCalls counts the tool calls in a group.
func (c *chat) groupCalls(g *item) int {
	n := 0
	for _, ch := range g.children {
		if ch.kind == itemTool {
			n++
		}
	}
	return n
}

// groupSummary is "read 4 · grep 1 · a.go, b.go, c.go, …" plus running
// spinner and failure count.
func (c *chat) groupSummary(g *item) string {
	var order []string
	count := map[string]int{}
	var files []string
	failed, running := 0, false
	for _, ch := range g.children {
		if ch.kind != itemTool {
			continue
		}
		if count[ch.name] == 0 {
			order = append(order, ch.name)
		}
		count[ch.name]++
		if ch.err != nil {
			failed++
		}
		running = running || ch.running
		if (ch.name == "read" || ch.name == "list") && ch.text != "" && !ch.running {
			files = append(files, filepath.Base(strings.Fields(ch.text)[0]))
		}
	}
	parts := make([]string, 0, len(order)+3)
	for _, n := range order {
		parts = append(parts, styleToolName.Render(n)+" "+itoa(count[n]))
	}
	if failed > 0 {
		parts = append(parts, styleErr.Render("✗ "+itoa(failed)))
	}
	if len(files) > 0 {
		list := files
		if len(list) > 3 {
			list = append(append([]string{}, list[:3]...), "…")
		}
		parts = append(parts, strings.Join(list, ", "))
	}
	out := strings.Join(parts, " · ")
	if running {
		out += "  " + styleDim.Render(c.frame)
	}
	return out
}

func (c *chat) renderGroup(g *item, width int) string {
	if !c.collapsible(g) { // a single call, shown as its plain row
		for _, ch := range g.children {
			if ch.kind == itemTool {
				return c.renderTool(ch, width, "  ")
			}
		}
	}
	row := "  " + styleDim.Render(marker(true, g.open)) + c.groupSummary(g)
	if !g.open {
		return row
	}
	out := []string{row}
	for _, ch := range g.children {
		if ch.kind == itemThink {
			out = append(out, c.renderThink(ch, width, "    "))
		} else {
			out = append(out, c.renderTool(ch, width, "    "))
		}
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

func (c *chat) renderTool(it *item, width int, indent string) string {
	row := indent + styleToolName.Render(it.name)
	switch {
	case it.running:
		row += "  " + styleDim.Render(c.frame)
	case it.err != nil:
		row += "  " + styleErr.Render("✗ "+it.err.Error())
	default:
		row += "  " + relPath(c.dir, it.text)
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
