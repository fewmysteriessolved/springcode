package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/skills"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// manualRules asks before edits, commands and MCP tools, under cfg's rules.
func manualRules(cfg map[string]string) permission.Rules {
	var global []permission.Rule
	for action, effect := range cfg {
		global = append(global, permission.Rule{Action: action, Resource: "*", Effect: effect})
	}
	r := permission.NewRules(new(permission.Mode), permission.Set{Global: global}, nil)
	r.Mode().SetManual(true)
	return r
}

// decide is r's effect for one resource.
func decide(r permission.Rules, action, resource string) string {
	return r.Decide(permission.Request{Action: action, Resources: []string{resource}}).Effect
}

func delta(s string) string {
	return `{"choices":[{"delta":{"content":"` + s + `"}}]}`
}

func usageChunk(p int) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": map[string]int{"prompt_tokens": p, "completion_tokens": 5}})
	return string(b)
}

func toolCall(id, name, args string) string {
	a, _ := json.Marshal(args)
	return `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"` + id + `","type":"function","function":{"name":"` + name + `","arguments":` + string(a) + `}}]}}]}`
}

const finish = `{"choices":[{"delta":{},"finish_reason":"stop"}]}`

func newAgent(t *testing.T, m *testutil.MockServer, cfg map[string]string) (*Agent, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := session.Store{Root: filepath.Join(dir, ".sessions")}.New(dir, "m")
	if err != nil {
		t.Fatal(err)
	}
	return &Agent{
		Provider: provider.NewOpenAI(m.URL, "", nil),
		Model:    "m",
		Tools:    tool.NewRegistry(tool.Builtins()...),
		Rules:    manualRules(cfg),
		Session:  s,
		Dir:      dir,
		Project:  project.Find(dir),
	}, dir
}

// run starts the agent and returns the event channel (closed after TurnDone).
func run(ctx context.Context, a *Agent, text string) <-chan Event {
	out := make(chan Event)
	go func() {
		a.Run(ctx, text, out)
		close(out)
	}()
	return out
}

func next(t *testing.T, ch <-chan Event) Event {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("event channel closed early")
		}
		return e
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for event")
	}
	return nil
}

func drain(t *testing.T, ch <-chan Event) []Event {
	t.Helper()
	var evs []Event
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return evs
			}
			evs = append(evs, e)
		case <-time.After(3 * time.Second):
			t.Fatal("timed out draining events")
		}
	}
}

func lastDone(t *testing.T, evs []Event) TurnDoneEvent {
	t.Helper()
	d, ok := evs[len(evs)-1].(TurnDoneEvent)
	if !ok {
		t.Fatalf("last event %T, want TurnDoneEvent", evs[len(evs)-1])
	}
	return d
}

func TestLoopTextOnly(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("Hel"), delta("lo"), finish, usageChunk(100), "[DONE]"})
	a, _ := newAgent(t, m, nil)
	evs := drain(t, run(context.Background(), a, "hi there"))
	var text string
	var nUsage int
	for i, e := range evs {
		switch e := e.(type) {
		case TextEvent:
			text += e.Text
		case UsageEvent:
			nUsage++
			if i != len(evs)-2 {
				t.Errorf("usage at %d of %d", i, len(evs))
			}
		}
	}
	if text != "Hello" || nUsage != 1 {
		t.Fatalf("text=%q usage=%d", text, nUsage)
	}
	if d := lastDone(t, evs); d.Err != nil || d.Interrupted {
		t.Fatalf("done = %+v", d)
	}
	msgs := a.Session.Messages
	if len(msgs) != 2 || msgs[0].Role != provider.User || msgs[0].Content != "hi there" ||
		msgs[1].Role != provider.Assistant || msgs[1].Content != "Hello" {
		t.Fatalf("session = %+v", msgs)
	}
	if a.Session.Meta.Title != "hi there" {
		t.Fatalf("title = %q", a.Session.Meta.Title)
	}
	for _, msg := range msgs {
		if msg.Role == provider.System {
			t.Fatal("system prompt stored in session")
		}
	}
	var body struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal(m.Requests()[0], &body); err != nil {
		t.Fatal(err)
	}
	if body.Messages[0].Role != "system" || !strings.Contains(body.Messages[0].Content, a.Dir) {
		t.Fatalf("first message = %+v", body.Messages[0])
	}
}

func TestLoopToolRoundTrip(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "read", `{"path":"a.txt"}`), finish, usageChunk(50), "[DONE]"},
		[]string{delta("done"), finish, usageChunk(80), "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	evs := drain(t, run(context.Background(), a, "read it"))
	var kinds []string
	for _, e := range evs {
		switch e := e.(type) {
		case ToolStartEvent:
			kinds = append(kinds, "start")
			if e.ID != "c1" || e.Name != "read" {
				t.Errorf("start = %+v", e)
			}
		case ToolEndEvent:
			kinds = append(kinds, "end")
			if e.Err != nil || !strings.Contains(e.Result.Output, "hello file") {
				t.Errorf("end = %+v", e)
			}
		case TextEvent:
			kinds = append(kinds, "text")
		}
	}
	if strings.Join(kinds, ",") != "start,end,text" {
		t.Fatalf("kinds = %v", kinds)
	}
	if d := lastDone(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	var body struct {
		Messages []struct {
			Role       string `json:"role"`
			ToolCallID string `json:"tool_call_id"`
			Content    string `json:"content"`
		}
	}
	if err := json.Unmarshal(m.Requests()[1], &body); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, msg := range body.Messages {
		if msg.Role == "tool" && msg.ToolCallID == "c1" && strings.Contains(msg.Content, "hello file") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no tool message in %s", m.Requests()[1])
	}
	if n := len(a.Session.Messages); n != 4 {
		t.Fatalf("session has %d messages", n)
	}
}

func lastToolContent(t *testing.T, m *testutil.MockServer, req int) string {
	t.Helper()
	var body struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal(m.Requests()[req], &body); err != nil {
		t.Fatal(err)
	}
	for i := len(body.Messages) - 1; i >= 0; i-- {
		if body.Messages[i].Role == "tool" {
			return body.Messages[i].Content
		}
	}
	t.Fatal("no tool message")
	return ""
}

func TestLoopPermissionDenied(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "shell", `{"command":"echo hi"}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	ch := run(context.Background(), a, "go")
	var evs []Event
	for {
		e := next(t, ch)
		evs = append(evs, e)
		if p, ok := e.(PermissionEvent); ok {
			if p.Action != "shell" || p.ID != "c1" {
				t.Errorf("perm = %+v", p)
			}
			p.Reply <- false
		}
		if _, ok := e.(TurnDoneEvent); ok {
			break
		}
	}
	if d := lastDone(t, evs); d.Err != nil {
		t.Fatal(d.Err)
	}
	if got := lastToolContent(t, m, 1); got != "user denied permission" {
		t.Fatalf("tool result = %q", got)
	}
}

func TestLoopPermissionDenyRule(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "shell", `{"command":"echo hi"}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, map[string]string{"bash": "deny"})
	evs := drain(t, run(context.Background(), a, "go"))
	for _, e := range evs {
		if _, ok := e.(PermissionEvent); ok {
			t.Fatal("unexpected PermissionEvent")
		}
	}
	if got := lastToolContent(t, m, 1); got != "denied by config" {
		t.Fatalf("tool result = %q", got)
	}
}

// blockingProvider sends one delta and then waits for cancellation.
type blockingProvider struct{}

func (blockingProvider) Stream(ctx context.Context, req provider.Request) (<-chan provider.Event, error) {
	ch := make(chan provider.Event)
	go func() {
		defer close(ch)
		select {
		case ch <- provider.Event{Kind: provider.TextDelta, Text: "partial"}:
		case <-ctx.Done():
			return
		}
		<-ctx.Done()
	}()
	return ch, nil
}

func TestLoopCancelKeepsPartial(t *testing.T) {
	m := testutil.NewMock(t)
	a, _ := newAgent(t, m, nil)
	a.Provider = blockingProvider{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := run(ctx, a, "go")
	for {
		if _, ok := next(t, ch).(TextEvent); ok {
			break
		}
	}
	cancel()
	evs := drain(t, ch)
	if d := lastDone(t, evs); !d.Interrupted {
		t.Fatalf("done = %+v", d)
	}
	msgs := a.Session.Messages
	last := msgs[len(msgs)-1]
	if last.Role != provider.Assistant || last.Content != "partial [interrupted]" {
		t.Fatalf("last = %+v", last)
	}
}

func TestLoopCancelDuringPermission(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "shell", `{"command":"echo hi"}`), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ch := run(ctx, a, "go")
	for {
		if _, ok := next(t, ch).(PermissionEvent); ok {
			break
		}
	}
	cancel()
	evs := drain(t, ch)
	if d := lastDone(t, evs); !d.Interrupted {
		t.Fatalf("done = %+v", d)
	}
	for _, msg := range a.Session.Messages {
		if len(msg.ToolCalls) > 0 {
			t.Fatalf("unrun tool call kept: %+v", msg)
		}
	}
}

func TestUsageMatchesServer(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("x"), finish, usageChunk(777), "[DONE]"})
	a, _ := newAgent(t, m, nil)
	evs := drain(t, run(context.Background(), a, "hi"))
	var u *UsageEvent
	for _, e := range evs {
		if ue, ok := e.(UsageEvent); ok {
			u = &ue
		}
	}
	if u == nil {
		t.Fatal("no usage event")
	}
	b := u.Breakdown
	if b.Total != 777 || b.System+b.Tools+b.Chat != 777 || b.System == 0 || b.Tools == 0 {
		t.Fatalf("breakdown = %+v", b)
	}
}

func TestNoHiddenTokens(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("a longer assistant answer to pad the chat"), finish, "[DONE]"})
	a, _ := newAgent(t, m, nil)
	a.Session.Append(provider.Message{Role: provider.User, Content: "earlier question about the repository layout"})
	a.Session.Append(provider.Message{Role: provider.Assistant, Content: "earlier answer describing the layout in some detail"})
	drain(t, run(context.Background(), a, "and now a follow up"))
	body := m.Requests()[0]
	if len(body) < 2048 {
		t.Fatalf("request only %d bytes", len(body))
	}
	chat := a.Session.Messages[:3] // the three messages sent in the request
	est := tokens.Measure(SystemPrompt(a.Dir), "", a.Tools.Defs(), a.Tools.Source, chat, 0).Total
	got := len(body) / 4
	diff := got - est
	if diff < 0 {
		diff = -diff
	}
	if float64(diff) > 0.10*float64(got) {
		t.Fatalf("body/4 = %d, estimate = %d (off by more than 10%%)", got, est)
	}
}

func TestLoopServerDropKeepsPartial(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if n.Add(1) == 1 {
			w.Write([]byte("data: " + delta("Hel") + "\n\n"))
			w.(http.Flusher).Flush()
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		w.Write([]byte("data: " + delta("fine") + "\n\ndata: " + finish + "\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()
	m := testutil.NewMock(t)
	a, _ := newAgent(t, m, nil)
	a.Provider = provider.NewOpenAI(srv.URL, "", nil)
	a.KeepPartial = true // --print: text already sent is not taken back
	evs := drain(t, run(context.Background(), a, "first"))
	d := lastDone(t, evs)
	if d.Err == nil || !d.Interrupted {
		t.Fatalf("done = %+v", d)
	}
	msgs := a.Session.Messages
	last := msgs[len(msgs)-1]
	if last.Role != provider.Assistant || last.Content != "Hel [interrupted]" {
		t.Fatalf("last = %+v", last)
	}
	evs = drain(t, run(context.Background(), a, "second"))
	if d := lastDone(t, evs); d.Err != nil || d.Interrupted {
		t.Fatalf("second done = %+v", d)
	}
	if n.Load() != 2 {
		t.Fatalf("requests = %d", n.Load())
	}
}

func TestPermissionEventCarriesPreview(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "edit", `{"path":"a.txt","oldString":"hello","newString":"bye"}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, dir := newAgent(t, m, nil)
	ch := run(context.Background(), a, "go")
	var saw bool
	for {
		e := next(t, ch)
		if p, ok := e.(PermissionEvent); ok {
			saw = true
			if !strings.Contains(p.Preview, "-hello file") || !strings.Contains(p.Preview, "+bye file") {
				t.Errorf("preview = %q", p.Preview)
			}
			if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "hello file\n" {
				t.Errorf("preview wrote the file: %q", b)
			}
			p.Reply <- false
		}
		if _, ok := e.(TurnDoneEvent); ok {
			break
		}
	}
	if !saw {
		t.Fatal("no permission event")
	}
}

func toolNames(t *testing.T, body []byte) []string {
	t.Helper()
	var req struct {
		Messages []struct{ Role, Content string }
		Tools    []struct{ Function struct{ Name string } }
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, x := range req.Tools {
		names = append(names, x.Function.Name)
	}
	return names
}

func TestPlanModeHidesEditWrite(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("ok"), finish, "[DONE]"})
	a, _ := newAgent(t, m, nil)
	a.Plan = true
	drain(t, run(context.Background(), a, "plan it"))
	body := m.Requests()[0]
	names := toolNames(t, body)
	if len(names) == 0 {
		t.Fatal("no tools sent at all")
	}
	for _, n := range names {
		if n == "edit" || n == "write" {
			t.Errorf("plan mode sent tool %q", n)
		}
	}
	if !strings.Contains(string(body), "Plan mode: analyse the code and propose a plan. Do not change files; edit and write are unavailable.") {
		t.Error("system message lacks the plan line")
	}
	if strings.Contains(SystemPrompt("x"), "Plan mode:") {
		t.Error("plan line leaked into the build prompt")
	}
}

func TestPlanModeShellAlwaysAsks(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "shell", `{"command":"echo hi"}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, map[string]string{"bash": "allow"})
	a.Plan = true
	ch := run(context.Background(), a, "go")
	asked := false
	for {
		e := next(t, ch)
		if p, ok := e.(PermissionEvent); ok {
			asked = true
			p.Reply <- false
		}
		if _, ok := e.(TurnDoneEvent); ok {
			break
		}
	}
	if !asked {
		t.Fatal("shell ran without asking in plan mode")
	}
}

func TestPlanModeEditGuard(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "edit", `{"path":"a.txt","oldString":"hello","newString":"bye"}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, dir := newAgent(t, m, map[string]string{"edit": "allow"})
	a.Plan = true
	evs := drain(t, run(context.Background(), a, "go"))
	for _, e := range evs {
		if _, ok := e.(PermissionEvent); ok {
			t.Fatal("guard should not ask")
		}
	}
	var got string
	for _, msg := range a.Session.Messages {
		if msg.Role == provider.ToolRole {
			got = msg.Content
		}
	}
	if got != "not available in plan mode" {
		t.Errorf("tool result = %q", got)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(b) != "hello file\n" {
		t.Errorf("file changed: %q", b)
	}
}

func TestNoHiddenTokensPlan(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("a longer assistant answer to pad the chat"), finish, "[DONE]"})
	a, _ := newAgent(t, m, nil)
	a.Plan = true
	a.Session.Append(provider.Message{Role: provider.User, Content: "earlier question about the repository layout"})
	a.Session.Append(provider.Message{Role: provider.Assistant, Content: "earlier answer describing the layout in some detail"})
	drain(t, run(context.Background(), a, "and now a follow up"))
	body := m.Requests()[0]
	chat := a.Session.Messages[:3]
	est := tokens.Measure(a.SystemText(""), "", a.ToolDefs(), a.Tools.Source, chat, 0).Total
	got := len(body) / 4
	diff := got - est
	if diff < 0 {
		diff = -diff
	}
	if float64(diff) > 0.10*float64(got) {
		t.Fatalf("body/4 = %d, estimate = %d", got, est)
	}
	build := tokens.Measure(SystemPrompt(a.Dir), "", a.Tools.Defs(), a.Tools.Source, chat, 0).Total
	if est >= build {
		t.Errorf("plan estimate %d not below build %d", est, build)
	}
}

func TestReasoningNotStored(t *testing.T) {
	r := `{"choices":[{"delta":{"reasoning_content":"SECRETTHOUGHT"}}]}`
	m := testutil.NewMock(t,
		[]string{r, delta("one"), finish, usageChunk(50), "[DONE]"},
		[]string{delta("two"), finish, usageChunk(60), "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	evs := drain(t, run(context.Background(), a, "q1"))
	var got string
	for _, e := range evs {
		if re, ok := e.(ReasoningEvent); ok {
			got += re.Text
		}
	}
	if got != "SECRETTHOUGHT" {
		t.Fatalf("reasoning events = %q", got)
	}
	drain(t, run(context.Background(), a, "q2"))
	for _, msg := range a.Session.Messages {
		if strings.Contains(msg.Content, "SECRETTHOUGHT") {
			t.Fatalf("reasoning stored: %+v", msg)
		}
	}
	if strings.Contains(string(m.Requests()[1]), "SECRETTHOUGHT") {
		t.Fatal("reasoning sent back to the model")
	}
}

func lastUsage(evs []Event) *UsageEvent {
	var u *UsageEvent
	for _, e := range evs {
		if ue, ok := e.(UsageEvent); ok {
			u = &ue
		}
	}
	return u
}

func TestUsageCarriesCompletion(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("x"), finish, usageChunk(100), "[DONE]"})
	a, _ := newAgent(t, m, nil)
	u := lastUsage(drain(t, run(context.Background(), a, "hi")))
	if u == nil || u.CompletionTokens != 5 || u.Estimated {
		t.Fatalf("usage = %+v", u)
	}
	// No server usage: estimated from streamed bytes / 4.
	m = testutil.NewMock(t, []string{delta("abcdefgh"), delta("abcdefgh"), finish, "[DONE]"})
	a, _ = newAgent(t, m, nil)
	u = lastUsage(drain(t, run(context.Background(), a, "hi")))
	if u == nil || u.CompletionTokens != 4 || !u.Estimated {
		t.Fatalf("estimated usage = %+v", u)
	}
}

// mcpStub is an MCP-like tool: its own permission action and a server source.
type mcpStub struct {
	name, src string
	errText   string
	ran       *atomic.Int32
}

func (s mcpStub) Name() string { return s.name }
func (s mcpStub) Def() provider.ToolDef {
	return provider.ToolDef{Name: s.name, Description: "stub", Schema: json.RawMessage(`{"type":"object"}`)}
}
func (s mcpStub) Requests(tool.Context, json.RawMessage) ([]permission.Request, error) {
	return []permission.Request{{Action: s.name, Resources: []string{"*"}}}, nil
}
func (s mcpStub) Source() string { return s.src }
func (s mcpStub) Run(tool.Context, json.RawMessage) (tool.Result, error) {
	if s.ran != nil {
		s.ran.Add(1)
	}
	if s.errText != "" {
		return tool.Result{}, errors.New(s.errText)
	}
	return tool.Result{Output: "ok"}, nil
}

// MCP tools stay offered in plan mode, but every call asks: allow rules and
// "always" grants are ignored, as for shell.
func TestPlanModeMCPAlwaysAsks(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "srv_do", `{}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, map[string]string{"srv_do": "allow"})
	_ = a.Rules.Always([]permission.Request{{Action: "srv_do"}})
	a.Extra = func() []tool.Tool { return []tool.Tool{mcpStub{name: "srv_do", src: "srv"}} }
	a.Plan = true
	ch := run(context.Background(), a, "go")
	asked := false
	for {
		e := next(t, ch)
		if p, ok := e.(PermissionEvent); ok {
			asked = true
			p.Reply <- false
		}
		if _, ok := e.(TurnDoneEvent); ok {
			break
		}
	}
	if !asked {
		t.Fatal("MCP tool ran without asking in plan mode")
	}
	if names := toolNames(t, m.Requests()[0]); !contains(names, "srv_do") {
		t.Errorf("MCP tool not offered in plan mode: %v", names)
	}
}

// The skill tool only reads instructions: plan mode does not make it ask,
// though it has a source like an MCP tool.
func TestPlanModeSkillDoesNotAsk(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "skill", `{"name":"s1"}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	a.Tools = tool.NewRegistry(append(tool.Builtins(), skills.NewTool([]skills.Skill{{Name: "s1", Description: "S"}}))...)
	a.Plan = true
	ch := run(context.Background(), a, "go")
	for {
		e := next(t, ch)
		if p, ok := e.(PermissionEvent); ok {
			p.Reply <- false
			t.Errorf("skill asked in plan mode: %s %s", p.Action, p.Resource)
		}
		if _, ok := e.(TurnDoneEvent); ok {
			break
		}
	}
}

// Extra tools are read per request: a server that goes away between
// requests no longer appears in the next one.
func TestExtraToolsPerRequest(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "srv_do", `{}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, map[string]string{"srv_do": "allow"})
	var ran atomic.Int32
	var gone atomic.Bool
	a.Extra = func() []tool.Tool {
		if gone.Load() {
			return nil
		}
		return []tool.Tool{mcpStub{name: "srv_do", src: "srv", ran: &ran}}
	}
	ch := run(context.Background(), a, "go")
	var usages []UsageEvent
	for {
		e := next(t, ch)
		if u, ok := e.(UsageEvent); ok {
			usages = append(usages, u)
		}
		if _, ok := e.(ToolEndEvent); ok {
			gone.Store(true)
		}
		if _, ok := e.(TurnDoneEvent); ok {
			break
		}
	}
	if ran.Load() != 1 {
		t.Fatalf("tool ran %d times", ran.Load())
	}
	if !contains(toolNames(t, m.Requests()[0]), "srv_do") {
		t.Error("first request lacks the MCP tool")
	}
	if contains(toolNames(t, m.Requests()[1]), "srv_do") {
		t.Error("second request still offers the tool of a server that went away")
	}
	if len(usages) != 2 || usages[0].Breakdown.ToolsBy["srv"] == 0 {
		t.Fatalf("first usage lacks the server's share: %+v", usages)
	}
	if _, ok := usages[1].Breakdown.ToolsBy["srv"]; ok {
		t.Errorf("second usage still counts the server: %+v", usages[1].Breakdown.ToolsBy)
	}
}

// An error result goes through the same cap as normal output.
func TestToolErrorCapped(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "srv_do", `{}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, map[string]string{"srv_do": "allow"})
	huge := strings.Repeat("x", 200*1024)
	a.Extra = func() []tool.Tool { return []tool.Tool{mcpStub{name: "srv_do", src: "srv", errText: huge}} }
	drain(t, run(context.Background(), a, "go"))
	got := lastToolContent(t, m, 1)
	if len(got) > 60*1024 || !strings.HasPrefix(got, "error: ") {
		t.Fatalf("error content not capped: %d bytes", len(got))
	}
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// A non-builtin tool asks in plan mode even if its source string claims
// "builtin".
func TestPlanModeSourcerNamedBuiltinAsks(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "builtin_do", `{}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, map[string]string{"builtin_do": "allow"})
	a.Extra = func() []tool.Tool { return []tool.Tool{mcpStub{name: "builtin_do", src: "builtin"}} }
	a.Plan = true
	ch := run(context.Background(), a, "go")
	asked := false
	for {
		e := next(t, ch)
		if p, ok := e.(PermissionEvent); ok {
			asked = true
			p.Reply <- false
		}
		if _, ok := e.(TurnDoneEvent); ok {
			break
		}
	}
	if !asked {
		t.Fatal("tool with source \"builtin\" skipped the plan-mode ask")
	}
}
