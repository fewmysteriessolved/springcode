package session

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/prompts"
)

func reopen(t *testing.T, st Store, x *Session) *Session {
	t.Helper()
	y, err := st.Open(x.Meta.ID)
	must(t, err)
	return y
}

func TestLateReportAfterCommitStaysHidden(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Undo(Undone{From: 2}))
	must(t, x.FinishUndo())
	must(t, x.Commit())
	turn(t, x, "three")
	must(t, x.AppendStep(report("cancelled"), 2))
	eq(t, "view", contents(x.Messages), []string{"one", "re one", "three", "re three"})
	eq(t, "reopened", contents(reopen(t, st, x).Messages), contents(x.Messages))
}

func TestLateReportWithStackedUndos(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	turn(t, x, "three")
	must(t, x.Undo(Undone{From: 3}))
	must(t, x.Undo(Undone{From: 2}))
	must(t, x.AppendStep(report("late3"), 3))
	eq(t, "view", contents(x.Messages), []string{"one", "re one"})
	_, _, _ = x.Redo()
	eq(t, "after one redo", contents(x.Messages), []string{"one", "re one", "two", "re two"})
	if !reflect.DeepEqual(contents(reopen(t, st, x).Messages), contents(x.Messages)) {
		t.Fatal("reopen differs")
	}
	_, _, _ = x.Redo()
	if got := contents(x.Messages); len(got) != 7 || !strings.Contains(got[6], "late3") {
		t.Fatalf("redo must bring the late report back: %q", got)
	}
}

func TestStepVisible(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Undo(Undone{From: 2}))
	if !x.StepVisible(1) || x.StepVisible(2) || !x.StepVisible(0) {
		t.Fatal("StepVisible")
	}
}

func TestStaleHandleRequiresCommit(t *testing.T) {
	st, a := newSess(t)
	turn(t, a, "one")
	turn(t, a, "two")
	b := reopen(t, st, a)
	must(t, b.Undo(Undone{From: 2}))
	must(t, b.FinishUndo())
	if _, err := a.BeginStep("three", ""); err == nil {
		t.Fatal("stale handle ignored pending undo")
	}
	must(t, a.Commit())
	turn(t, a, "three")
	turn(t, a, "four")
	c := reopen(t, st, a)
	got := contents(c.Messages)
	if len(got) != 6 || got[4] != "four" {
		t.Fatalf("later turns of the other process hidden on reopen: %q", got)
	}
	if _, ok, _ := c.Redo(); ok {
		t.Fatal("a step line makes the undo final")
	}
}

func TestFailedWriteRollsBack(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	before, _ := os.ReadFile(st.file(x.Meta.ID))
	writeFile = func(f *os.File, b []byte) (int, error) {
		n, _ := f.Write(b[:len(b)/2])
		return n, errors.New("disk full")
	}
	defer func() { writeFile = func(f *os.File, b []byte) (int, error) { return f.Write(b) } }()
	if err := x.AppendStep(am("x"), 1); err == nil {
		t.Fatal("want error")
	}
	if _, err := x.BeginStep("y", ""); err == nil {
		t.Fatal("want error")
	}
	if err := x.Compact(Compaction{Summary: "s", Keep: 1}); err == nil {
		t.Fatal("want error")
	}
	after, _ := os.ReadFile(st.file(x.Meta.ID))
	if !bytes.Equal(before, after) {
		t.Fatalf("file changed: %q", after[len(before):])
	}
	eq(t, "view", contents(x.Messages), []string{"one", "re one"})
	writeFile = func(f *os.File, b []byte) (int, error) { return f.Write(b) }
	must(t, x.AppendStep(am("z"), 1))
	eq(t, "reopened", contents(reopen(t, st, x).Messages), []string{"one", "re one", "z"})
}

func TestAppendAfterTornFragment(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Undo(Undone{From: 2}))
	f, _ := os.OpenFile(st.file(x.Meta.ID), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"fin`)
	f.Close()
	must(t, x.FinishUndo())
	must(t, x.Commit())
	turn(t, x, "three")
	y := reopen(t, st, x)
	if !reflect.DeepEqual(x.Messages, y.Messages) {
		t.Fatalf("live %q reopen %q", contents(x.Messages), contents(y.Messages))
	}
}

func TestLastStepFromEveryLine(t *testing.T) {
	st := Store{Root: t.TempDir()}
	rawFile(t, st, "a",
		`{"step":{"n":1,"text":"one","started":"2026-01-01T00:00:00Z"}}`,
		`{"msg":{"role":"user","content":"one","n":1,"step":1}}`,
		`{"step":{"n":2,"te`+`{"x`, // a corrupt step line
		`{"msg":{"role":"user","content":"two","n":2,"step":2}}`)
	x, err := st.Open("a")
	must(t, err)
	if n, _ := x.BeginStep("z", ""); n != 3 {
		t.Fatalf("new step %d, step 2 has messages", n)
	}
	rawFile(t, st, "b",
		`{"step":{"n":1,"started":"2026-01-01T00:00:00Z"}}`,
		`{"compact":{"summary":"s","keep":1,"step":4}}`)
	y, _ := st.Open("b")
	if n, _ := y.BeginStep("z", ""); n != 5 {
		t.Fatalf("compaction step: new step %d", n)
	}
	rawFile(t, st, "c",
		`{"step":{"n":1,"started":"2026-01-01T00:00:00Z"}}`,
		`{"snap":{"step":6,"before":"a","after":"b"}}`)
	z, _ := st.Open("c")
	if n, _ := z.BeginStep("z", ""); n != 7 {
		t.Fatalf("snap step: new step %d", n)
	}
}

func TestOlderWriterAppendsInferred(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	f, _ := os.OpenFile(st.file(x.Meta.ID), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"msg":{"role":"user","content":"oldthree"}}` + "\n" +
		`{"msg":{"role":"assistant","content":"re oldthree"}}` + "\n" +
		`{"msg":{"role":"user","content":"<background-result agent=\"a\" id=\"b\">r</background-result>"}}` + "\n")
	f.Close()
	y := reopen(t, st, x)
	h := y.History()
	if len(h) != 7 || h[4].Step != 3 || h[5].Step != 3 || h[6].Step != 3 || h[4].N != 5 {
		t.Fatalf("%+v", h)
	}
	if s := y.Steps(); len(s) != 3 || s[2].Text != "oldthree" {
		t.Fatalf("%+v", s)
	}
	must(t, y.Undo(Undone{From: 3}))
	eq(t, "view", contents(y.Messages), []string{"one", "re one", "two", "re two"})
}

func TestPendingOp(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	if _, _, ok := x.PendingOp(); ok {
		t.Fatal("nothing pending")
	}
	must(t, x.Undo(Undone{From: 2, Saved: "S", Files: []string{"f"}}))
	k, u, ok := x.PendingOp()
	if !ok || k != "undo" || u.From != 2 || u.Saved != "S" {
		t.Fatalf("%s %+v %v", k, u, ok)
	}
	y := reopen(t, st, x)
	k, u, ok = y.PendingOp()
	if !ok || k != "undo" || u.Saved != "S" || len(u.Files) != 1 {
		t.Fatalf("after reopen %s %+v %v", k, u, ok)
	}
	must(t, y.FinishUndo())
	if _, _, ok := y.PendingOp(); ok {
		t.Fatal("finished")
	}
	if _, _, err := y.Redo(); err != nil {
		t.Fatal(err)
	}
	k, u, ok = reopen(t, st, y).PendingOp()
	if !ok || k != "redo" || u.From != 2 {
		t.Fatalf("redo not pending after reopen: %s %+v %v", k, u, ok)
	}
}

func TestPendingRedoAndCommit(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Undo(Undone{From: 2, Saved: "S"}))
	must(t, x.FinishUndo())
	_, _, _ = x.Redo()
	for _, y := range []*Session{x, reopen(t, st, x)} {
		k, u, ok := y.PendingOp()
		if !ok || k != "redo" || u.Saved != "S" || u.From != 2 {
			t.Fatalf("%s %+v %v", k, u, ok)
		}
	}
	if e := x.Commit(); e == nil {
		t.Fatal("commit accepted unfinished restoration")
	}
	for _, y := range []*Session{x, reopen(t, st, x)} {
		if _, u, ok := y.PendingOp(); !ok || u.Saved != "S" || u.From != 2 {
			t.Fatal("rejected commit lost recovery state")
		}
	}
	must(t, x.FinishUndo())
	must(t, x.Commit())
	for _, y := range []*Session{x, reopen(t, st, x)} {
		if _, _, ok := y.PendingOp(); ok || y.UndoPending() {
			t.Fatal("commit clears the pending op")
		}
	}
}

func TestCompactStepCoversMessages(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	turn(t, x, "three")
	must(t, x.Compact(Compaction{Summary: "S", Keep: 5, Step: 1})) // covers steps 1 and 2
	var c *Compaction
	for _, it := range x.History() {
		if it.Compaction != nil {
			c = it.Compaction
		}
	}
	if c.Step != 2 {
		t.Fatalf("step %d, want 2", c.Step)
	}
	must(t, x.Undo(Undone{From: 2}))
	for _, it := range x.History() {
		if it.Compaction != nil {
			t.Fatal("a summary of undone messages stays")
		}
	}
}

func TestAgentReportRecognisedInOldFiles(t *testing.T) {
	const legacy = "You have used all your steps. Stop calling tools and write your final report now: what you did, what you found, what is left."
	for _, txt := range []string{legacy, prompts.AgentReport()} {
		st := Store{Root: t.TempDir()}
		rawFile(t, st, "o",
			`{"msg":{"role":"user","content":"one"}}`,
			fmt.Sprintf(`{"msg":{"role":"user","content":%q}}`, txt))
		x, err := st.Open("o")
		must(t, err)
		if len(x.Steps()) != 1 {
			t.Fatalf("the report request started a step: %+v", x.Steps())
		}
	}
}

func TestUndoNothingToUndo(t *testing.T) {
	st, x := newSess(t)
	turn(t, x, "one")
	must(t, x.Undo(Undone{From: 1}))
	before, _ := os.ReadFile(st.file(x.Meta.ID))
	if err := x.Undo(Undone{From: 1}); err == nil {
		t.Fatal("undo above every visible step")
	}
	if err := x.Undo(Undone{From: 5}); err == nil {
		t.Fatal("undo above every visible step")
	}
	after, _ := os.ReadFile(st.file(x.Meta.ID))
	if !bytes.Equal(before, after) {
		t.Fatal("wrote a line")
	}
}

func TestAppendUserAfterUndoInOldFile(t *testing.T) {
	st := Store{Root: t.TempDir()}
	rawFile(t, st, "o", `{"msg":{"role":"user","content":"one"}}`, `{"msg":{"role":"user","content":"two"}}`)
	x, _ := st.Open("o")
	must(t, x.Undo(Undone{From: 2}))
	before, _ := os.ReadFile(st.file("o"))
	if err := x.Append(um("typed")); err == nil {
		t.Fatal("a typed message while undone steps wait must fail like BeginStep")
	}
	after, _ := os.ReadFile(st.file("o"))
	if !bytes.Equal(before, after) || len(x.Messages) != 1 {
		t.Fatal("state changed")
	}
	must(t, x.FinishUndo())
	must(t, x.Commit())
	must(t, x.Append(um("typed")))
	if s := x.Steps(); len(s) != 2 || s[1].N != 3 {
		t.Fatalf("%+v", s)
	}
}

func TestAppendUsesCurrentStep(t *testing.T) {
	_, x := newSess(t)
	turn(t, x, "one")
	turn(t, x, "two")
	must(t, x.Append(am("extra")))
	h := x.History()
	if h[len(h)-1].Step != 2 {
		t.Fatalf("%+v", h[len(h)-1])
	}
	must(t, x.Append(um("typed")))
	if s := x.Steps(); len(s) != 3 || s[2].Text != "typed" {
		t.Fatalf("%+v", s)
	}
	must(t, x.Append(report("r")))
	h = x.History()
	if h[len(h)-1].Step != 3 {
		t.Fatalf("a report joins the current step: %+v", h[len(h)-1])
	}
}

func TestMessageNumbersMonotonicAcrossProcesses(t *testing.T) {
	st, a := newSess(t)
	turn(t, a, "one")
	b := reopen(t, st, a)
	must(t, b.AppendStep(am("from b"), 1))
	must(t, a.AppendStep(am("from a"), 1)) // a's counter is stale
	c := reopen(t, st, a)
	seen := map[int]bool{}
	for _, it := range c.History() {
		if seen[it.N] {
			t.Fatalf("number %d twice", it.N)
		}
		seen[it.N] = true
	}
	if len(seen) != 4 {
		t.Fatal(len(seen))
	}
}

// ---- property test against an event-log evOracle ----

type oEnt struct {
	n, step int
	m       provider.Message
	comp    *Compaction
}

type evOracle struct {
	ents     []oEnt
	steps    []Step
	lastStep int
	lastN    int
	hidBy    map[int]int
	undos    []int
	seq      int
	pending  bool
}

func (o *evOracle) hidden(step int) bool { return step > 0 && o.hidBy[step] != 0 }
func (o *evOracle) cur() int {
	for i := len(o.steps) - 1; i >= 0; i-- {
		if !o.hidden(o.steps[i].N) {
			return o.steps[i].N
		}
	}
	return 0
}
func (o *evOracle) undo(from int) {
	o.seq++
	for s := from; s <= o.lastStep; s++ {
		if o.hidBy[s] == 0 {
			o.hidBy[s] = o.seq
		}
	}
	o.undos = append(o.undos, o.seq)
	o.pending = true
}
func (o *evOracle) redo() {
	id := o.undos[len(o.undos)-1]
	o.undos = o.undos[:len(o.undos)-1]
	for s, v := range o.hidBy {
		if v == id {
			delete(o.hidBy, s)
		}
	}
	o.pending = true
}

func naiveComplete(ms []provider.Message) []provider.Message {
	keep := make([]bool, len(ms))
	for i, m := range ms {
		if m.Role != provider.ToolRole && len(m.ToolCalls) == 0 {
			keep[i] = true
			continue
		}
		if len(m.ToolCalls) > 0 {
			j := i + 1
			have := map[string]bool{}
			for j < len(ms) && ms[j].Role == provider.ToolRole {
				have[ms[j].ToolCallID] = true
				j++
			}
			all := true
			for _, c := range m.ToolCalls {
				all = all && have[c.ID]
			}
			if all {
				for k := i; k < j; k++ {
					keep[k] = true
				}
			}
		}
	}
	var out []provider.Message
	for i, m := range ms {
		if keep[i] {
			out = append(out, m)
		}
	}
	return out
}

func (o *evOracle) view() []provider.Message {
	var c *Compaction
	var out []provider.Message
	for _, e := range o.ents {
		if e.comp != nil && !o.hidden(e.step) {
			c = e.comp
		}
	}
	k := 0
	if c != nil {
		k = c.Keep
		checkpoint := um("<conversation-checkpoint>\n<summary>\n" + c.Summary + "\n</summary>\n</conversation-checkpoint>")
		checkpoint.Checkpoint = true
		out = append(out, checkpoint)
	}
	for _, e := range o.ents {
		if e.comp == nil && !o.hidden(e.step) && e.n >= k {
			out = append(out, e.m)
		}
	}
	return naiveComplete(out)
}

func (o *evOracle) check(t *testing.T, x *Session, w string) {
	t.Helper()
	var hw, hg []string
	for _, e := range o.ents {
		if !o.hidden(e.step) {
			hw = append(hw, fmt.Sprint(e.n, e.step, e.m.Content, e.comp != nil))
		}
	}
	for _, h := range x.History() {
		hg = append(hg, fmt.Sprint(h.N, h.Step, h.Message.Content, h.Compaction != nil))
	}
	if !reflect.DeepEqual(hw, hg) {
		t.Fatalf("%s history\n got %v\nwant %v", w, hg, hw)
	}
	var sw, sg []int
	for _, s := range o.steps {
		if !o.hidden(s.N) {
			sw = append(sw, s.N)
		}
	}
	for _, s := range x.Steps() {
		sg = append(sg, s.N)
	}
	if !reflect.DeepEqual(sw, sg) || o.pending != x.UndoPending() || o.cur() != x.Step() {
		t.Fatalf("%s steps %v want %v, pending %v/%v, cur %d/%d", w, sg, sw, x.UndoPending(), o.pending, x.Step(), o.cur())
	}
	if !x.st.markers {
		return // without markers the view is the stored messages as they are
	}
	if rv, v := o.view(), x.View(); len(rv)+len(v) > 0 && !reflect.DeepEqual(rv, v) {
		t.Fatalf("%s view got %q want %q", w, contents(v), contents(rv))
	}
	assertValid(t, x.Messages)
}

func TestPropertyAgainstOracle(t *testing.T) {
	for seed := int64(1); seed <= 25; seed++ {
		runEvents(t, seed)
	}
}

func runEvents(t *testing.T, seed int64) {
	r := rand.New(rand.NewSource(seed))
	st := Store{Root: t.TempDir()}
	x, err := st.New("/p", "m")
	must(t, err)
	o := &evOracle{hidBy: map[int]int{}}
	add := func(m provider.Message, s int) {
		must(t, x.AppendStep(m, s))
		o.lastN++
		o.lastStep = max(o.lastStep, s)
		o.ents = append(o.ents, oEnt{n: o.lastN, step: s, m: m})
	}
	id := 0
	for i := 0; i < 70; i++ {
		op := r.Intn(15)
		w := fmt.Sprintf("seed %d op %d(%d)", seed, i, op)
		switch {
		case op <= 1 && len(o.undos) == 0:
			if _, _, unfinished := x.PendingOp(); unfinished {
				if _, e := x.BeginStep("t", ""); e == nil {
					t.Fatalf("%s BeginStep accepted unfinished restoration", w)
				}
				break
			}
			n, err := x.BeginStep("t", "")
			must(t, err)
			o.lastStep++
			if n != o.lastStep {
				t.Fatalf("%s step number %d want %d", w, n, o.lastStep)
			}
			o.steps = append(o.steps, Step{N: n})
			add(um("u"), n)
			add(am("a"), n)
		case op <= 1:
			if _, err := x.BeginStep("t", ""); err == nil {
				t.Fatalf("%s BeginStep with undone steps pending", w)
			}
		case op == 2 && o.cur() > 0:
			s := o.cur()
			id++
			a, b := fmt.Sprint("a", id), fmt.Sprint("b", id)
			add(acall(a, b), s)
			add(res(a), s)
			if r.Intn(3) != 0 {
				add(res(b), s)
			}
			add(am("done"), s)
		case op == 3 || op == 4: // a late message to any step, undone or not
			if o.lastStep > 0 {
				add(report(fmt.Sprint("r", i)), 1+r.Intn(o.lastStep))
			}
		case op == 5 && o.lastN > 0:
			keep := 1 + r.Intn(o.lastN+1)
			cs := 0
			for _, e := range o.ents {
				if e.comp == nil && e.n < keep && !o.hidden(e.step) {
					cs = max(cs, e.step)
				}
			}
			c := Compaction{Summary: fmt.Sprint("S", i), Keep: keep}
			must(t, x.Compact(c))
			c.Step = max(o.cur(), cs)
			o.ents = append(o.ents, oEnt{step: c.Step, comp: &c})
		case op == 6:
			f := 1 + r.Intn(max(o.lastStep, 1))
			err := x.Undo(Undone{From: f})
			if f > o.cur() {
				if err == nil {
					t.Fatalf("%s undo above every visible step", w)
				}
				break
			}
			must(t, err)
			o.undo(f)
		case op == 7:
			_, ok, _ := x.Redo()
			if ok != (len(o.undos) > 0) {
				t.Fatalf("%s redo ok=%v", w, ok)
			}
			if ok {
				o.redo()
			}
		case op == 8:
			if _, _, unfinished := x.PendingOp(); unfinished {
				if e := x.Commit(); e == nil {
					t.Fatal("commit accepted unfinished restoration")
				}
				break
			}
			must(t, x.Commit())
			o.undos = nil
			o.pending = false
		case op == 9:
			must(t, x.FinishUndo())
			o.pending = false
		case op == 10:
			must(t, x.SetTitle(fmt.Sprint("t", i)))
		case op == 11: // a failed write changes nothing
			before, _ := os.ReadFile(st.file(x.Meta.ID))
			writeFile = func(f *os.File, b []byte) (int, error) {
				n, _ := f.Write(b[:len(b)/2])
				return n, errors.New("full")
			}
			e1 := x.AppendStep(am("lost"), 1+r.Intn(max(o.lastStep, 1)))
			e2 := x.Compact(Compaction{Summary: "lost", Keep: 1})
			e3 := x.Undo(Undone{From: max(o.cur(), 1)})
			writeFile = func(f *os.File, b []byte) (int, error) { return f.Write(b) }
			if e1 == nil || e2 == nil || (o.cur() > 0 && e3 == nil) {
				t.Fatalf("%s failed writes reported ok: %v %v %v", w, e1, e2, e3)
			}
			after, _ := os.ReadFile(st.file(x.Meta.ID))
			if !bytes.Equal(before, after) {
				t.Fatalf("%s failed write left bytes", w)
			}
		case op == 12 && o.lastStep > 0: // a second process appends a late message
			y := reopen(t, st, x)
			s := 1 + r.Intn(o.lastStep)
			must(t, y.AppendStep(report("p2"), s))
			o.lastN++
			o.ents = append(o.ents, oEnt{n: o.lastN, step: s, m: report("p2")})
			x = reopen(t, st, x)
		case op == 13:
			y := reopen(t, st, x)
			if !reflect.DeepEqual(y.View(), x.View()) || !reflect.DeepEqual(y.History(), x.History()) || !reflect.DeepEqual(y.Steps(), x.Steps()) || y.UndoPending() != x.UndoPending() {
				t.Fatalf("%s reopen differs", w)
			}
			x = y
		case op == 14 && o.cur() > 0: // undo + redo is identity
			a, b, c := x.View(), x.History(), x.Steps()
			if err := x.Undo(Undone{From: 1 + r.Intn(o.cur())}); err != nil {
				t.Fatal(err)
			}
			if _, ok, _ := x.Redo(); !ok {
				t.Fatal("redo")
			}
			if !reflect.DeepEqual(a, x.View()) || !reflect.DeepEqual(b, x.History()) || !reflect.DeepEqual(c, x.Steps()) {
				t.Fatalf("%s undo+redo not identity", w)
			}
			o.pending = true
		}
		o.check(t, x, w)
	}
	y := reopen(t, st, x)
	if !reflect.DeepEqual(y.History(), x.History()) {
		t.Fatalf("seed %d final reopen differs", seed)
	}
}
