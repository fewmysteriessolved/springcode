package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// fakeSession is a canned Session for unit tests.
type fakeSession struct {
	tools    []ToolInfo
	calls    map[string]int
	lastArgs map[string]map[string]any
	text     string
	isError  bool
	callErr  error
	listErr  error
	closed   int
}

func newFake(tools ...ToolInfo) *fakeSession {
	return &fakeSession{tools: tools, calls: map[string]int{}, lastArgs: map[string]map[string]any{}}
}

func (f *fakeSession) ListTools(context.Context) ([]ToolInfo, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.tools, nil
}

func (f *fakeSession) CallTool(_ context.Context, name string, args map[string]any) (string, bool, error) {
	f.calls[name]++
	f.lastArgs[name] = args
	if f.callErr != nil {
		return "", false, f.callErr
	}
	return f.text, f.isError, nil
}

func (f *fakeSession) Close() error { f.closed++; return nil }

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

func TestManagerToolsAndToggle(t *testing.T) {
	s1 := newFake(ToolInfo{Name: "a"}, ToolInfo{Name: "b"})
	s2 := newFake(ToolInfo{Name: "c"})
	m := New()
	m.Add("one", "stdio", true, s1, s1.tools, nil)
	m.Add("two", "remote", false, s2, s2.tools, nil)

	if got := names(m.Tools()); len(got) != 2 || got[0] != "one_a" || got[1] != "one_b" {
		t.Fatalf("tools = %v, want one's two only (two is disabled)", got)
	}
	m.SetEnabled("two", true)
	if got := names(m.Tools()); len(got) != 3 || got[2] != "two_c" {
		t.Fatalf("after enable: %v", got)
	}

	sts := m.Statuses()
	if len(sts) != 2 || sts[0].Name != "one" || !sts[0].Connected || sts[0].Tools != 2 || sts[0].Kind != "stdio" {
		t.Fatalf("statuses = %+v", sts)
	}
	if !sts[1].Enabled || !sts[1].Connected || sts[1].Kind != "remote" {
		t.Fatalf("two status = %+v", sts[1])
	}
}

func TestManagerErrorStatus(t *testing.T) {
	m := New()
	m.Add("bad", "stdio", true, nil, nil, errors.New("dial tcp: connection refused"))
	sts := m.Statuses()
	if len(sts) != 1 || sts[0].Connected || !strings.Contains(sts[0].Err, "refused") {
		t.Fatalf("statuses = %+v", sts)
	}
	if got := m.Tools(); len(got) != 0 {
		t.Fatalf("errored server still offers tools: %v", names(got))
	}
}

func TestConnectDisabledNotDialed(t *testing.T) {
	m := Connect(context.Background(), map[string]config.MCPServer{
		"off": {Command: []string{"/bin/false"}, Disabled: true},
	})
	defer m.Close()
	sts := m.Statuses()
	if len(sts) != 1 || sts[0].Enabled || sts[0].Connected {
		t.Fatalf("statuses = %+v", sts)
	}
}

func TestConnectFailureRecorded(t *testing.T) {
	m := Connect(context.Background(), map[string]config.MCPServer{
		"bad": {Command: []string{"/nonexistent/mcp-server-xyz"}},
	})
	defer m.Close()
	sts := m.Statuses()
	if len(sts) != 1 || sts[0].Connected || sts[0].Err == "" {
		t.Fatalf("statuses = %+v", sts)
	}
}

func TestMCPToolRun(t *testing.T) {
	s := newFake(ToolInfo{Name: "do_thing", Description: "D", Schema: json.RawMessage(`{"type":"object"}`)})
	s.text = "line one\nline two"
	m := New()
	m.Add("srv", "stdio", true, s, s.tools, nil)

	tl := m.Tools()[0]
	if tl.Name() != "srv_do_thing" {
		t.Fatalf("name = %q", tl.Name())
	}
	d := tl.Def()
	if d.Name != "srv_do_thing" || d.Description != "D" || string(d.Schema) != `{"type":"object"}` {
		t.Fatalf("def = %+v", d)
	}
	if action, resource := tl.Permission(nil); action != "srv_do_thing" || resource != "*" {
		t.Fatalf("permission = %q %q", action, resource)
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

	s.isError, s.callErr = false, errors.New("connection lost")
	if _, err := tl.Run(tool.Context{Ctx: context.Background()}, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("transport error not surfaced: %v", err)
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

func TestCloseIdempotent(t *testing.T) {
	s := newFake()
	m := New()
	m.Add("one", "stdio", true, s, nil, nil)
	m.Close()
	m.Close()
	if s.closed != 1 {
		t.Fatalf("closed %d times", s.closed)
	}
}

func names(tools []tool.Tool) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.Name()
	}
	return out
}
