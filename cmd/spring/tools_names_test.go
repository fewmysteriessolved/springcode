package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func toolNamesOf(t *testing.T, body []byte) []string {
	t.Helper()
	var r struct {
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, x := range r.Tools {
		out = append(out, x.Function.Name)
	}
	return out
}

func offeredAny(names []string, bad ...string) string {
	for _, n := range names {
		for _, b := range bad {
			if n == b {
				return n
			}
		}
	}
	return ""
}

// agents.build with tools {bash: false, write: false}: shell, edit and write
// are not offered in --print, and a call to shell anyway does not run.
func TestPrintBuildToolsOpencodeNames(t *testing.T) {
	bin := build(t)
	mock := testutil.NewMock(t, []string{`{"choices":[{"delta":{"content":"ok"}}]}`, "[DONE]"})
	cfg := buildAgentCfg(t, mock.URL, `{"tools": {"bash": false, "write": false}}`)
	if _, stderr, code := runSpring(t, bin, t.TempDir(), cfg, "--print", "go"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	reqs := mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("%d requests", len(reqs))
	}
	names := toolNamesOf(t, reqs[0])
	if bad := offeredAny(names, "shell", "edit", "write"); bad != "" || len(names) == 0 {
		t.Errorf("tools offered: %v", names)
	}
}

// A sub-agent with the same tools map is not offered them either.
func TestPrintSubagentToolsOpencodeNames(t *testing.T) {
	bin := build(t)
	scDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(scDir, "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	spCfg := filepath.Join(scDir, "springcode.jsonc")
	if err := os.WriteFile(spCfg, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	agentFile := "---\ndescription: d\nmode: subagent\nmodel: mock/m2\ntools:\n  bash: false\n  write: false\n---\nYou answer.\n"
	if err := os.WriteFile(filepath.Join(scDir, "agents", "muse.md"), []byte(agentFile), 0o644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var child [][]string
	parentN := 0
	sse := func(w http.ResponseWriter, payloads ...string) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, p := range payloads {
			fmt.Fprintf(w, "data: %s\n\n", p)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
	stop := `{"choices":[{"delta":{},"finish_reason":"stop"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/chat/completions" {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		if req.Model == "m2" {
			child = append(child, toolNamesOf(t, body))
			sse(w, `{"choices":[{"delta":{"content":"child-end"}}]}`, stop)
			return
		}
		parentN++
		if parentN == 1 {
			call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
				"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
					"function": map[string]any{"name": "subagent", "arguments": `{"agent":"muse","description":"d","prompt":"go"}`}}}}}}})
			sse(w, string(call))
			return
		}
		sse(w, `{"choices":[{"delta":{"content":"parent-done"}}]}`, stop)
	}))
	defer srv.Close()
	cfg := filepath.Join(t.TempDir(), "opencode.jsonc")
	body := `{"model": "mock/m1", "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "name": "Mock",
    "options": {"baseURL": "` + srv.URL + `", "apiKey": "k"},
    "models": {"m1": {"name": "M1"}, "m2": {"name": "M2"}}}}}`
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := runSpringEnv(t, bin, t.TempDir(),
		[]string{"OPENCODE_CONFIG=" + cfg, "SPRINGCODE_CONFIG=" + spCfg}, "--print", "go")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(child) != 1 || len(child[0]) == 0 {
		t.Fatalf("child requests %v", child)
	}
	if bad := offeredAny(child[0], "shell", "edit", "write", "subagent"); bad != "" {
		t.Errorf("sub-agent offered %q: %v", bad, child[0])
	}
	if !strings.Contains(strings.Join(child[0], ","), "read") {
		t.Errorf("read missing: %v", child[0])
	}
}
