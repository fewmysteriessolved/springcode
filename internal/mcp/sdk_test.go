package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// fakeBin builds the testdata fakeserver once per test run.
var fakeBin struct {
	sync.Once
	path string
	err  error
}

func fakeserverBin(t *testing.T) string {
	t.Helper()
	fakeBin.Once.Do(func() {
		src, err := filepath.Abs("testdata/fakeserver/main.go")
		if err != nil {
			fakeBin.err = err
			return
		}
		bin := filepath.Join(os.TempDir(), "springcode-fakeserver-test")
		out, err := exec.Command("go", "build", "-o", bin, src).CombinedOutput()
		if err != nil {
			fakeBin.err = &buildError{err: err, out: string(out)}
			return
		}
		fakeBin.path = bin
	})
	if fakeBin.err != nil {
		t.Fatalf("building fakeserver: %v", fakeBin.err)
	}
	return fakeBin.path
}

type buildError struct {
	err error
	out string
}

func (b *buildError) Error() string { return b.out + ": " + b.err.Error() }

// TestConnectStdio dials the fakeserver as a real subprocess and drives its
// tools through the full manager/tool path.
func TestConnectStdio(t *testing.T) {
	mgr := New(map[string]config.MCPServer{
		"fake": {Type: "local", Command: []string{fakeserverBin(t)},
			Environment: map[string]string{"FAKE_ECHO": "hi-env"}},
	}, Options{})
	defer mgr.Close()
	mgr.StartAll()
	mgr.Wait()

	sts := mgr.Statuses()
	if len(sts) != 1 || sts[0].State != StateRunning || sts[0].Kind != "stdio" || sts[0].Tools != 3 {
		t.Fatalf("status = %+v", sts)
	}

	byName := map[string]tool.Tool{}
	for _, tl := range mgr.Tools() {
		byName[tl.Name()] = tl
	}
	if len(byName) != 3 || byName["fake_echo"] == nil || byName["fake_boom"] == nil || byName["fake_env"] == nil {
		t.Fatalf("tools = %v", names(mgr.Tools()))
	}

	ctx := context.Background()
	res, err := byName["fake_echo"].Run(tool.Context{Ctx: ctx}, json.RawMessage(`{"text":"hello"}`))
	if err != nil || res.Output != "hello" {
		t.Fatalf("echo = %+v, %v", res, err)
	}

	res, err = byName["fake_boom"].Run(tool.Context{Ctx: ctx}, json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "it broke") {
		t.Fatalf("boom: res=%+v err=%v", res, err)
	}

	res, err = byName["fake_env"].Run(tool.Context{Ctx: ctx}, json.RawMessage(`{}`))
	if err != nil || res.Output != "hi-env" {
		t.Fatalf("environment not passed to the process: %+v, %v", res, err)
	}

	// The schema reached the model definition intact.
	var schema struct {
		Properties map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(byName["fake_echo"].Def().Schema, &schema); err != nil || len(schema.Properties) != 1 {
		t.Fatalf("echo schema = %s (%v)", byName["fake_echo"].Def().Schema, err)
	}
}

// TestConnectRemote dials an SDK MCP server over streamable HTTP and checks
// that configured headers are sent.
func TestConnectRemote(t *testing.T) {
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "remote-fake", Version: "0.1"}, nil)
	srv.AddTool(&mcpsdk.Tool{
		Name:        "echo",
		Description: "Echo the input back.",
		InputSchema: map[string]any{"type": "object",
			"properties": map[string]any{"text": map[string]any{"type": "string"}}},
	}, func(_ context.Context, req *mcpsdk.CallToolRequest) (*mcpsdk.CallToolResult, error) {
		var args struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return nil, err
		}
		return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: args.Text}}}, nil
	})

	var gotAuth string
	handler := mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		handler.ServeHTTP(w, r)
	}))
	defer ts.Close()

	mgr := New(map[string]config.MCPServer{
		"remote": {Type: "remote", URL: ts.URL + "/mcp",
			Headers: map[string]string{"Authorization": "Bearer test"}},
	}, Options{})
	defer mgr.Close()
	mgr.StartAll()
	mgr.Wait()

	sts := mgr.Statuses()
	if len(sts) != 1 || sts[0].State != StateRunning || sts[0].Kind != "remote" || sts[0].Tools != 1 {
		t.Fatalf("status = %+v", sts)
	}
	if gotAuth != "Bearer test" {
		t.Errorf("headers not sent: %q", gotAuth)
	}

	var echo tool.Tool
	for _, tl := range mgr.Tools() {
		if tl.Name() == "remote_echo" {
			echo = tl
		}
	}
	if echo == nil {
		t.Fatalf("tools = %v", names(mgr.Tools()))
	}
	res, err := echo.Run(tool.Context{Ctx: context.Background()}, json.RawMessage(`{"text":"over http"}`))
	if err != nil || res.Output != "over http" {
		t.Fatalf("echo = %+v, %v", res, err)
	}
}

// A stdio server that exits mid-session is reported lost and its tools go.
func TestStdioServerExitLost(t *testing.T) {
	mgr := New(map[string]config.MCPServer{
		"fake": {Command: []string{fakeserverBin(t)}, Environment: map[string]string{"FAKE_EXIT_AFTER": "1"}},
	}, Options{})
	defer mgr.Close()
	mgr.StartAll()
	mgr.Wait()
	var echo tool.Tool
	for _, tl := range mgr.Tools() {
		if tl.Name() == "fake_echo" {
			echo = tl
		}
	}
	if echo == nil {
		t.Fatalf("tools = %v", names(mgr.Tools()))
	}
	if _, err := echo.Run(tool.Context{Ctx: context.Background()}, json.RawMessage(`{"text":"x"}`)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		st := mgr.Statuses()[0]
		return st.State == StateFailed && st.Reason == "connection lost"
	})
	if len(mgr.Tools()) != 0 {
		t.Fatal("tools of an exited server still offered")
	}
}

// Server stderr lands in <LogDir>/<server>.log; a failed start names its
// last stderr line.
func TestStderrToLog(t *testing.T) {
	dir := t.TempDir()
	mgr := New(map[string]config.MCPServer{
		"fake": {Command: []string{fakeserverBin(t)}, Environment: map[string]string{"FAKE_STDERR": "hello from stderr"}},
		"dies": {Command: []string{fakeserverBin(t)}, Environment: map[string]string{"FAKE_DIE": "missing API key"}},
	}, Options{LogDir: dir})
	defer mgr.Close()
	mgr.StartAll()
	mgr.Wait()
	waitFor(t, func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "fake.log"))
		return strings.Contains(string(b), "hello from stderr")
	})
	for _, st := range mgr.Statuses() {
		if st.Name == "dies" && (st.State != StateFailed || !strings.Contains(st.Reason, "missing API key")) {
			t.Errorf("dies = %+v", st)
		}
	}
}
