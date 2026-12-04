package compact

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

// ---- sizes: the estimate of internal/tokens, which this package cannot import ----

// estimate is ceil(bytes/4), as tokens.Estimate.
func estimate(s string) int { return (len(s) + 3) / 4 }

// msgCost is a message's share of tokens.Measure.
func msgCost(m provider.Message) int {
	n := estimate(m.Content) + estimate(m.ToolCallID) + m.ImageTokens()
	for _, c := range m.ToolCalls {
		n += estimate(c.ID) + estimate(c.Name) + estimate(c.Args)
	}
	return n
}

func toolCost(t provider.ToolDef) int {
	params := t.Schema
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	type fn struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters"`
	}
	out, err := json.Marshal(struct {
		Type     string `json:"type"`
		Function fn     `json:"function"`
	}{"function", fn{t.Name, t.Description, params}})
	if err != nil {
		return estimate(t.Name + t.Description + string(t.Schema))
	}
	return estimate(string(out))
}

// measure is tokens.Measure(system, "", tools, nil, chat, 0).Total; a test
// in internal/tokens' dependents checks they agree.
func measure(system string, tools []provider.ToolDef, chat []provider.Message) int {
	n := estimate(system)
	for _, t := range tools {
		n += toolCost(t)
	}
	for _, m := range chat {
		n += msgCost(m)
	}
	return n
}

// ---- checkpoint messages ----

// CheckpointTags are the tags a checkpoint message is built from.
var CheckpointTags = []string{"conversation-checkpoint", "summary"}

// HarnessTags are all the tag names the harness writes around text it
// injects. Text from outside (instruction files) must not carry them. A new
// tag is added here and nowhere else.
var HarnessTags = append(slices.Clone(CheckpointTags), TagBackgroundResult, TagMessage, TagStall, "template", "system-reminder", "rules")

// Tag names the agent package writes around injected text.
const (
	TagBackgroundResult = "background-result"
	TagMessage          = "message"
	TagStall            = "stall-check"
)

// BackgroundResult is the user message text that reports a finished sub-agent.
func BackgroundResult(agent, id, report string) string {
	return "<" + TagBackgroundResult + ` agent="` + agent + `" id="` + id + `">` + escapeHarness(report) + "</" + TagBackgroundResult + ">"
}

// BackgroundShell is the user message text that reports a finished
// background shell job.
func BackgroundShell(id, text string) string {
	return "<" + TagBackgroundResult + ` shell="` + id + `">` + escapeHarness(text) + "</" + TagBackgroundResult + ">"
}

// Wrap puts text in the harness tag, one line apart.
func Wrap(tag, text string) string { return "<" + tag + ">\n" + text + "\n</" + tag + ">" }

func tagAlt(tags []string) string {
	q := make([]string, len(tags))
	for i, t := range tags {
		q[i] = regexp.QuoteMeta(t)
	}
	return strings.Join(q, "|")
}

// TagPattern is a regular expression source matching an opening or closing
// tag of any of tags, in any case, with spaces allowed after "<" and "/" and
// before ">" or attributes. The match is the whole tag.
func TagPattern(tags []string) string {
	return `(?i)<\s*/?\s*(?:` + tagAlt(tags) + `)(?:\s[^<>]*)?\s*>`
}

// Checkpoint is the text of a checkpoint message holding summary.
func Checkpoint(summary string) string {
	return "<" + CheckpointTags[0] + ">\n<" + CheckpointTags[1] + ">\n" + summary + "\n</" + CheckpointTags[1] + ">\n</" + CheckpointTags[0] + ">"
}

// CheckpointSummary is the summary inside a Checkpoint text.
func CheckpointSummary(content string) string {
	s := strings.TrimPrefix(content, "<"+CheckpointTags[0]+">\n<"+CheckpointTags[1]+">\n")
	return strings.TrimSuffix(s, "\n</"+CheckpointTags[1]+">\n</"+CheckpointTags[0]+">")
}

// IsCheckpoint reports whether m is the user message a session renders a
// compaction as.
func IsCheckpoint(m provider.Message) bool {
	return m.Role == provider.User && m.Checkpoint
}

// ---- Split ----

// Split says where to cut msgs, the model's view of a conversation: the
// messages before the cut are summarized, those from the cut on stay word
// for word. They are the newest ones that fit in keepTokens (by estimate),
// moved to a boundary: the oldest user message among them, else the oldest
// assistant message, else, when the newest call and its results are larger
// than keepTokens alone, before that group. A call is never parted from its
// results. ok is false when nothing would be summarized: everything fits
// in keepTokens, or only a checkpoint lies before the cut.
func Split(msgs []provider.Message, keepTokens int) (cut int, ok bool) {
	n := len(msgs)
	if n == 0 {
		return 0, false
	}
	keepTokens = max(keepTokens, 0)
	// s is the start of the newest messages that fit.
	s, sum := n, 0
	for s > 0 && sum+msgCost(msgs[s-1]) <= keepTokens {
		s--
		sum += msgCost(msgs[s])
	}
	switch {
	case s == 0:
		return 0, false
	case s == n && keepTokens == 0:
		cut = n
		if last := msgs[n-1]; last.Role == provider.Assistant && len(last.ToolCalls) > 0 {
			cut = n - 1 // its results are not there
		}
		return finish(msgs, cut)
	case s == n:
		s = n - 1 // the newest message stays even when larger than keepTokens
	}
	lo := max(s, 1)
	for _, role := range []provider.Role{provider.User, provider.Assistant} {
		for i := lo; i < n; i++ {
			if msgs[i].Role == role {
				return finish(msgs, i)
			}
		}
	}
	// Only results are left in range: keep their call with them.
	i := lo - 1
	for i > 0 && msgs[i].Role == provider.ToolRole {
		i--
	}
	return finish(msgs, i)
}

// finish accepts cut when something other than a checkpoint lies before it.
func finish(msgs []provider.Message, cut int) (int, bool) {
	if cut < 1 || (cut == 1 && IsCheckpoint(msgs[0])) {
		return 0, false
	}
	return cut, true
}

// KeepNumber turns a cut of the view into the message number a session
// keeps from: numbers are Session.ViewNumbers(), aligned with the view
// (0 for the checkpoint message, which has none).
func KeepNumber(numbers []int, cut int) (int, bool) {
	switch {
	case cut < 1 || cut > len(numbers):
		return 0, false
	case cut == len(numbers):
		top := 0
		for _, n := range numbers {
			top = max(top, n)
		}
		return top + 1, top > 0
	}
	return numbers[cut], numbers[cut] > 0
}

// ---- levels of loss ----

const (
	cutHead    = 1000 // characters kept at the start of a cut text
	cutTail    = 1000 // and at its end
	removedMsg = "[output removed]"
)

// cutText keeps the first and last 1000 characters of s around a marker
// that says how many were cut, on character boundaries. Text that would not
// get shorter is left as it is.
func cutText(s string) string {
	r := []rune(s)
	if len(r) <= cutHead+cutTail {
		return s
	}
	out := string(r[:cutHead]) + "\n[… " + itoa(len(r)-cutHead-cutTail) + " characters cut …]\n" + string(r[len(r)-cutTail:])
	if len(out) >= len(s) {
		return s
	}
	return out
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// cutInput shortens a tool call's arguments the same way, as the JSON
// object {"_cut": "..."}, so that they stay valid JSON.
func cutInput(args string) string {
	c := cutText(args)
	if c == args {
		return args
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if enc.Encode(map[string]string{"_cut": c}) != nil {
		return args
	}
	out := strings.TrimSpace(b.String())
	if len(out) >= len(args) {
		return args
	}
	return out
}

// exchange is a user message and what follows until the next user message;
// a part before the first user message is one of its own.
type exchange struct {
	msgs []provider.Message
	cost int
}

func (e *exchange) hasCheckpoint() bool { return len(e.msgs) > 0 && IsCheckpoint(e.msgs[0]) }

func (e *exchange) hasUser() bool {
	return len(e.msgs) > 0 && e.msgs[0].Role == provider.User
}

func (e *exchange) recost() {
	e.cost = 0
	for _, m := range e.msgs {
		e.cost += msgCost(m)
	}
}

func exchanges(msgs []provider.Message) []*exchange {
	var out []*exchange
	for _, m := range msgs {
		if m.Role == provider.User || len(out) == 0 {
			out = append(out, &exchange{})
		}
		e := out[len(out)-1]
		e.msgs = append(e.msgs, m)
	}
	for _, e := range out {
		e.recost()
	}
	return out
}

// fit returns msgs made small enough that fixed (what else the request
// holds) and they come to at most budget tokens; budget 0 is no limit.
// Loss comes in levels, each applied to the exchanges from the oldest on and
// one exchange at a time, stopping as soon as it fits, so the newest loses
// least:
//
//  1. tool outputs cut to 1000 + 1000 characters
//  2. outputs removed, tool inputs cut
//  3. the groups of a call and its results, oldest first, one at a time;
//     with all of them gone, the user text only (cut to 2000). The newest
//     exchange keeps its newest group
//  4. omitted, except the newest exchange
//  5. the checkpoint cut like user text
//
// A checkpoint message is not touched before level 5. ErrTooLarge when even
// that leaves too much. The messages given are not changed.
func fit(msgs []provider.Message, fixed, budget int) ([]provider.Message, error) {
	ex := exchanges(msgs)
	total := fixed
	for _, e := range ex {
		total += e.cost
	}
	if budget <= 0 || total <= budget {
		return msgs, nil
	}
	last := len(ex) - 1
	// step books a change of size delta and says whether the request fits.
	step := func(delta int) bool {
		total += delta
		return total <= budget
	}
	whole := func(f func(i int, e *exchange)) func(int, *exchange) bool {
		return func(i int, e *exchange) bool {
			before := e.cost
			f(i, e)
			e.recost()
			return step(e.cost - before)
		}
	}
	levels := []func(i int, e *exchange) bool{
		whole(func(_ int, e *exchange) { // 1
			e.msgs = edit(e.msgs, func(m *provider.Message) {
				if m.Role == provider.ToolRole {
					m.Content = cutText(m.Content)
				}
			})
		}),
		whole(func(_ int, e *exchange) { // 2
			e.msgs = edit(e.msgs, func(m *provider.Message) {
				if m.Role == provider.ToolRole && len(m.Content) > len(removedMsg) {
					m.Content = removedMsg
				}
				if len(m.ToolCalls) > 0 {
					m.ToolCalls = append([]provider.ToolCall(nil), m.ToolCalls...)
					for k := range m.ToolCalls {
						m.ToolCalls[k].Args = cutInput(m.ToolCalls[k].Args)
					}
				}
			})
		}),
		func(i int, e *exchange) bool { // 3: group by group
			head, groups := e.split()
			drop := len(groups)
			if i == last && drop > 0 {
				drop-- // the newest group of the newest exchange stays
			}
			for k := 0; k < drop; k++ {
				gone := groupCost(groups[k])
				groups[k] = nil
				if step(-gone) {
					e.msgs = join(head, groups)
					e.recost()
					return true
				}
			}
			e.msgs = join(head, groups)
			e.recost()
			if len(head) == 1 && !e.hasCheckpoint() {
				return whole(func(_ int, e *exchange) { e.msgs[0].Content = cutText(e.msgs[0].Content) })(i, e)
			}
			return false
		},
		whole(func(i int, e *exchange) { // 4
			if i != last && !e.hasCheckpoint() {
				e.msgs = nil
			}
		}),
		whole(func(_ int, e *exchange) { // 5
			if e.hasCheckpoint() {
				m := e.msgs[0]
				m.Content = cutText(m.Content)
				e.msgs = append([]provider.Message{m}, e.msgs[1:]...)
			}
		}),
	}
	for _, level := range levels {
		for i, e := range ex {
			if level(i, e) {
				return flatten(ex), nil
			}
		}
	}
	return nil, ErrTooLarge
}

// split parts an exchange into its first message, when it is a user or
// checkpoint message, and the groups after it: an assistant message with
// the results of its calls, or one without calls.
func (e *exchange) split() (head []provider.Message, groups [][]provider.Message) {
	rest := e.msgs
	if e.hasUser() {
		head, rest = rest[:1:1], rest[1:]
	}
	for _, m := range rest {
		if m.Role == provider.ToolRole && len(groups) > 0 {
			groups[len(groups)-1] = append(groups[len(groups)-1], m)
			continue
		}
		groups = append(groups, []provider.Message{m})
	}
	return head, groups
}

func groupCost(g []provider.Message) int {
	n := 0
	for _, m := range g {
		n += msgCost(m)
	}
	return n
}

func join(head []provider.Message, groups [][]provider.Message) []provider.Message {
	out := append([]provider.Message(nil), head...)
	for _, g := range groups {
		out = append(out, g...)
	}
	return out
}

// edit applies f to a copy of each message.
func edit(msgs []provider.Message, f func(*provider.Message)) []provider.Message {
	out := make([]provider.Message, len(msgs))
	for i, m := range msgs {
		f(&m)
		out[i] = m
	}
	return out
}

func flatten(ex []*exchange) []provider.Message {
	var out []provider.Message
	for _, e := range ex {
		out = append(out, e.msgs...)
	}
	return out
}

// StallNote is the user message the harness adds when the stall check found
// that a turn ended too early: the reason (one line), then the instruction.
func StallNote(reason string) string {
	return Wrap(TagStall, escapeHarness(oneLine(reason))+"\nContinue with the work.")
}

// StallReason is the reason inside a StallNote text.
func StallReason(content string) (string, bool) {
	rest, ok := strings.CutPrefix(content, "<"+TagStall+">\n")
	if !ok {
		return "", false
	}
	line, _, _ := strings.Cut(rest, "\n")
	return line, true
}

// harnessTagRe matches any harness tag, so that text written by a model
// cannot close or forge one.
var harnessTagRe = regexp.MustCompile(TagPattern(HarnessTags))

// escapeHarness turns the "<" of every harness tag in s into "&lt;", so text
// from outside cannot close or forge harness framing. Other text is unchanged.
func escapeHarness(s string) string {
	return harnessTagRe.ReplaceAllStringFunc(s, func(tag string) string { return "&lt;" + tag[1:] })
}

// oneLine is s without line breaks, so that it stays one line of a note.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
