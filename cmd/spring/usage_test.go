package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/usage"
)

func readUsage(t *testing.T, data string) []usage.Entry {
	t.Helper()
	es, err := usage.Open(filepath.Join(data, "springcode")).Read(time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return es
}

func TestPrintRecordsUsage(t *testing.T) {
	bin := build(t)
	dir, data := t.TempDir(), t.TempDir()
	mock := testutil.NewMock(t, []string{
		`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":77,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":50}}}`, "[DONE]"})
	_, stderr, code := runSpringEnv(t, bin, dir,
		[]string{"OPENCODE_CONFIG=" + writeCfg(t, mock.URL), "XDG_DATA_HOME=" + data}, "--print", "say TOPSECRET")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	es := readUsage(t, data)
	if len(es) != 1 {
		t.Fatalf("entries = %+v", es)
	}
	e := es[0]
	if e.Model != "mock/m" || e.Kind != "print" || e.Input != 77 || e.Output != 5 || e.Cached != 50 || e.Estimated {
		t.Fatalf("entry = %+v", e)
	}
	if e.Session == "" || filepath.Base(e.Project) != filepath.Base(dir) {
		t.Fatalf("project %q session %q", e.Project, e.Session)
	}
	if b, _ := os.ReadFile(filepath.Join(data, "springcode", "usage.jsonl")); strings.Contains(string(b), "TOPSECRET") {
		t.Fatal("prompt in the log")
	}
}

func TestPrintUsageFailureNoteOnce(t *testing.T) {
	bin := build(t)
	dir, data := t.TempDir(), t.TempDir()
	// A folder where the file should be: every append fails.
	if err := os.MkdirAll(filepath.Join(data, "springcode", "usage.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	ok := []string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"}
	mock := testutil.NewMock(t, ok)
	stdout, stderr, code := runSpringEnv(t, bin, dir,
		[]string{"OPENCODE_CONFIG=" + writeCfg(t, mock.URL), "XDG_DATA_HOME=" + data}, "--print", "hi")
	if code != 0 || strings.TrimSpace(stdout) != "done" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if n := strings.Count(stderr, "usage log"); n != 1 {
		t.Fatalf("notes = %d in %q", n, stderr)
	}
}

// TestPrintExitKeepsEveryEntry: when --print ends, the last request's entry
// is on disk, also when the server's final events come right before the exit.
func TestPrintExitKeepsEveryEntry(t *testing.T) {
	bin := build(t)
	dir, data := t.TempDir(), t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"done\"}}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
		fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":9,\"completion_tokens\":3}}\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()
	for i := 0; i < 5; i++ {
		if _, stderr, code := runSpringEnv(t, bin, dir,
			[]string{"OPENCODE_CONFIG=" + writeCfg(t, srv.URL), "XDG_DATA_HOME=" + data}, "--print", "hi"); code != 0 {
			t.Fatalf("exit %d, stderr %q", code, stderr)
		}
	}
	if es := readUsage(t, data); len(es) != 5 {
		t.Fatalf("entries = %d, want 5", len(es))
	}
}

func TestPrintSubagentUsage(t *testing.T) {
	bin := build(t)
	dir, data, scDir := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(scDir, "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scDir, "springcode.jsonc"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	agentFile := "---\ndescription: Answers small questions\nmode: subagent\nmodel: mock/m2#fast\n---\nYou answer briefly.\n"
	if err := os.WriteFile(filepath.Join(scDir, "agents", "muse.md"), []byte(agentFile), 0o644); err != nil {
		t.Fatal(err)
	}
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		w.Header().Set("Content-Type", "text/event-stream")
		stop := `{"choices":[{"delta":{},"finish_reason":"stop"}]}`
		if req.Model == "m2" {
			fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: %s\n\ndata: [DONE]\n\n", `{"choices":[{"delta":{"content":"child"}}]}`, stop,
				`{"choices":[],"usage":{"prompt_tokens":11,"completion_tokens":2}}`)
			return
		}
		n++
		if n == 1 {
			args, _ := json.Marshal(map[string]string{"agent": "muse", "description": "ask", "prompt": "q"})
			call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
				"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
					"function": map[string]any{"name": "subagent", "arguments": string(args)}}}}}}})
			fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", call, `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			return
		}
		fmt.Fprintf(w, "data: %s\n\ndata: %s\n\ndata: [DONE]\n\n", `{"choices":[{"delta":{"content":"parent"}}]}`, stop)
	}))
	defer srv.Close()
	cfg := filepath.Join(t.TempDir(), "opencode.jsonc")
	body := `{"model": "mock/m1", "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "name": "Mock",
    "options": {"baseURL": "` + srv.URL + `", "apiKey": "k"},
    "models": {"m1": {"name": "M1", "limit": {"context": 8000}}, "m2": {"name": "M2", "limit": {"context": 8000}}}}}}`
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := runSpringEnv(t, bin, dir, []string{"OPENCODE_CONFIG=" + cfg, "XDG_DATA_HOME=" + data,
		"SPRINGCODE_CONFIG=" + filepath.Join(scDir, "springcode.jsonc")}, "--print", "ask muse")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	got := map[string]int{}
	for _, e := range readUsage(t, data) {
		got[e.Kind+" "+e.Model]++
	}
	want := map[string]int{"print mock/m1": 3, "sub mock/m2": 1}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("entries = %v, want %v", got, want)
	}
}

// TestSignalMidStreamRecords: the server answers 200 and streams a delta; the
// process gets a signal. The entry is on disk and the exit code says which.
func TestSignalMidStreamRecords(t *testing.T) {
	bin := build(t)
	for _, c := range []struct {
		sig  syscall.Signal
		code int
	}{{syscall.SIGINT, 130}, {syscall.SIGTERM, 143}} {
		dir, data := t.TempDir(), t.TempDir()
		started := make(chan struct{}, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"12345678\"}}]}\n\n")
			w.(http.Flusher).Flush()
			started <- struct{}{}
			<-r.Context().Done()
		}))
		home := t.TempDir()
		cmd := exec.Command(bin, "--print", "hi")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "OPENCODE_CONFIG="+writeCfg(t, srv.URL), "HOME="+home,
			"SPRINGCODE_CONFIG="+filepath.Join(home, "springcode.jsonc"), "XDG_DATA_HOME="+data)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-started:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatal("request never started")
		}
		time.Sleep(50 * time.Millisecond) // the delta reaches the agent
		_ = cmd.Process.Signal(c.sig)
		var err error
		select {
		case err = <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("%v: process did not exit", c.sig)
		}
		srv.Close()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		if code != c.code {
			t.Errorf("%v: exit %d, want %d", c.sig, code, c.code)
		}
		es := readUsage(t, data)
		if len(es) != 1 || es[0].Kind != "print" || es[0].Output != 2 || !es[0].Estimated {
			t.Errorf("%v: entries = %+v", c.sig, es)
		}
	}
}
