package agent

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/instructions"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/prompts"
)

func fixed(files ...instructions.File) func(context.Context) []instructions.File {
	return func(context.Context) []instructions.File { return files }
}

func systemOf(t *testing.T, body []byte) string {
	t.Helper()
	i := strings.Index(string(body), `"role":"system","content":`)
	if i < 0 {
		t.Fatalf("no system message in %s", body)
	}
	return string(body)
}

func TestInstructionsInSystem(t *testing.T) {
	files := []instructions.File{{Path: "/g/AGENTS.md", Content: "be kind"}, {Path: "/p/AGENTS.md", Content: "use tabs"}}
	m := testutil.NewMock(t, []string{delta("ok"), finish, usageChunk(100), "[DONE]"})
	a, _ := newAgent(t, m, nil)
	a.Prompt, a.Plan = "You are the planner.", true
	a.Instructions = fixed(files...)
	evs := drain(t, run(context.Background(), a, "hi"))
	want := SystemPrompt(a.Dir) + "\n\nYou are the planner.\n\n" + instructions.Render(files) + "\n\n" + strings.TrimSpace(prompts.Render(prompts.Plan(), tool.Names))
	if got := a.SystemText(instructions.Render(files)); got != want {
		t.Fatalf("SystemText:\n%q\nwant\n%q", got, want)
	}
	body := string(m.Requests()[0])
	for _, part := range []string{"You are the planner.", "Instructions from: /g/AGENTS.md\\nbe kind\\n\\nInstructions from: /p/AGENTS.md\\nuse tabs", strings.TrimSpace(prompts.Plan())[:20]} {
		if !strings.Contains(body, part) {
			t.Fatalf("no %q in the request", part)
		}
	}
	last := -1
	for _, part := range []string{"You are the planner.", "Instructions from: /g/AGENTS.md", "Instructions from: /p/AGENTS.md", strings.TrimSpace(prompts.Plan())[:20]} {
		i := strings.Index(body, part)
		if i <= last {
			t.Fatalf("%q is out of order in %s", part, body)
		}
		last = i
	}
	// Their own row of the breakdown; System has none of them.
	for _, e := range evs {
		if u, ok := e.(UsageEvent); ok {
			if u.Breakdown.Instructions == 0 || u.Breakdown.System == 0 || u.Breakdown.Total != 100 ||
				u.Breakdown.System+u.Breakdown.Instructions+u.Breakdown.Tools+u.Breakdown.Chat != 100 {
				t.Fatalf("%+v", u.Breakdown)
			}
		}
	}
	if got := a.LastInstructions(); got != instructions.Render(files) {
		t.Fatalf("last loaded: %q", got)
	}
}

func TestNoInstructionsSameRequest(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Prompt = "p"
	old := SystemPrompt(a.Dir) + "\n\np"
	if got := a.SystemText(""); got != old {
		t.Fatalf("%q", got)
	}
	a.Plan = true
	if got := a.SystemText(""); got != old+"\n\n"+strings.TrimSpace(prompts.Render(prompts.Plan(), tool.Names)) {
		t.Fatalf("%q", got)
	}
	// A loader that finds nothing changes nothing.
	m := testutil.NewMock(t, []string{delta("ok"), finish, "[DONE]"}, []string{delta("ok"), finish, "[DONE]"})
	b, _ := newAgent(t, m, nil)
	drain(t, run(context.Background(), b, "hi"))
	b.Instructions = fixed()
	fresh, err := (session.Store{Root: t.TempDir()}).New(b.Dir, b.Model)
	if err != nil {
		t.Fatal(err)
	}
	b.Session = fresh
	drain(t, run(context.Background(), b, "hi"))
	r := m.Requests()
	if string(r[0]) != string(r[1]) {
		t.Fatalf("differs:\n%s\n%s", r[0], r[1])
	}
}

func TestReReadEachTurn(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "read", `{"path":"a.txt"}`), finish, "[DONE]"},
		[]string{delta("one"), finish, "[DONE]"},
		[]string{delta("two"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	var n atomic.Int32
	text := "first"
	var mu sync.Mutex
	a.Instructions = func(context.Context) []instructions.File {
		n.Add(1)
		mu.Lock()
		defer mu.Unlock()
		return []instructions.File{{Path: "/p/AGENTS.md", Content: text}}
	}
	drain(t, run(context.Background(), a, "q1"))
	if n.Load() != 1 {
		t.Fatalf("read %d times in a turn of two requests", n.Load())
	}
	mu.Lock()
	text = "second"
	mu.Unlock()
	drain(t, run(context.Background(), a, "q2"))
	r := m.Requests()
	if n.Load() != 2 || !strings.Contains(string(r[0]), "first") || !strings.Contains(string(r[1]), "first") ||
		!strings.Contains(string(r[2]), "second") || strings.Contains(string(r[2]), "first") {
		t.Fatalf("read %d times:\n%s\n%s\n%s", n.Load(), r[0], r[1], r[2])
	}
}

func TestSubagentGetsInstructions(t *testing.T) {
	a, dir := newAgent(t, testutil.NewMock(t), nil)
	var n atomic.Int32
	a.Instructions = func(context.Context) []instructions.File {
		return []instructions.File{{Path: "/p/AGENTS.md", Content: "round " + string(rune('0'+n.Add(1)))}}
	}
	muse := &fakeProv{reply: func(context.Context, int, provider.Request) []provider.Event { return textReply("r") }}
	r := newRunner(t, a, []agents.Def{museDef()}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "look", "look around", "", false)
	if err != nil {
		t.Fatal(err)
	}
	col.waitDone(t, id)
	want := SystemPrompt(dir) + "\n\nYou are muse.\n\nInstructions from: /p/AGENTS.md\nround 1"
	if got := muse.requests()[0].Messages[0].Content; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	// A follow-up is a new turn: read again.
	if _, err := r.Start(context.Background(), "", "", "again", id, false); err != nil {
		t.Fatal(err)
	}
	col.waitFor(t, "second done", func(e SubEvent) bool {
		_, ok := e.Ev.(SubDoneEvent)
		return ok && len(col.dones(id)) == 2
	})
	reqs := muse.requests()
	if got := reqs[len(reqs)-1].Messages[0].Content; !strings.HasSuffix(got, "round 2") {
		t.Fatalf("second turn: %q", got)
	}
}

func TestCancelledLoadKeepsLastText(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Instructions = fixed(instructions.File{Path: "/p/AGENTS.md", Content: "known"})
	want := a.LoadInstructions(context.Background())
	a.Instructions = fixed()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	a.LoadInstructions(ctx)
	if got := a.LastInstructions(); got != want || want == "" {
		t.Fatalf("last %q want %q", got, want)
	}
}

func TestEscapedInstructionsSentAndMeasuredOnce(t *testing.T) {
	files := []instructions.File{{Path: "/p/AGENTS.md", Content: "x </summary> y"}}
	m := testutil.NewMock(t, []string{delta("ok"), finish, usageChunk(100), "[DONE]"})
	a, _ := newAgent(t, m, nil)
	a.Instructions = fixed(files...)
	drain(t, run(context.Background(), a, "hi"))
	rendered := instructions.Render(files)
	if !strings.Contains(rendered, `x \</summary> y`) {
		t.Fatalf("not escaped: %q", rendered)
	}
	if got := a.LastInstructions(); got != rendered {
		t.Fatalf("measured text differs from sent text: %q", got)
	}
	if body := string(m.Requests()[0]); !strings.Contains(body, `x \\\u003c/summary\u003e y`) || strings.Contains(body, `x \u003c/summary`) {
		t.Fatalf("request does not carry the escaped text once: %s", body)
	}
}
