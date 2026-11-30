package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// fakeSession is a canned Session for unit tests.
type fakeSession struct {
	mu       sync.Mutex
	tools    []ToolInfo
	calls    map[string]int
	lastArgs map[string]map[string]any
	text     string
	isError  bool
	callErr  error
	listErr  error
	block    bool // CallTool waits for ctx
	closed   atomic.Int32
	closeFor time.Duration // Close sleeps this long
	done     chan struct{} // closed by drop(): Wait returns
	dropOnce sync.Once
}

func newFake(tools ...ToolInfo) *fakeSession {
	return &fakeSession{tools: tools, calls: map[string]int{}, lastArgs: map[string]map[string]any{}, done: make(chan struct{})}
}

func (f *fakeSession) ListTools(context.Context) ([]ToolInfo, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.tools, nil
}

func (f *fakeSession) CallTool(ctx context.Context, name string, args map[string]any) (string, bool, error) {
	f.mu.Lock()
	f.calls[name]++
	f.lastArgs[name] = args
	text, isErr, err, block := f.text, f.isError, f.callErr, f.block
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return "", false, ctx.Err()
	}
	if err != nil {
		return "", false, err
	}
	return text, isErr, nil
}

func (f *fakeSession) Close() error {
	time.Sleep(f.closeFor)
	f.closed.Add(1)
	f.drop()
	return nil
}

func (f *fakeSession) Wait() error { <-f.done; return nil }

// drop simulates the server going away: Wait returns.
func (f *fakeSession) drop() { f.dropOnce.Do(func() { close(f.done) }) }

// fakeDialer hands out sessions by server name and counts dials. A server
// listed in block waits on its channel (or the ctx) before connecting.
type fakeDialer struct {
	mu       sync.Mutex
	sessions map[string]*fakeSession
	errs     map[string]error
	block    map[string]chan struct{}
	stubborn map[string]bool // the block ignores ctx cancellation
	dials    map[string]int
}

func newDialer() *fakeDialer {
	return &fakeDialer{sessions: map[string]*fakeSession{}, errs: map[string]error{},
		block: map[string]chan struct{}{}, stubborn: map[string]bool{}, dials: map[string]int{}}
}

func (d *fakeDialer) dial(ctx context.Context, name string, _ config.MCPServer, _ io.Writer) (Session, error) {
	d.mu.Lock()
	d.dials[name]++
	ch, stubborn := d.block[name], d.stubborn[name]
	d.mu.Unlock()
	if ch != nil && stubborn {
		<-ch
	} else if ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.errs[name]; err != nil {
		return nil, err
	}
	s := d.sessions[name]
	if s == nil {
		return nil, errors.New("no such fake")
	}
	return s, nil
}

func (d *fakeDialer) count(name string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dials[name]
}

func (d *fakeDialer) set(name string, s *fakeSession, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.sessions[name], d.errs[name] = s, err
}

func managerWith(d *fakeDialer, cfgs map[string]config.MCPServer) *Manager {
	return New(cfgs, Options{Dial: d.dial})
}

func status(t *testing.T, m *Manager, name string) Status {
	t.Helper()
	for _, s := range m.Statuses() {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no server %q", name)
	return Status{}
}

func TestToolName(t *testing.T) {
	cases := []struct{ server, t, want string }{
		{"github", "search_repos", "github_search_repos"},
		{"my.server", "do thing", "my_server_do_thing"},
		{"a.b/c", "x.y z_w", "a_b_c_x_y_z_w"}, // - and _ are already valid
	}
	for _, c := range cases {
		if got := toolName(c.server, c.t); got != c.want {
			t.Errorf("toolName(%q, %q) = %q, want %q", c.server, c.t, got, c.want)
		}
	}
}

// StartAll returns at once; servers report starting until their dial
// finishes, and only then offer tools.
func TestStartAllDoesNotBlock(t *testing.T) {
	d := newDialer()
	gate := make(chan struct{})
	d.block["slow"] = gate
	d.set("slow", newFake(ToolInfo{Name: "a"}), nil)
	m := managerWith(d, map[string]config.MCPServer{"slow": {Command: []string{"x"}}})
	defer m.Close()

	if st := status(t, m, "slow"); st.State != StateStarting {
		t.Fatalf("before StartAll: %+v", st)
	}
	done := make(chan struct{})
	go func() { m.StartAll(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("StartAll blocked on the dial")
	}
	if st := status(t, m, "slow"); st.State != StateStarting || len(m.Tools()) != 0 {
		t.Fatalf("while dialling: %+v, %d tools", st, len(m.Tools()))
	}
	close(gate)
	m.Wait()
	if st := status(t, m, "slow"); st.State != StateRunning || st.Tools != 1 {
		t.Fatalf("after dial: %+v", st)
	}
	if got := names(m.Tools()); len(got) != 1 || got[0] != "slow_a" {
		t.Fatalf("tools = %v", got)
	}
}

// Next delivers each state change, in order, for the UI.
func TestNextReportsChanges(t *testing.T) {
	d := newDialer()
	gate := make(chan struct{})
	d.block["one"] = gate
	d.set("one", newFake(), nil)
	m := managerWith(d, map[string]config.MCPServer{"one": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	if st, ok := m.Next(); !ok || st.Name != "one" || st.State != StateStarting {
		t.Fatalf("first = %+v, %v", st, ok)
	}
	close(gate)
	if st, ok := m.Next(); !ok || st.Name != "one" || st.State != StateRunning {
		t.Fatalf("second = %+v, %v", st, ok)
	}
}

// Unread changes coalesce to the latest state per server, so the queue
// stays bounded with no reader (--print).
func TestQueueCoalesces(t *testing.T) {
	d := newDialer()
	d.set("a", newFake(), nil)
	d.set("b", newFake(), nil)
	m := managerWith(d, map[string]config.MCPServer{"a": {Command: []string{"x"}}, "b": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	for i := 0; i < 50; i++ {
		d.set("a", newFake(), nil)
		m.Restart("a")
		m.Wait()
	}
	m.mu.Lock()
	n := len(m.queue)
	m.mu.Unlock()
	if n > 2 {
		t.Fatalf("queue holds %d entries for 2 servers", n)
	}
	got := map[string]State{}
	for i := 0; i < n; i++ {
		st, _ := m.Next()
		got[st.Name] = st.State
	}
	if got["a"] != StateRunning || got["b"] != StateRunning {
		t.Fatalf("latest states = %v", got)
	}
}

// "builtin" is the source name of built-in tools; a server may not use it.
func TestReservedBuiltinName(t *testing.T) {
	d := newDialer()
	d.set("builtin", newFake(ToolInfo{Name: "a"}), nil)
	m := managerWith(d, map[string]config.MCPServer{"builtin": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Start("builtin")
	m.Wait()
	st := status(t, m, "builtin")
	if st.State != StateFailed || !strings.Contains(st.Reason, "reserved") || d.count("builtin") != 0 || len(m.Tools()) != 0 {
		t.Fatalf("status = %+v, dials %d", st, d.count("builtin"))
	}
}

func TestNextEndsOnClose(t *testing.T) {
	m := managerWith(newDialer(), nil)
	done := make(chan bool)
	go func() { _, ok := m.Next(); done <- ok }()
	m.Close()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("Next reported a change after Close")
		}
	case <-time.After(time.Second):
		t.Fatal("Next still blocked after Close")
	}
}

func TestDisabledIsOffAndStartable(t *testing.T) {
	d := newDialer()
	d.set("off", newFake(ToolInfo{Name: "a"}), nil)
	m := managerWith(d, map[string]config.MCPServer{"off": {Command: []string{"x"}, Disabled: true}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	if st := status(t, m, "off"); st.State != StateOff || d.count("off") != 0 {
		t.Fatalf("disabled server: %+v, dials %d", st, d.count("off"))
	}
	m.Start("off")
	m.Wait()
	if st := status(t, m, "off"); st.State != StateRunning || len(m.Tools()) != 1 {
		t.Fatalf("after Start: %+v", st)
	}
}

func TestFailedThenStart(t *testing.T) {
	d := newDialer()
	d.set("bad", nil, errors.New("dial tcp: connection refused"))
	m := managerWith(d, map[string]config.MCPServer{"bad": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	st := status(t, m, "bad")
	if st.State != StateFailed || !strings.Contains(st.Reason, "refused") || len(m.Tools()) != 0 {
		t.Fatalf("failed server: %+v", st)
	}
	d.set("bad", newFake(ToolInfo{Name: "a"}), nil)
	m.Start("bad")
	m.Wait()
	if st := status(t, m, "bad"); st.State != StateRunning || st.Reason != "" {
		t.Fatalf("after retry: %+v", st)
	}
}

func TestListFailureFails(t *testing.T) {
	d := newDialer()
	s := newFake()
	s.listErr = errors.New("nope")
	d.set("one", s, nil)
	m := managerWith(d, map[string]config.MCPServer{"one": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	if st := status(t, m, "one"); st.State != StateFailed || !strings.Contains(st.Reason, "list tools") {
		t.Fatalf("status = %+v", st)
	}
	waitFor(t, func() bool { return s.closed.Load() == 1 })
}

func TestConnectTimeout(t *testing.T) {
	old := connectTimeout
	connectTimeout = 50 * time.Millisecond
	defer func() { connectTimeout = old }()
	d := newDialer()
	d.block["hang"] = make(chan struct{}) // never released
	m := managerWith(d, map[string]config.MCPServer{"hang": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	if st := status(t, m, "hang"); st.State != StateFailed || !strings.Contains(st.Reason, "timed out") {
		t.Fatalf("status = %+v", st)
	}
}

func TestStopAndRestart(t *testing.T) {
	d := newDialer()
	s1 := newFake(ToolInfo{Name: "a"})
	d.set("one", s1, nil)
	m := managerWith(d, map[string]config.MCPServer{"one": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()

	m.Stop("one")
	if st := status(t, m, "one"); st.State != StateOff || len(m.Tools()) != 0 {
		t.Fatalf("after Stop: %+v, %d tools", st, len(m.Tools()))
	}
	waitFor(t, func() bool { return s1.closed.Load() == 1 })

	s2 := newFake(ToolInfo{Name: "a"}, ToolInfo{Name: "b"})
	d.set("one", s2, nil)
	m.Restart("one")
	m.Wait()
	if st := status(t, m, "one"); st.State != StateRunning || st.Tools != 2 || d.count("one") != 2 {
		t.Fatalf("after Restart: %+v, dials %d", st, d.count("one"))
	}
	d.set("one", newFake(ToolInfo{Name: "a"}), nil)
	m.Restart("one") // running: stops s2, dials again
	m.Wait()
	waitFor(t, func() bool { return s2.closed.Load() == 1 })
	if d.count("one") != 3 {
		t.Fatalf("dials = %d", d.count("one"))
	}
}

// A dial that finishes after Stop must not bring the server back.
func TestStopDuringDial(t *testing.T) {
	d := newDialer()
	gate := make(chan struct{})
	d.block["one"], d.stubborn["one"] = gate, true
	s := newFake(ToolInfo{Name: "a"})
	d.set("one", s, nil)
	m := managerWith(d, map[string]config.MCPServer{"one": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Stop("one")
	close(gate)
	waitFor(t, func() bool { return s.closed.Load() == 1 })
	if st := status(t, m, "one"); st.State != StateOff || len(m.Tools()) != 0 {
		t.Fatalf("stale dial revived the server: %+v", st)
	}
}

// When the session ends on its own the server fails with "connection lost"
// and its tools go away.
func TestConnectionLost(t *testing.T) {
	d := newDialer()
	s := newFake(ToolInfo{Name: "a"})
	d.set("one", s, nil)
	m := managerWith(d, map[string]config.MCPServer{"one": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	drainNext(m, 1) // starting and running, coalesced

	s.drop()
	st, ok := m.Next()
	if !ok || st.Name != "one" || st.State != StateFailed || st.Reason != "connection lost" {
		t.Fatalf("Next = %+v, %v", st, ok)
	}
	if len(m.Tools()) != 0 {
		t.Fatal("tools of a lost server still offered")
	}
}

// A call that fails because the transport closed also marks the server lost.
func TestCallOnClosedTransport(t *testing.T) {
	d := newDialer()
	s := newFake(ToolInfo{Name: "a"})
	d.set("one", s, nil)
	m := managerWith(d, map[string]config.MCPServer{"one": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	tl := m.Tools()[0]
	s.mu.Lock()
	s.callErr = errors.Join(ErrConnectionLost, errors.New("broken pipe"))
	s.mu.Unlock()
	if _, err := tl.Run(tool.Context{Ctx: context.Background()}, nil); err == nil {
		t.Fatal("transport error not surfaced")
	}
	if st := status(t, m, "one"); st.State != StateFailed || st.Reason != "connection lost" {
		t.Fatalf("status = %+v", st)
	}
	if len(m.Tools()) != 0 {
		t.Fatal("tools still offered")
	}
}

func TestMCPToolRun(t *testing.T) {
	d := newDialer()
	s := newFake(ToolInfo{Name: "do_thing", Description: "D", Schema: json.RawMessage(`{"type":"object"}`)})
	s.text = "line one\nline two"
	d.set("srv", s, nil)
	m := managerWith(d, map[string]config.MCPServer{"srv": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()

	tl := m.Tools()[0]
	if tl.Name() != "srv_do_thing" {
		t.Fatalf("name = %q", tl.Name())
	}
	if src, ok := tl.(tool.Sourcer); !ok || src.Source() != "srv" {
		t.Fatal("MCP tool does not report its server as source")
	}
	def := tl.Def()
	if def.Name != "srv_do_thing" || def.Description != "D" || string(def.Schema) != `{"type":"object"}` {
		t.Fatalf("def = %+v", def)
	}
	want := []permission.Request{{Action: "srv_do_thing", Resources: []string{"*"}}}
	if reqs, err := tl.Requests(tool.Context{}, nil); err != nil || !reflect.DeepEqual(reqs, want) {
		t.Fatalf("requests = %+v, %v", reqs, err)
	}
	if _, err := tl.Requests(tool.Context{}, json.RawMessage(`{nope`)); err == nil {
		t.Fatal("bad arguments made requests")
	}

	res, err := tl.Run(tool.Context{Ctx: context.Background()}, json.RawMessage(`{"x":1}`))
	if err != nil || res.Output != "line one\nline two" {
		t.Fatalf("run = %+v, %v", res, err)
	}
	if got := s.lastArgs["do_thing"]["x"]; got != float64(1) {
		t.Fatalf("args not passed through: %v", got)
	}
	if res.Title != "line one" {
		t.Fatalf("title = %q", res.Title)
	}

	s.isError, s.text = true, "it broke badly"
	res, err = tl.Run(tool.Context{Ctx: context.Background()}, json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "it broke badly") {
		t.Fatalf("isError not surfaced: res=%+v err=%v", res, err)
	}

	s.isError, s.callErr = false, errors.New("protocol oops")
	if _, err := tl.Run(tool.Context{Ctx: context.Background()}, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "protocol oops") {
		t.Fatalf("call error not surfaced: %v", err)
	}
	if st := status(t, m, "srv"); st.State != StateRunning {
		t.Fatalf("a protocol error must not mark the server lost: %+v", st)
	}

	s.callErr = nil
	before := s.calls["do_thing"]
	if _, err := tl.Run(tool.Context{Ctx: context.Background()}, json.RawMessage(`{nope`)); err == nil {
		t.Fatal("invalid args accepted")
	}
	if s.calls["do_thing"] != before {
		t.Fatal("server called despite invalid args")
	}
}

// Results and error text both pass through tool.Cap.
func TestMCPToolOutputCapped(t *testing.T) {
	d := newDialer()
	s := newFake(ToolInfo{Name: "big"})
	s.text = strings.Repeat("y", 200*1024)
	d.set("srv", s, nil)
	m := managerWith(d, map[string]config.MCPServer{"srv": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	tl := m.Tools()[0]
	res, err := tl.Run(tool.Context{Ctx: context.Background()}, nil)
	if err != nil || len(res.Output) > 60*1024 || !strings.Contains(res.Output, "[output truncated") {
		t.Fatalf("output not capped: %d bytes, %v", len(res.Output), err)
	}
	s.isError = true
	_, err = tl.Run(tool.Context{Ctx: context.Background()}, nil)
	if err == nil || len(err.Error()) > 60*1024 {
		t.Fatalf("error text not capped: %d bytes", len(err.Error()))
	}
}

func TestMCPCallTimeout(t *testing.T) {
	old := callTimeout
	callTimeout = 50 * time.Millisecond
	defer func() { callTimeout = old }()
	d := newDialer()
	s := newFake(ToolInfo{Name: "slow"})
	s.block = true
	d.set("srv", s, nil)
	m := managerWith(d, map[string]config.MCPServer{"srv": {Command: []string{"x"}}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	start := time.Now()
	_, err := m.Tools()[0].Run(tool.Context{Ctx: context.Background()}, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatalf("call not bounded: %v after %v", err, time.Since(start))
	}
	// Cancelling the turn's ctx cancels the call too.
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	callTimeout = time.Minute
	if _, err := m.Tools()[0].Run(tool.Context{Ctx: ctx}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel not honoured: %v", err)
	}
}

// Close stops all servers in parallel and gives up after the limit.
func TestCloseParallelBounded(t *testing.T) {
	old := closeTimeout
	closeTimeout = 300 * time.Millisecond
	defer func() { closeTimeout = old }()
	d := newDialer()
	cfgs := map[string]config.MCPServer{}
	var sessions []*fakeSession
	for _, n := range []string{"a", "b", "c"} {
		s := newFake()
		s.closeFor = 200 * time.Millisecond
		d.set(n, s, nil)
		sessions = append(sessions, s)
		cfgs[n] = config.MCPServer{Command: []string{"x"}}
	}
	stuck := newFake()
	stuck.closeFor = 5 * time.Second
	d.set("stuck", stuck, nil)
	cfgs["stuck"] = config.MCPServer{Command: []string{"x"}}
	m := managerWith(d, cfgs)
	m.StartAll()
	m.Wait()
	start := time.Now()
	m.Close()
	if el := time.Since(start); el > time.Second {
		t.Fatalf("Close took %v", el)
	}
	for _, s := range sessions {
		if s.closed.Load() != 1 {
			t.Fatal("a server was not closed in parallel within the limit")
		}
	}
	m.Close() // idempotent
	for _, s := range sessions {
		if s.closed.Load() != 1 {
			t.Fatal("closed twice")
		}
	}
}

func TestRemove(t *testing.T) {
	d := newDialer()
	s := newFake(ToolInfo{Name: "a"})
	d.set("one", s, nil)
	m := managerWith(d, map[string]config.MCPServer{"one": {Command: []string{"x"}}, "two": {Disabled: true}})
	defer m.Close()
	m.StartAll()
	m.Wait()
	m.Remove("one")
	if sts := m.Statuses(); len(sts) != 1 || sts[0].Name != "two" || len(m.Tools()) != 0 {
		t.Fatalf("after Remove: %+v", sts)
	}
	waitFor(t, func() bool { return s.closed.Load() == 1 })
}

func TestSetConfig(t *testing.T) {
	m := managerWith(newDialer(), map[string]config.MCPServer{"one": {Command: []string{"x"}, Disabled: true}})
	defer m.Close()
	m.SetConfig("one", config.MCPServer{URL: "https://x", Headers: map[string]string{"Authorization": "Bearer k"}})
	if st := status(t, m, "one"); st.Kind != "remote" {
		t.Fatalf("kind = %q", st.Kind)
	}
	if got := m.Config("one").Headers["Authorization"]; got != "Bearer k" {
		t.Fatalf("config = %q", got)
	}
}

// Stderr goes to the server's log file, capped at 1 MB.
func TestStderrLogCapped(t *testing.T) {
	dir := t.TempDir()
	w := openLog(filepath.Join(dir, "srv.log"))
	chunk := []byte(strings.Repeat("e", 1023) + "\n")
	for i := 0; i < 1500; i++ { // ~1.5 MB
		if n, err := w.Write(chunk); err != nil || n != len(chunk) {
			t.Fatalf("write = %d, %v", n, err)
		}
	}
	w.Write([]byte("the last line\n"))
	w.Close()
	fi, err := os.Stat(filepath.Join(dir, "srv.log"))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Size() > logCap+256 || fi.Size() < logCap-2048 {
		t.Fatalf("log size %d, want about %d", fi.Size(), logCap)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "srv.log"))
	if !strings.Contains(string(b), "[log truncated") {
		t.Error("no truncation marker")
	}
	if got := w.LastLine(); got != "the last line" {
		t.Errorf("LastLine = %q", got)
	}
}

func drainNext(m *Manager, n int) {
	for i := 0; i < n; i++ {
		m.Next()
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met in time")
}

func names(tools []tool.Tool) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.Name()
	}
	return out
}
