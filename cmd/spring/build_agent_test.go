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

// buildAgentCfg is a config with two models and an agents.build block.
func buildAgentCfg(t *testing.T, baseURL, agent string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "opencode.jsonc")
	body := `{
  "model": "mock/m",
  "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "name": "Mock",
    "options": {"baseURL": "` + baseURL + `", "apiKey": "k"},
    "models": {"m": {"name": "M"}, "m2": {"name": "M2"}}}},
  "agents": {"build": ` + agent + `}
}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

type sentRequest struct {
	Model       string   `json:"model"`
	Temperature *float64 `json:"temperature"`
	Messages    []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	} `json:"messages"`
}

func shellThenDone(t *testing.T) *testutil.MockServer {
	t.Helper()
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": "shell", "arguments": `{"command":"rm x"}`}}}}}}})
	return testutil.NewMock(t,
		[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
		[]string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"},
	)
}

func requests(t *testing.T, m *testutil.MockServer) []sentRequest {
	t.Helper()
	var out []sentRequest
	for _, b := range m.Requests() {
		var r sentRequest
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// The rules, prompt, temperature and model of agents.build reach the request.
func TestPrintBuildAgent(t *testing.T) {
	bin := build(t)
	mock := shellThenDone(t)
	cfg := buildAgentCfg(t, mock.URL, `{"prompt": "BUILDPROMPT", "temperature": 0.4, "model": "mock/m2",
		"permission": {"bash": {"rm *": "deny"}}}`)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := runSpring(t, bin, dir, cfg, "--print", "go"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	reqs := requests(t, mock)
	if len(reqs) != 2 {
		t.Fatalf("%d requests", len(reqs))
	}
	r := reqs[0]
	if r.Model != "m2" || r.Temperature == nil || *r.Temperature != 0.4 || !strings.HasSuffix(r.Messages[0].Content, "BUILDPROMPT") {
		t.Errorf("request %+v", r)
	}
	last := reqs[1].Messages[len(reqs[1].Messages)-1]
	if last.Role != "tool" || last.Content != "denied by config" {
		t.Errorf("last message %+v", last)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err != nil {
		t.Error("the file was removed")
	}
}

func TestFlagBeatsBuildModel(t *testing.T) {
	bin := build(t)
	mock := testutil.NewMock(t, []string{`{"choices":[{"delta":{"content":"ok"}}]}`, "[DONE]"})
	cfg := buildAgentCfg(t, mock.URL, `{"model": "mock/m2"}`)
	if _, stderr, code := runSpring(t, bin, t.TempDir(), cfg, "-m", "mock/m", "--print", "go"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if reqs := requests(t, mock); len(reqs) != 1 || reqs[0].Model != "m" {
		t.Errorf("%+v", reqs)
	}
}

// A malformed rule in an agent stops startup, naming file and key.
func TestBadAgentRuleExit2(t *testing.T) {
	bin := build(t)
	cfg := buildAgentCfg(t, "http://127.0.0.1:1", `{"permission": {"bash": "maybe"}}`)
	_, stderr, code := runSpring(t, bin, t.TempDir(), cfg, "--print", "hi")
	if code != 2 || !strings.HasPrefix(stderr, cfg+":") || !strings.Contains(stderr, "agents.build.permission.bash: ") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}

// With agents.build denying shell, a sub-agent still starts from the plain
// config rules, in --print too.
func TestPrintSubagentIgnoresBuildRules(t *testing.T) {
	bin := build(t)
	var mu sync.Mutex
	var child []string
	parentN := 0
	sse := func(w http.ResponseWriter, payloads ...string) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, p := range payloads {
			fmt.Fprintf(w, "data: %s\n\n", p)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
	toolCall := func(name, args string) string {
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
			"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
				"function": map[string]any{"name": name, "arguments": args}}}}}}})
		return string(b)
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
			child = append(child, string(body))
			if len(child) == 1 {
				sse(w, toolCall("shell", `{"command":"echo child-ran-it"}`))
				return
			}
			sse(w, `{"choices":[{"delta":{"content":"child-end"}}]}`, stop)
			return
		}
		parentN++
		if parentN == 1 {
			sse(w, toolCall("subagent", `{"agent":"muse","description":"d","prompt":"go"}`))
			return
		}
		sse(w, `{"choices":[{"delta":{"content":"parent-done"}}]}`, stop)
	}))
	defer srv.Close()
	cfg := filepath.Join(t.TempDir(), "opencode.jsonc")
	body := `{"model": "mock/m1",
  "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "name": "Mock",
    "options": {"baseURL": "` + srv.URL + `", "apiKey": "k"},
    "models": {"m1": {"name": "M1"}, "m2": {"name": "M2"}}}},
  "agents": {"build": {"permission": {"bash": "deny"}},
    "muse": {"description": "d", "mode": "subagent", "model": "mock/m2"}}
}`
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := runSpring(t, bin, t.TempDir(), cfg, "--print", "go"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(child) != 2 || !strings.Contains(child[1], "child-ran-it") || strings.Contains(child[1], "denied by config") {
		t.Fatalf("the sub-agent's shell call: %v", child)
	}
}

// I4: nothing a reference gave is in a startup error.
func TestStartupErrorsHideReferences(t *testing.T) {
	bin := build(t)
	cfg := buildAgentCfg(t, "http://127.0.0.1:1", `{"model": "{env:SPRING_TEST_MODEL}"}`)
	_, stderr, code := runSpringEnv(t, bin, t.TempDir(), []string{"OPENCODE_CONFIG=" + cfg, "SPRING_TEST_MODEL=secretprov/secretmodel"}, "--print", "hi")
	if code != 2 || strings.Contains(stderr, "secret") || !strings.Contains(stderr, "{env:SPRING_TEST_MODEL}") || !strings.Contains(stderr, "build") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
	// A provider package from a reference.
	p := filepath.Join(t.TempDir(), "opencode.jsonc")
	body := `{"model": "mock/m", "provider": {"mock": {"npm": "{env:SPRING_TEST_PKG}", "models": {"m": {}}}}}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code = runSpringEnv(t, bin, t.TempDir(), []string{"OPENCODE_CONFIG=" + p, "SPRING_TEST_PKG=secretpkg"}, "--print", "hi")
	if code != 2 || strings.Contains(stderr, "secretpkg") || !strings.Contains(stderr, "not supported") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}
