package session

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/compact"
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
	// Estimated says Before was an estimate, not the server's count (After
	// always is one).
	Estimated bool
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
	// Seq and At say when Before was taken: the tracker's Take counter and
	// Unix nanoseconds (0: an old record). Overlapping pairs of a step are
	// told apart by them; the oldest Before of a file wins.
	Seq int64 `json:"seq,omitempty"`
	At  int64 `json:"at,omitempty"`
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
	Est     bool   `json:"est,omitempty"`
}

type undoRec struct {
	From  int      `json:"from"`
	Saved string   `json:"saved,omitempty"`
	Files []string `json:"files,omitempty"`
}

type redoRec struct {
	From int `json:"from"`
}

// ent is a message or a compaction in file order. Whether it is hidden
// depends only on its step: undoing a step hides everything of that step,
// whenever it was written.
type ent struct {
	n, step int
	msg     provider.Message
	comp    *Compaction
}

type stepEnt struct{ Step }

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
	todos    []todoRec // every list written, in file order
	lastN    int
	lastStep int // the highest step number any line mentions
	seenStep bool
	hidStep  map[int]int // step -> id of the undo that hid it
	stack    []undoEnt
	undoSeq  int
	pendKind string // "undo" or "redo" until its finish (or a commit)
	pendU    Undone
	markers  bool // a compaction or an undo exists: the view needs work
}

func (s *state) hidden(step int) bool { return step > 0 && s.hidStep[step] != 0 }

// cur is the newest step not undone, 0 if none.
func (s *state) cur() int {
	for i := len(s.steps) - 1; i >= 0; i-- {
		if !s.hidden(s.steps[i].N) {
			return s.steps[i].N
		}
	}
	return 0
}

// legacyAgentReport is the request the agent loop appended when its steps
// ran out, as old versions wrote it. It is frozen here: old files must keep
// their steps even if the prompt changes.
const legacyAgentReport = "You have used all your steps. Stop calling tools and write your final report now: what you did, what you found, what is left."

func isReportOrRequest(m provider.Message) bool {
	return strings.HasPrefix(m.Content, "<background-result") || strings.HasPrefix(m.Content, "<"+compact.TagStall+">") || m.Content == legacyAgentReport || m.Content == prompts.AgentReport()
}

func (s *state) applyMsg(m provider.Message, n, step int) {
	infer := n <= 0 && step == 0 // a line of a version without steps
	n = max(n, s.lastN+1)
	s.lastN = n
	if infer {
		// A user message that is not a report or the report request starts
		// a step; the rest joins the newest one.
		if m.Role == provider.User && !isReportOrRequest(m) {
			s.applyStep(stepRec{N: s.lastStep + 1, Text: m.Content})
		}
		step = s.cur()
	}
	s.lastStep = max(s.lastStep, step)
	s.ents = append(s.ents, &ent{n: n, step: step, msg: m})
}

// applyStep: a step begins only when nothing is undone, so a step line
// makes pending undos final.
func (s *state) applyStep(r stepRec) {
	s.seenStep = true
	s.lastStep = max(s.lastStep, r.N)
	s.steps = append(s.steps, &stepEnt{Step{N: r.N, Text: r.Text, Agent: r.Agent, Started: r.Started}})
	s.stack = nil
}

func (s *state) applyCompact(r compactRec) {
	c := Compaction{r.Summary, r.Keep, r.Before, r.After, r.Request, r.Auto, r.Step, r.Est}
	s.lastStep = max(s.lastStep, c.Step)
	s.ents = append(s.ents, &ent{step: c.Step, comp: &c})
	s.markers = true
}

func (s *state) applyUndo(u Undone) {
	s.undoSeq++
	s.stack = append(s.stack, undoEnt{s.undoSeq, u})
	if s.hidStep == nil {
		s.hidStep = map[int]int{}
	}
	for n := max(u.From, 1); n <= s.lastStep; n++ {
		if s.hidStep[n] == 0 {
			s.hidStep[n] = s.undoSeq
		}
	}
	s.pendKind, s.pendU = "undo", u
	s.markers = true
}

func (s *state) applyRedo() {
	if len(s.stack) == 0 {
		return
	}
	top := s.stack[len(s.stack)-1]
	s.stack = s.stack[:len(s.stack)-1]
	for n, id := range s.hidStep {
		if id == top.id {
			delete(s.hidStep, n)
		}
	}
	s.pendKind, s.pendU = "redo", top.u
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
		s.pendKind = ""
	case l.Commit != nil:
		s.stack = nil
		s.pendKind = ""
	case l.Todo != nil:
		s.todos = append(s.todos, *l.Todo)
	case l.Snap != nil:
		s.snaps = append(s.snaps, *l.Snap)
		s.lastStep = max(s.lastStep, l.Snap.Step)
	}
}

// view is the model's view: the newest visible compaction as one user
// message, then the visible messages from its Keep on; without one, all
// visible messages. Where markers exist, a tool call without its result and
// a result without its call are dropped: the one place that keeps the view
// valid whatever the markers say.
func (s *state) view() []provider.Message {
	out, _ := s.numbered()
	return out
}

// numbered is view with the number of each message (0 for the checkpoint
// message, which has none).
func (s *state) numbered() ([]provider.Message, []int) {
	var comp *Compaction
	for _, e := range s.ents {
		if e.comp != nil && !s.hidden(e.step) {
			comp = e.comp
		}
	}
	var out []provider.Message
	var nums []int
	keep := 0
	if comp != nil {
		keep = comp.Keep
		out = append(out, provider.Message{Role: provider.User, Checkpoint: true,
			Content: compact.Checkpoint(comp.Summary)})
		nums = append(nums, 0)
	}
	for _, e := range s.ents {
		if e.comp == nil && !s.hidden(e.step) && e.n >= keep {
			out = append(out, e.msg)
			nums = append(nums, e.n)
		}
	}
	if s.markers {
		out, nums = completeGroups(out, nums)
	}
	return out, nums
}

// completeGroups keeps only tool calls whose results all follow them, and
// results that belong to such a call. nums, one per message, is filtered
// alike.
func completeGroups(ms []provider.Message, nums []int) ([]provider.Message, []int) {
	out := make([]provider.Message, 0, len(ms))
	outN := make([]int, 0, len(ms))
	keep := func(i int) {
		out = append(out, ms[i])
		outN = append(outN, nums[i])
	}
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
				keep(i)
				for k := i + 1; k < j; k++ {
					if want[ms[k].ToolCallID] {
						keep(k)
					}
				}
			}
			i = j - 1
		default:
			keep(i)
		}
	}
	if len(out) == len(ms) {
		return ms, nums
	}
	return out, outN
}

// ---- Session methods ----

// appendMsgLocked writes a message line of the given step and applies it.
func (x *Session) appendMsgLocked(m provider.Message, step int) error {
	rec := toRec(m)
	refs, err := x.storeImages(m.Images)
	if err != nil {
		return err
	}
	rec.ImageRefs = refs
	rec.N = x.st.lastN + 1
	rec.Step = step
	if err := x.appendLocked(line{Msg: &rec}); err != nil {
		return err
	}
	x.st.applyMsg(m, rec.N, step)
	if !x.st.markers {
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
	lock, err := x.startMutationWithin(5 * time.Second)
	if err != nil {
		return err
	}
	defer lock.Close()
	return x.appendMsgLocked(m, step)
}

// BeginStep starts a step. It fails while undone steps wait for a Commit:
// the caller commits first.
func (x *Session) BeginStep(text, agent string) (int, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	lock, err := x.startMutation()
	if err != nil {
		return 0, err
	}
	defer lock.Close()
	return x.beginLocked(text, agent)
}

// NextStep is the number the next BeginStep will get.
func (x *Session) NextStep() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.st.lastStep + 1
}

func (x *Session) beginLocked(text, agent string) (int, error) {
	if x.st.pendKind != "" {
		return 0, errors.New("session: restoration is unfinished; finish recovery before starting a step")
	}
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
	lock, err := x.startMutation()
	if err != nil {
		return err
	}
	defer lock.Close()
	if c.Keep < 1 {
		return errors.New("session: compaction keeps from message 1 at least")
	}
	if c.Step == 0 {
		c.Step = x.st.cur()
	}
	// The summary stands for the messages before Keep: undoing any of their
	// steps takes it back too.
	for _, e := range x.st.ents {
		if e.comp == nil && e.n < c.Keep && !x.st.hidden(e.step) {
			c.Step = max(c.Step, e.step)
		}
	}
	r := compactRec{c.Summary, c.Keep, c.Before, c.After, c.Request, c.Auto, c.Step, c.Estimated}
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
	return x.undo(u, nil, false)
}

// UndoLatest validates a one-step file plan against the refreshed journal.
func (x *Session) UndoLatest(u Undone, plan []Snap) error {
	return x.undo(u, plan, true)
}

func (x *Session) undo(u Undone, plan []Snap, latest bool) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	lock, err := x.startMutation()
	if err != nil {
		return err
	}
	defer lock.Close()
	if latest && (u.From != x.st.cur() || x.st.pendKind != "" || !slices.Equal(plan, x.st.snaps)) {
		return errors.New("session: undo plan changed; retry undo")
	}
	if u.From < 1 || u.From > x.st.cur() {
		return errors.New("session: nothing to undo from that step")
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
	lock, err := x.startMutation()
	if err != nil {
		return Undone{}, false, err
	}
	defer lock.Close()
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

// PeekRedo is what Redo would bring back, without doing it; false when
// there is nothing to redo.
func (x *Session) PeekRedo() (Undone, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if len(x.st.stack) == 0 {
		return Undone{}, false
	}
	u := x.st.stack[len(x.st.stack)-1].u
	u.Files = append([]string(nil), u.Files...)
	return u, true
}

// FinishUndo records that the files of an undo or redo are restored.
func (x *Session) FinishUndo() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	lock, err := x.startMutation()
	if err != nil {
		return err
	}
	defer lock.Close()
	if x.st.pendKind == "" {
		return nil
	}
	if err := x.appendLocked(line{Finish: &struct{}{}}); err != nil {
		return err
	}
	x.st.pendKind = ""
	return nil
}

// UndoPending reports an undo or redo whose finish line is missing.
func (x *Session) UndoPending() bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.st.pendKind != ""
}

// PendingOp is the undo or redo ("undo" or "redo") whose files are not
// restored yet, with the Undone it was made from.
func (x *Session) PendingOp() (string, Undone, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.st.pendKind, x.st.pendU, x.st.pendKind != ""
}

// StepVisible reports whether step has not been undone (step 0, which
// belongs to no step, always is).
func (x *Session) StepVisible(step int) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return !x.st.hidden(step)
}

// Commit makes pending undos final: what they hid stays hidden and Redo
// has nothing to bring back.
func (x *Session) Commit() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	lock, err := x.startMutation()
	if err != nil {
		return err
	}
	defer lock.Close()
	if x.st.pendKind != "" {
		return errors.New("session: restoration is unfinished; finish recovery before committing")
	}
	if len(x.st.stack) == 0 && x.st.pendKind == "" {
		return nil
	}
	if err := x.appendLocked(line{Commit: &struct{}{}}); err != nil {
		return err
	}
	x.st.stack = nil
	x.st.pendKind = ""
	return nil
}

// AddSnap records the file snapshots of a model step.
func (x *Session) AddSnap(s Snap) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	lock, err := x.startMutation()
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := x.appendLocked(line{Snap: &s}); err != nil {
		return err
	}
	x.st.snaps = append(x.st.snaps, s)
	x.st.lastStep = max(x.st.lastStep, s.Step)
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
		if !x.st.hidden(e.N) {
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
		if x.st.hidden(e.step) {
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

// ViewNumbers returns the number of each message of the view, aligned with
// View: 0 for the checkpoint message of a compaction, which has none. A
// compaction keeps the messages from a number on (Compaction.Keep). Calls
// made while a turn writes can disagree with View; use them when it is idle.
func (x *Session) ViewNumbers() []int {
	x.mu.Lock()
	defer x.mu.Unlock()
	_, nums := x.st.numbered()
	return nums
}

// ViewWithNumbers is View and ViewNumbers read together under one lock, so
// the two always agree.
func (x *Session) ViewWithNumbers() ([]provider.Message, []int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	_, nums := x.st.numbered()
	return append([]provider.Message(nil), x.Messages...), nums
}
