package session

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func um(s string) provider.Message { return provider.Message{Role: provider.User, Content: s} }
func am(s string) provider.Message { return provider.Message{Role: provider.Assistant, Content: s} }
func call(id string) provider.ToolCall {
	return provider.ToolCall{ID: id, Name: "read", Args: "{}"}
}
func acall(ids ...string) provider.Message {
	m := provider.Message{Role: provider.Assistant}
	for _, id := range ids {
		m.ToolCalls = append(m.ToolCalls, call(id))
	}
	return m
}
func res(id string) provider.Message {
	return provider.Message{Role: provider.ToolRole, ToolCallID: id, Content: "r-" + id}
}
func report(s string) provider.Message {
	return um(`<background-result agent="x" id="i">` + s + `</background-result>`)
}

func newSess(t *testing.T) (Store, *Session) {
	t.Helper()
	st := Store{Root: t.TempDir()}
	x, err := st.New("/p", "m")
	if err != nil {
		t.Fatal(err)
	}
	return st, x
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// turn begins a step and appends a user message and an answer.
func turn(t *testing.T, x *Session, text string) int {
	t.Helper()
	n, err := x.BeginStep(text, "")
	must(t, err)
	must(t, x.AppendStep(um(text), n))
	must(t, x.AppendStep(am("re "+text), n))
	return n
}

func contents(ms []provider.Message) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Content)
	}
	return out
}

func eq(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

func rawFile(t *testing.T, st Store, id string, lines ...string) {
	t.Helper()
	meta := fmt.Sprintf(`{"meta":{"id":%q,"title":"","dir":"/p","model":"m","created":"2026-01-01T00:00:00Z","updated":"2026-01-01T00:00:00Z"}}`, id)
	all := append([]string{meta}, lines...)
	must(t, os.WriteFile(st.file(id), []byte(strings.Join(all, "\n")+"\n"), 0o644))
}

func TestOldFileSteps(t *testing.T) {
	st := Store{Root: t.TempDir()}
	rawFile(t, st, "old",
		`{"msg":{"role":"user","content":"one"}}`,
		`{"msg":{"role":"assistant","content":"a1"}}`,
		`{"msg":{"role":"user","content":"<background-result agent=\"x\" id=\"i\">r</background-result>"}}`,
		`{"msg":{"role":"user","content":"two"}}`,
		`{"msg":{"role":"assistant","content":"a2"}}`,
	)
	before, _ := os.ReadFile(st.file("old"))
	x, err := st.Open("old")
	must(t, err)
	after, _ := os.ReadFile(st.file("old"))
	if !bytes.Equal(before, after) {
		t.Fatal("open rewrote the file")
	}
	steps := x.Steps()
	if len(steps) != 2 || steps[0].N != 1 || steps[0].Text != "one" || steps[1].N != 2 || steps[1].Text != "two" {
		t.Fatalf("steps %+v", steps)
	}
	h := x.History()
	if len(h) != 5 || h[0].N != 1 || h[4].N != 5 || h[2].Step != 1 || h[3].Step != 2 {
		t.Fatalf("history %+v", h)
	}
	must(t, x.Undo(Undone{From: 2}))
	eq(t, "view", contents(x.Messages), []string{"one", "a1", h[2].Message.Content})
	n, err := x.BeginStep("x", "")
	if err == nil {
		t.Fatalf("BeginStep after undo = %d, want error", n)
	}
	must(t, x.Commit())
	n, err = x.BeginStep("three", "")
	if err != nil || n != 3 {
		t.Fatalf("BeginStep = %d, %v; want 3 (never reused)", n, err)
	}
}

func TestUndoHidesByStep(t *testing.T) {
	_, x := newSess(t)
	s1 := turn(t, x, "one")
	s2 := turn(t, x, "two")
	// A report of step 1's sub-agent arrives during step 2's time.
	must(t, x.AppendStep(report("late"), s1))
	must(t, x.AppendStep(am("after"), s2))
	must(t, x.Undo(Undone{From: s2}))
	eq(t, "view", contents(x.Messages), []string{"one", "re one", report("late").Content})
	if got := x.Steps(); len(got) != 1 || got[0].N != s1 {
		t.Fatalf("steps %+v", got)
	}
	if !x.UndoPending() {
		t.Fatal("undo pending expected")
	}
	must(t, x.FinishUndo())
	if x.UndoPending() {
		t.Fatal("finished")
	}
}

func TestUndoTwiceRedoTwice(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	turn(t, x, "three")
	all := contents(x.Messages)
	must(t, x.Undo(Undone{From: 3, Saved: "t3"}))
	must(t, x.Undo(Undone{From: 2, Saved: "t2", Files: []string{"a"}}))
	eq(t, "view", contents(x.Messages), []string{"one", "re one"})
	u, ok, err := x.Redo()
	if err != nil || !ok || u.From != 2 || u.Saved != "t2" || len(u.Files) != 1 {
		t.Fatalf("redo %+v %v %v", u, ok, err)
	}
	eq(t, "view", contents(x.Messages), []string{"one", "re one", "two", "re two"})
	u, ok, _ = x.Redo()
	if !ok || u.From != 3 || u.Saved != "t3" {
		t.Fatalf("redo2 %+v %v", u, ok)
	}
	eq(t, "view", contents(x.Messages), all)
	if _, ok, _ := x.Redo(); ok {
		t.Fatal("third redo")
	}
	if len(x.Steps()) != 3 {
		t.Fatal("steps")
	}
}

func TestCommitDropsRedo(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Undo(Undone{From: 2}))
	must(t, x.Commit())
	if _, ok, _ := x.Redo(); ok {
		t.Fatal("redo after commit")
	}
	n := turn(t, x, "new")
	if n != 3 {
		t.Fatalf("step %d, want 3", n)
	}
	eq(t, "view", contents(x.Messages), []string{"one", "re one", "new", "re new"})
	y, err := st.Open(x.Meta.ID)
	must(t, err)
	eq(t, "reopened", contents(y.Messages), contents(x.Messages))
	if _, ok, _ := y.Redo(); ok {
		t.Fatal("redo after reopen")
	}
	h := y.History()
	if h[len(h)-1].N != 6 {
		t.Fatalf("numbers reused: %+v", h)
	}
}

func TestBeginStepAfterUndoErrors(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	must(t, x.Undo(Undone{From: 1}))
	if _, err := x.BeginStep("two", ""); err == nil {
		t.Fatal("want error")
	}
	must(t, x.Commit())
	if _, err := x.BeginStep("two", ""); err != nil {
		t.Fatal(err)
	}
}

func TestAppendStepJoinsRunningStep(t *testing.T) {
	_, x := newSess(t)
	s := turn(t, x, "one")
	must(t, x.AppendStep(um("steer"), s))
	turn(t, x, "two")
	must(t, x.Undo(Undone{From: 2}))
	eq(t, "view", contents(x.Messages), []string{"one", "re one", "steer"})
	for _, it := range x.History() {
		if it.Step != 1 {
			t.Fatalf("%+v", it)
		}
	}
}

func TestCompactionView(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	turn(t, x, "three")
	must(t, x.Compact(Compaction{Summary: "SUM", Keep: 5, Before: 100, After: 20, Request: 3, Auto: true, Step: 3}))
	want := "<conversation-checkpoint>\n<summary>\nSUM\n</summary>\n</conversation-checkpoint>"
	eq(t, "view", contents(x.Messages), []string{want, "three", "re three"})
	if x.Messages[0].Role != provider.User {
		t.Fatal("role")
	}
	h := x.History()
	if len(h) != 7 || h[6].Compaction == nil || h[6].Compaction.Summary != "SUM" || h[6].Compaction.Auto != true || h[0].Message.Content != "one" {
		t.Fatalf("history %+v", h)
	}
	// Default step is the current one.
	must(t, x.Compact(Compaction{Summary: "S2", Keep: 6}))
	if c := x.History()[7].Compaction; c.Step != 3 {
		t.Fatalf("step %d", c.Step)
	}
	eq(t, "view2", contents(x.Messages)[1:], []string{"re three"})
}

func TestUndoBeforeCompaction(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Compact(Compaction{Summary: "SUM", Keep: 3, Step: 2}))
	turn(t, x, "three")
	must(t, x.Undo(Undone{From: 2}))
	eq(t, "view", contents(x.Messages), []string{"one", "re one"})
	for _, it := range x.History() {
		if it.Compaction != nil {
			t.Fatal("compaction shown")
		}
	}
	_, ok, _ := x.Redo()
	if !ok {
		t.Fatal("redo")
	}
	if !strings.HasPrefix(x.Messages[0].Content, "<conversation-checkpoint>") || len(x.Messages) != 5 {
		t.Fatalf("%q", contents(x.Messages))
	}
}

func TestUndoAfterCompaction(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Compact(Compaction{Summary: "SUM", Keep: 3, Step: 2}))
	turn(t, x, "three")
	must(t, x.Undo(Undone{From: 3}))
	eq(t, "view", contents(x.Messages)[1:], []string{"two", "re two"})
	if !strings.Contains(x.Messages[0].Content, "SUM") {
		t.Fatal("checkpoint lost")
	}
}

func TestUndoHidesKeptMessages(t *testing.T) {
	// The compaction of step 2 keeps from message 3, which a late report of
	// step 1 ... is below; here Keep points into a hidden message.
	_, x := newSess(t)
	turn(t, x, "one")                                              // 1,2
	turn(t, x, "two")                                              // 3,4
	turn(t, x, "three")                                            // 5,6
	must(t, x.Compact(Compaction{Summary: "S", Keep: 5, Step: 1})) // made "in step 1" but keeps step 3 messages
	must(t, x.Undo(Undone{From: 3}))
	if !strings.Contains(x.Messages[0].Content, "S") || len(x.Messages) != 1 {
		t.Fatal(contents(x.Messages))
	}
}

func TestMarkersSurviveReopen(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Compact(Compaction{Summary: "SUM", Keep: 3, Before: 9, After: 4, Request: 2}))
	turn(t, x, "three")
	must(t, x.AddSnap(Snap{Step: 3, Before: "b", After: "a"}))
	must(t, x.Undo(Undone{From: 3, Saved: "s", Files: []string{"f"}}))
	must(t, x.FinishUndo())
	must(t, x.Undo(Undone{From: 2}))
	_, _, _ = x.Redo()
	check := func(y *Session) {
		t.Helper()
		if !reflect.DeepEqual(y.Messages, x.Messages) || !reflect.DeepEqual(y.History(), x.History()) || !reflect.DeepEqual(y.Steps(), x.Steps()) {
			t.Fatalf("reopen differs:\n%+v\n%+v", y.History(), x.History())
		}
		if y.UndoPending() != x.UndoPending() {
			t.Fatal("pending")
		}
		if s := y.Snaps(); len(s) != 1 || s[0].After != "a" {
			t.Fatalf("snaps %+v", s)
		}
	}
	y, err := st.Open(x.Meta.ID)
	must(t, err)
	check(y)
	if !y.UndoPending() {
		t.Fatal("redo line without finish must be pending")
	}
	must(t, y.FinishUndo())
	must(t, x.FinishUndo())
	y, err = st.Open(x.Meta.ID)
	must(t, err)
	if y.UndoPending() {
		t.Fatal("pending after finish")
	}
	check(y)
	u, ok, _ := y.Redo()
	if !ok || u.From != 3 || u.Saved != "s" {
		t.Fatalf("%+v %v", u, ok)
	}
}

func TestTornMarker(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Undo(Undone{From: 2}))
	p := st.file(x.Meta.ID)
	data, _ := os.ReadFile(p)
	i := bytes.LastIndexByte(data[:len(data)-1], '\n')
	// Cut the undo line in half.
	must(t, os.WriteFile(p, data[:i+1+10], 0o644))
	y, err := st.Open(x.Meta.ID)
	must(t, err)
	eq(t, "view", contents(y.Messages), []string{"one", "re one", "two", "re two"})
	if y.UndoPending() {
		t.Fatal("torn undo is not pending")
	}
	must(t, y.Undo(Undone{From: 2}))
	z, err := st.Open(x.Meta.ID)
	must(t, err)
	eq(t, "view", contents(z.Messages), []string{"one", "re one"})
}

// main's record structs, copied: an older springcode reads a new file.
type oldToolCall struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Args string `json:"args"`
}
type oldMsg struct {
	Role       provider.Role `json:"role"`
	Content    string        `json:"content,omitempty"`
	ToolCalls  []oldToolCall `json:"tool_calls,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
}
type oldMeta struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Dir     string    `json:"dir"`
	Model   string    `json:"model"`
	Parent  string    `json:"parent,omitempty"`
	Created time.Time `json:"created"`
	Updated time.Time `json:"updated"`
}
type oldLine struct {
	Meta *oldMeta `json:"meta,omitempty"`
	Msg  *oldMsg  `json:"msg,omitempty"`
}

func TestOlderReaderSkips(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Compact(Compaction{Summary: "S", Keep: 3}))
	must(t, x.AddSnap(Snap{Step: 2, Before: "a", After: "b"}))
	must(t, x.Undo(Undone{From: 2}))
	_, _, _ = x.Redo()
	must(t, x.FinishUndo())
	must(t, x.Commit())
	data, err := os.ReadFile(st.file(x.Meta.ID))
	must(t, err)
	var msgs []string
	for i, l := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		var ol oldLine
		must(t, json.Unmarshal(l, &ol))
		if i == 0 {
			if ol.Meta == nil || ol.Meta.ID != x.Meta.ID {
				t.Fatal("meta")
			}
			continue
		}
		if ol.Msg != nil {
			msgs = append(msgs, ol.Msg.Content)
		}
	}
	eq(t, "old view", msgs, []string{"one", "re one", "two", "re two"})
}

func TestToolPairsStayTogether(t *testing.T) {
	_, x := newSess(t)
	s := turn(t, x, "one")
	must(t, x.AppendStep(acall("c1", "c2"), s))
	must(t, x.AppendStep(res("c1"), s))
	must(t, x.AppendStep(res("c2"), s))
	must(t, x.AppendStep(am("done"), s))
	// A cut between the call and its results: Keep at the first result.
	must(t, x.Compact(Compaction{Summary: "S", Keep: 5, Step: s}))
	for i, m := range x.Messages {
		if m.Role == provider.ToolRole {
			t.Fatalf("orphan result at %d: %q", i, contents(x.Messages))
		}
	}
	eq(t, "view", contents(x.Messages)[1:], []string{"done"})
	if len(x.History()) != 7 {
		t.Fatalf("history lost a message: %d", len(x.History()))
	}
	// A cut that keeps the whole group keeps it.
	must(t, x.Compact(Compaction{Summary: "S2", Keep: 3, Step: s}))
	assertValid(t, x.Messages)
	eq(t, "view", contents(x.Messages)[1:], []string{"", "r-c1", "r-c2", "done"})
}

func TestIncompleteGroupDropped(t *testing.T) {
	st := Store{Root: t.TempDir()}
	rawFile(t, st, "bad",
		`{"msg":{"role":"user","content":"one"}}`,
		`{"msg":{"role":"assistant","tool_calls":[{"id":"c1","name":"read","args":"{}"}]}}`,
		`{"msg":{"role":"user","content":"two"}}`,
		`{"compact":{"summary":"S","keep":1,"step":2}}`,
	)
	x, err := st.Open("bad")
	must(t, err)
	assertValid(t, x.Messages)
	eq(t, "view", contents(x.Messages)[1:], []string{"one", "two"})
}

func assertValid(t *testing.T, ms []provider.Message) {
	t.Helper()
	open := map[string]bool{}
	for i, m := range ms {
		switch {
		case m.Role == provider.Assistant && len(m.ToolCalls) > 0:
			if len(open) != 0 {
				t.Fatalf("call at %d before results of the last: %v", i, contents(ms))
			}
			for _, c := range m.ToolCalls {
				open[c.ID] = true
			}
		case m.Role == provider.ToolRole:
			if !open[m.ToolCallID] {
				t.Fatalf("result without call at %d: %v", i, contents(ms))
			}
			delete(open, m.ToolCallID)
		default:
			if len(open) != 0 {
				t.Fatalf("call without result before %d: %v", i, contents(ms))
			}
		}
	}
	if len(open) != 0 {
		t.Fatalf("call without result at the end: %v", contents(ms))
	}
}

func TestSetTitleKeepsOtherLines(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	p := st.file(x.Meta.ID)
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"future":{"a":1}}` + "\n")
	f.Close()
	must(t, x.AppendStep(am("tail"), 1))
	before, _ := os.ReadFile(p)
	y, err := st.Open(x.Meta.ID)
	must(t, err)
	must(t, y.SetTitle("hello"))
	after, _ := os.ReadFile(p)
	bi := bytes.IndexByte(before, '\n')
	ai := bytes.IndexByte(after, '\n')
	if !bytes.Equal(before[bi:], after[ai:]) {
		t.Fatal("lines changed")
	}
	if !bytes.Contains(after, []byte(`{"future":{"a":1}}`)) {
		t.Fatal("unknown line lost")
	}
	z, _ := st.Open(x.Meta.ID)
	eq(t, "view", contents(z.Messages), []string{"one", "re one", "tail"})
}

func TestChildParentStep(t *testing.T) {
	st, p := newSess(t)
	c, err := st.NewChildOf("/p", "m", p.Meta.ID, "t", 4)
	must(t, err)
	if c.Meta.ParentStep != 4 {
		t.Fatal("not set")
	}
	d, _ := st.Open(c.Meta.ID)
	if d.Meta.ParentStep != 4 || d.Meta.Parent != p.Meta.ID {
		t.Fatalf("%+v", d.Meta)
	}
	raw, _ := os.ReadFile(st.file(c.Meta.ID))
	e, _ := st.NewChild("/p", "m", p.Meta.ID, "t")
	raw2, _ := os.ReadFile(st.file(e.Meta.ID))
	if !bytes.Contains(raw, []byte("parent_step")) || bytes.Contains(raw2, []byte("parent_step")) {
		t.Fatal("omitempty")
	}
}

func TestStepRecordAndAgent(t *testing.T) {
	st, x := newSess(t)
	n, err := x.BeginStep("do it", "@fix")
	must(t, err)
	if x.Step() != n {
		t.Fatal("Step")
	}
	y, _ := st.Open(x.Meta.ID)
	s := y.Steps()
	if len(s) != 1 || s[0].Agent != "@fix" || s[0].Text != "do it" || s[0].Started.IsZero() {
		t.Fatalf("%+v", s)
	}
}

func TestViewCopies(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	v := x.View()
	v[0].Content = "changed"
	if x.Messages[0].Content != "one" {
		t.Fatal("View aliases")
	}
}

// ---- property test ----

type model struct {
	t      *testing.T
	st     Store
	x      *Session
	r      *rand.Rand
	nextID int
	msgs   []mrec // every message ever appended
	hidden map[int]bool
	stack  [][]int
	steps  map[int]bool
}
type mrec struct{ n, step int }

func (m *model) visibleSteps() []int {
	var out []int
	for _, s := range m.x.Steps() {
		out = append(out, s.N)
	}
	return out
}

func (m *model) add(msg provider.Message, step int) {
	must(m.t, m.x.AppendStep(msg, step))
	m.msgs = append(m.msgs, mrec{len(m.msgs) + 1, step})
}

func (m *model) check(where string) {
	m.t.Helper()
	assertValid(m.t, m.x.Messages)
	if !reflect.DeepEqual(m.x.Messages, m.x.View()) {
		m.t.Fatalf("%s: View differs from Messages", where)
	}
	var want []int
	for _, r := range m.msgs {
		if !m.hidden[r.n] {
			want = append(want, r.n)
		}
	}
	var got []int
	for _, it := range m.x.History() {
		if it.Compaction == nil {
			got = append(got, it.N)
		}
	}
	if !reflect.DeepEqual(got, want) {
		m.t.Fatalf("%s: history %v want %v", where, got, want)
	}
}

func (m *model) snapshot() (any, any, any) {
	return append([]provider.Message(nil), m.x.Messages...), m.x.History(), m.x.Steps()
}

func TestPropertyViews(t *testing.T) {
	for seed := int64(1); seed <= 20; seed++ {
		runProperty(t, seed)
	}
}

func runProperty(t *testing.T, seed int64) {
	st := Store{Root: t.TempDir()}
	x, err := st.New("/p", "m")
	must(t, err)
	m := &model{t: t, st: st, x: x, r: rand.New(rand.NewSource(seed)), hidden: map[int]bool{}}
	for i := 0; i < 80; i++ {
		op := m.r.Intn(11)
		where := fmt.Sprintf("seed %d op %d (%d)", seed, i, op)
		vs := m.visibleSteps()
		pending := len(m.stack) > 0
		switch {
		case op <= 1 && !pending: // a typed turn
			n, err := m.x.BeginStep("t", "")
			must(t, err)
			m.add(um("u"), n)
			m.add(am("a"), n)
		case op == 2 && len(vs) > 0: // tool group in the current step
			s := vs[len(vs)-1]
			m.nextID++
			a, b := fmt.Sprint("c", m.nextID), fmt.Sprint("d", m.nextID)
			if m.r.Intn(2) == 0 {
				m.add(acall(a), s)
				m.add(res(a), s)
			} else {
				m.add(acall(a, b), s)
				m.add(res(a), s)
				m.add(res(b), s)
			}
			m.add(am("done"), s)
		case op == 3 && len(vs) > 0: // report of an earlier step
			m.add(report("r"), vs[m.r.Intn(len(vs))])
		case op == 4 && len(m.x.History()) > 0: // compaction at an allowed cut
			var cuts []int
			var prev provider.Message
			for _, it := range m.x.History() {
				if it.Compaction != nil {
					continue
				}
				if it.Message.Role != provider.ToolRole || prev.Role == "" {
					cuts = append(cuts, it.N)
				}
				prev = it.Message
			}
			cuts = append(cuts, len(m.msgs)+1)
			s := 0
			if len(vs) > 0 {
				s = vs[len(vs)-1]
			}
			must(t, m.x.Compact(Compaction{Summary: "S", Keep: cuts[m.r.Intn(len(cuts))], Step: s}))
		case op == 5 && len(vs) > 0: // undo
			from := vs[m.r.Intn(len(vs))]
			var hid []int
			for _, r := range m.msgs {
				if r.step >= from && !m.hidden[r.n] {
					m.hidden[r.n] = true
					hid = append(hid, r.n)
				}
			}
			m.stack = append(m.stack, hid)
			must(t, m.x.Undo(Undone{From: from}))
		case op == 6 && pending: // redo
			_, ok, err := m.x.Redo()
			must(t, err)
			if !ok {
				t.Fatalf("%s: redo refused", where)
			}
			for _, n := range m.stack[len(m.stack)-1] {
				delete(m.hidden, n)
			}
			m.stack = m.stack[:len(m.stack)-1]
		case op == 7 && pending: // commit
			must(t, m.x.Commit())
			m.stack = nil
			if _, ok, _ := m.x.Redo(); ok {
				t.Fatalf("%s: redo after commit", where)
			}
		case op == 8: // reopen
			a, b, c := m.snapshot()
			pend := m.x.UndoPending()
			y, err := st.Open(m.x.Meta.ID)
			must(t, err)
			m.x = y
			a2, b2, c2 := m.snapshot()
			if !reflect.DeepEqual(a, a2) || !reflect.DeepEqual(b, b2) || !reflect.DeepEqual(c, c2) || pend != y.UndoPending() {
				t.Fatalf("%s: reopen differs", where)
			}
		case op == 9 && len(vs) > 0: // undo + redo is identity
			a, b, c := m.snapshot()
			must(t, m.x.Undo(Undone{From: vs[m.r.Intn(len(vs))]}))
			_, ok, _ := m.x.Redo()
			if !ok {
				t.Fatal("redo")
			}
			a2, b2, c2 := m.snapshot()
			if !reflect.DeepEqual(a, a2) || !reflect.DeepEqual(b, b2) || !reflect.DeepEqual(c, c2) {
				t.Fatalf("%s: undo+redo not identity", where)
			}
		case op == 10:
			must(t, m.x.FinishUndo())
		}
		m.check(where)
	}
}

var _ = filepath.Join
