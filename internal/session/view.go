package session

import (
	"errors"
	"strings"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/prompts"
)

// Step is one undo step: a typed message that started a turn, or an
// @agent launch (Agent is "@name"). Step numbers count from 1 and are
// never reused.
type Step struct {
	N       int
	Text    string
	Agent   string
	Started time.Time
}

// Compaction is a summary that stands for the messages before Keep (a
// message number). Step is the step it was made in: undoing that step
// takes the compaction back.
type Compaction struct {
	Summary string
	Keep    int
	Before  int
	After   int
	Request int
	Auto    bool
	Step    int
}

// Undone is what an undo took back: the steps from From on, the tree saved
// before the files were restored, and the files restored.
type Undone struct {
	From  int
	Saved string
	Files []string
}

// Snap is the file snapshots taken around a model step of Step.
type Snap struct {
	Step   int    `json:"step"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// Item is one thing shown in the chat: a message, or a compaction.
type Item struct {
	N          int // message number; 0 for a compaction
	Step       int
	Message    provider.Message
	Compaction *Compaction
}

type stepRec struct {
	N       int       `json:"n"`
	Text    string    `json:"text,omitempty"`
	Agent   string    `json:"agent,omitempty"`
	Started time.Time `json:"started"`
}

type compactRec struct {
	Summary string `json:"summary"`
	Keep    int    `json:"keep"`
	Before  int    `json:"before,omitempty"`
	After   int    `json:"after,omitempty"`
	Request int    `json:"request,omitempty"`
	Auto    bool   `json:"auto,omitempty"`
	Step    int    `json:"step,omitempty"`
}

type undoRec struct {
	From  int      `json:"from"`
	Saved string   `json:"saved,omitempty"`
	Files []string `json:"files,omitempty"`
}

type redoRec struct {
	From int `json:"from"`
}

// ent is a message or a compaction in file order. hid is the id of the undo
// that hid it, 0 while it is visible.
type ent struct {
	n, step int
	msg     provider.Message
	comp    *Compaction
	hid     int
}

type stepEnt struct {
	Step
	hid int
}

type undoEnt struct {
	id int
	u  Undone
}

// state is what the file's lines add up to. Both Open and every write go
// through the same apply methods, so a reopened session equals the live one.
type state struct {
	ents     []*ent
	steps    []*stepEnt
	snaps    []Snap
	lastN    int
	lastStep int
	seenStep bool // a step line exists: steps are no longer inferred
	stack    []undoEnt
	undoSeq  int
	pending  bool // the last undo or redo has no finish line yet
	markers  bool // a compaction or an undo exists: the view needs work
}

// cur is the newest step not undone, 0 if none.
func (s *state) cur() int {
	for i := len(s.steps) - 1; i >= 0; i-- {
		if s.steps[i].hid == 0 {
			return s.steps[i].N
		}
	}
	return 0
}

func isReportOrRequest(m provider.Message) bool {
	return strings.HasPrefix(m.Content, "<background-result") || m.Content == prompts.AgentReport()
}

// hideLate hides what is appended for a step an undo has already taken back.
func (s *state) hideLate(step int) int {
	if step <= 0 {
		return 0
	}
	for i := len(s.stack) - 1; i >= 0; i-- {
		if step >= s.stack[i].u.From {
			return s.stack[i].id
		}
	}
	return 0
}

func (s *state) applyMsg(m provider.Message, n, step int) {
	if n <= 0 {
		n = s.lastN + 1
	}
	s.lastN = max(s.lastN, n)
	if !s.seenStep && step == 0 {
		// An old file: a user message that is not a report or the report
		// request starts a step; the rest joins the latest one.
		if m.Role == provider.User && !isReportOrRequest(m) {
			s.lastStep++
			s.steps = append(s.steps, &stepEnt{Step: Step{N: s.lastStep, Text: m.Content}})
		}
		step = s.cur()
	}
	e := &ent{n: n, step: step, msg: m, hid: s.hideLate(step)}
	s.ents = append(s.ents, e)
	s.markers = s.markers || e.hid != 0
}

func (s *state) applyStep(r stepRec) {
	s.seenStep = true
	s.lastStep = max(s.lastStep, r.N)
	s.steps = append(s.steps, &stepEnt{Step: Step{N: r.N, Text: r.Text, Agent: r.Agent, Started: r.Started}})
}

func (s *state) applyCompact(r compactRec) {
	c := Compaction{r.Summary, r.Keep, r.Before, r.After, r.Request, r.Auto, r.Step}
	s.ents = append(s.ents, &ent{step: c.Step, comp: &c, hid: s.hideLate(c.Step)})
	s.markers = true
}

func (s *state) applyUndo(u Undone) {
	s.undoSeq++
	s.stack = append(s.stack, undoEnt{s.undoSeq, u})
	for _, e := range s.ents {
		if e.hid == 0 && e.step >= u.From {
			e.hid = s.undoSeq
		}
	}
	for _, e := range s.steps {
		if e.hid == 0 && e.N >= u.From {
			e.hid = s.undoSeq
		}
	}
	s.pending = true
	s.markers = true
}

func (s *state) applyRedo() {
	if len(s.stack) == 0 {
		return
	}
	id := s.stack[len(s.stack)-1].id
	s.stack = s.stack[:len(s.stack)-1]
	for _, e := range s.ents {
		if e.hid == id {
			e.hid = 0
		}
	}
	for _, e := range s.steps {
		if e.hid == id {
			e.hid = 0
		}
	}
	s.pending = true
}

// replay applies one line read from the file. Lines of unknown kinds do
// nothing.
func (s *state) replay(l line) {
	switch {
	case l.Msg != nil:
		s.applyMsg(fromRec(*l.Msg), l.Msg.N, l.Msg.Step)
	case l.Step != nil:
		s.applyStep(*l.Step)
	case l.Compact != nil:
		s.applyCompact(*l.Compact)
	case l.Undo != nil:
		s.applyUndo(Undone{From: l.Undo.From, Saved: l.Undo.Saved, Files: l.Undo.Files})
	case l.Redo != nil:
		s.applyRedo()
	case l.Finish != nil:
		s.pending = false
	case l.Commit != nil:
		s.stack = nil
	case l.Snap != nil:
		s.snaps = append(s.snaps, *l.Snap)
	}
}

// view is the model's view: the newest visible compaction as one user
// message, then the visible messages from its Keep on; without one, all
// visible messages. Where markers exist, a tool call without its result and
// a result without its call are dropped: the one place that keeps the view
// valid whatever the markers say.
func (s *state) view() []provider.Message {
	var comp *Compaction
	for _, e := range s.ents {
		if e.hid == 0 && e.comp != nil {
			comp = e.comp
		}
	}
	var out []provider.Message
	keep := 0
	if comp != nil {
		keep = comp.Keep
		out = append(out, provider.Message{Role: provider.User,
			Content: "<conversation-checkpoint>\n<summary>\n" + comp.Summary + "\n</summary>\n</conversation-checkpoint>"})
	}
	for _, e := range s.ents {
		if e.hid == 0 && e.comp == nil && e.n >= keep {
			out = append(out, e.msg)
		}
	}
	if s.markers {
		out = completeGroups(out)
	}
	return out
}

// completeGroups keeps only tool calls whose results all follow them, and
// results that belong to such a call.
func completeGroups(ms []provider.Message) []provider.Message {
	out := make([]provider.Message, 0, len(ms))
	for i := 0; i < len(ms); i++ {
		m := ms[i]
		switch {
		case m.Role == provider.ToolRole:
			// A result with no call before it.
		case m.Role == provider.Assistant && len(m.ToolCalls) > 0:
			j := i + 1
			got := map[string]bool{}
			for j < len(ms) && ms[j].Role == provider.ToolRole {
				got[ms[j].ToolCallID] = true
				j++
			}
			ok := true
			want := map[string]bool{}
			for _, c := range m.ToolCalls {
				want[c.ID] = true
				ok = ok && got[c.ID]
			}
			if ok {
				out = append(out, m)
				for _, r := range ms[i+1 : j] {
					if want[r.ToolCallID] {
						out = append(out, r)
					}
				}
			}
			i = j - 1
		default:
			out = append(out, m)
		}
	}
	if len(out) == len(ms) {
		return ms
	}
	return out
}

// ---- Session methods ----

// appendMsgLocked writes a message line of the given step and applies it.
func (x *Session) appendMsgLocked(m provider.Message, step int) error {
	rec := toRec(m)
	rec.N = x.st.lastN + 1
	rec.Step = step
	if err := x.appendLocked(line{Msg: &rec}); err != nil {
		return err
	}
	before := x.st.markers
	x.st.applyMsg(m, rec.N, step)
	if !x.st.markers && !before {
		x.Messages = append(x.Messages, m)
	} else {
		x.Messages = x.st.view()
	}
	x.Meta.Updated = time.Now()
	return nil
}

// AppendStep is Append for a message of the given step: a sub-agent's
// report of the step that launched it, or a message steered into a running
// turn.
func (x *Session) AppendStep(m provider.Message, step int) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.appendMsgLocked(m, step)
}

// BeginStep starts a step. It fails while undone steps wait for a Commit:
// the caller commits first.
func (x *Session) BeginStep(text, agent string) (int, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.st.stack) > 0 {
		return 0, errors.New("session: undone steps are pending; commit first")
	}
	r := stepRec{N: x.st.lastStep + 1, Text: text, Agent: agent, Started: time.Now().UTC().Round(0)}
	if err := x.appendLocked(line{Step: &r}); err != nil {
		return 0, err
	}
	x.st.applyStep(r)
	x.Meta.Updated = time.Now()
	return r.N, nil
}

// Step is the newest step not undone; 0 when there is none.
func (x *Session) Step() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.st.cur()
}

// Compact records a compaction. A zero c.Step means the current step.
func (x *Session) Compact(c Compaction) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if c.Keep < 1 {
		return errors.New("session: compaction keeps from message 1 at least")
	}
	if c.Step == 0 {
		c.Step = x.st.cur()
	}
	r := compactRec{c.Summary, c.Keep, c.Before, c.After, c.Request, c.Auto, c.Step}
	if err := x.appendLocked(line{Compact: &r}); err != nil {
		return err
	}
	x.st.applyCompact(r)
	x.Messages = x.st.view()
	x.Meta.Updated = time.Now()
	return nil
}

// Undo hides every message, compaction and step of step u.From or later
// that is not hidden yet. Undos stack; Redo takes the latest back.
func (x *Session) Undo(u Undone) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if u.From < 1 {
		return errors.New("session: undo from step 1 at least")
	}
	if err := x.appendLocked(line{Undo: &undoRec{u.From, u.Saved, u.Files}}); err != nil {
		return err
	}
	x.st.applyUndo(u)
	x.Messages = x.st.view()
	x.Meta.Updated = time.Now()
	return nil
}

// Redo brings back what the latest undo that is not redone took away. It
// reports false when there is none.
func (x *Session) Redo() (Undone, bool, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.st.stack) == 0 {
		return Undone{}, false, nil
	}
	u := x.st.stack[len(x.st.stack)-1].u
	if err := x.appendLocked(line{Redo: &redoRec{From: u.From}}); err != nil {
		return Undone{}, false, err
	}
	x.st.applyRedo()
	x.Messages = x.st.view()
	x.Meta.Updated = time.Now()
	return u, true, nil
}

// FinishUndo records that the files of an undo or redo are restored.
func (x *Session) FinishUndo() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.st.pending {
		return nil
	}
	if err := x.appendLocked(line{Finish: &struct{}{}}); err != nil {
		return err
	}
	x.st.pending = false
	return nil
}

// UndoPending reports an undo or redo whose finish line is missing.
func (x *Session) UndoPending() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.st.pending
}

// Commit makes pending undos final: what they hid stays hidden and Redo
// has nothing to bring back.
func (x *Session) Commit() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.st.stack) == 0 {
		return nil
	}
	if err := x.appendLocked(line{Commit: &struct{}{}}); err != nil {
		return err
	}
	x.st.stack = nil
	return nil
}

// AddSnap records the file snapshots of a model step.
func (x *Session) AddSnap(s Snap) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if err := x.appendLocked(line{Snap: &s}); err != nil {
		return err
	}
	x.st.snaps = append(x.st.snaps, s)
	return nil
}

// Snaps returns every snapshot record, in file order.
func (x *Session) Snaps() []Snap {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]Snap(nil), x.st.snaps...)
}

// Steps returns the steps not undone.
func (x *Session) Steps() []Step {
	x.mu.Lock()
	defer x.mu.Unlock()
	var out []Step
	for _, e := range x.st.steps {
		if e.hid == 0 {
			out = append(out, e.Step)
		}
	}
	return out
}

// History returns everything shown in the chat, in file order: the
// messages and compactions not undone. Compacted messages are still in it.
func (x *Session) History() []Item {
	x.mu.Lock()
	defer x.mu.Unlock()
	var out []Item
	for _, e := range x.st.ents {
		if e.hid != 0 {
			continue
		}
		it := Item{N: e.n, Step: e.step, Message: e.msg}
		if e.comp != nil {
			c := *e.comp
			it.Compaction = &c
		}
		out = append(out, it)
	}
	return out
}

// View returns a copy of the model's view (Messages), safe to read while a
// turn writes.
func (x *Session) View() []provider.Message {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]provider.Message(nil), x.Messages...)
}
