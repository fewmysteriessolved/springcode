package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func build(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "spring")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	return bin
}

// runSpring runs the binary in dir with an isolated home and data dir.
func runSpring(t *testing.T, bin, dir, cfg string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	return runSpringEnv(t, bin, dir, []string{"OPENCODE_CONFIG=" + cfg}, args...)
}

func runSpringEnv(t *testing.T, bin, dir string, env []string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	home := t.TempDir()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "SPRINGCODE_CONFIG="+filepath.Join(home, "springcode.jsonc"))
	cmd.Env = append(cmd.Env, env...)
	if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "HOME=") }) {
		cmd.Env = append(cmd.Env, "HOME="+home)
	}
	if !slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "XDG_DATA_HOME=") }) {
		cmd.Env = append(cmd.Env, "XDG_DATA_HOME="+filepath.Join(home, "data"))
	}
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), e.String(), code
}

func writeCfg(t *testing.T, baseURL string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "opencode.jsonc")
	body := `{
  // mock provider
  "model": "mock/m",
  "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "name": "Mock",
    "options": {"baseURL": "` + baseURL + `", "apiKey": "k"},
    "models": {"m": {"name": "M", "limit": {"context": 8000}}}}}
}`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPrintEndToEnd(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello-from-a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args, _ := json.Marshal(map[string]string{"path": "a.txt"})
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": "read", "arguments": string(args)}}}}}}})
	mock := testutil.NewMock(t,
		[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
		[]string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"},
	)
	stdout, stderr, code := runSpring(t, bin, dir, writeCfg(t, mock.URL), "--print", "read a.txt")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if strings.TrimSpace(stdout) != "done" {
		t.Errorf("stdout = %q", stdout)
	}
	if !strings.Contains(stderr, "read") {
		t.Errorf("stderr = %q, want a read row", stderr)
	}
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("got %d requests, want 2", len(reqs))
	}
	if !strings.Contains(string(reqs[1]), "hello-from-a") {
		t.Errorf("second request lacks file contents: %s", reqs[1])
	}
}

// fakeserverBin builds the mcp package's fake stdio server for e2e tests.
func fakeserverBin(t *testing.T) string {
	t.Helper()
	src := filepath.Join("..", "..", "internal", "mcp", "testdata", "fakeserver", "main.go")
	bin := filepath.Join(t.TempDir(), "fakeserver")
	if out, err := exec.Command("go", "build", "-o", bin, src).CombinedOutput(); err != nil {
		t.Fatalf("building fakeserver: %v\n%s", err, out)
	}
	return bin
}

// TestPrintMCPTool runs the real binary in --print mode against a real MCP
// subprocess: the model calls fake_echo, which is allowed by config, and its
// result must reach the second request.
func TestPrintMCPTool(t *testing.T) {
	bin := build(t)
	fs := fakeserverBin(t)
	args, _ := json.Marshal(map[string]string{"text": "print-mode"})
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": "fake_echo", "arguments": string(args)}}}}}}})
	mock := testutil.NewMock(t,
		[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
		[]string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"},
	)
	cfg := filepath.Join(t.TempDir(), "opencode.jsonc")
	body := `{
  "model": "mock/m",
  "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "name": "Mock",
    "options": {"baseURL": "` + mock.URL + `", "apiKey": "k"},
    "models": {"m": {"name": "M", "limit": {"context": 8000}}}}},
  "permission": {"fake_echo": "allow"},
  "mcp": {"fake": {"type": "local", "command": ["` + fs + `"]}}
}`
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runSpring(t, bin, t.TempDir(), cfg, "--print", "echo it")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if strings.TrimSpace(stdout) != "done" {
		t.Errorf("stdout = %q", stdout)
	}
	if !strings.Contains(stderr, "fake_echo") || !strings.Contains(stderr, "print-mode") {
		t.Errorf("stderr = %q, want a fake_echo row with the echoed text", stderr)
	}
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("got %d requests, want 2", len(reqs))
	}
	if !strings.Contains(string(reqs[1]), "print-mode") {
		t.Errorf("second request lacks the MCP result: %s", reqs[1])
	}
}

func TestBadConfigExit2(t *testing.T) {
	bin := build(t)
	p := filepath.Join(t.TempDir(), "opencode.jsonc")
	if err := os.WriteFile(p, []byte("{\n  \"model\": \n  \"x\" \"y\"\n}"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := runSpring(t, bin, t.TempDir(), p, "--print", "hi")
	if code != 2 {
		t.Fatalf("exit %d, want 2 (stderr %q)", code, stderr)
	}
	if !regexp.MustCompile(`^.*opencode.jsonc:\d+: `).MatchString(stderr) {
		t.Errorf("stderr = %q", stderr)
	}
}

func TestMalformedRuleExit2(t *testing.T) {
	bin := build(t)
	p := filepath.Join(t.TempDir(), "opencode.jsonc")
	if err := os.WriteFile(p, []byte("{\n  \"permission\": {\"bash\": {\"rm *\": \"dney\"}}\n}"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, code := runSpring(t, bin, t.TempDir(), p, "--print", "hi")
	if code != 2 {
		t.Fatalf("exit %d, want 2 (stderr %q)", code, stderr)
	}
	if !strings.HasPrefix(stderr, p+":2: permission.bash.rm *: ") || strings.Count(stderr, "\n") != 1 {
		t.Errorf("stderr = %q", stderr)
	}
}

// A deny from the permissions list stops the command and tells the model.
func TestPrintDenyRule(t *testing.T) {
	bin := build(t)
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": "shell", "arguments": `{"command":"rm x"}`}}}}}}})
	mock := testutil.NewMock(t,
		[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
		[]string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"},
	)
	cfg := writeCfg(t, mock.URL)
	b, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	body := strings.Replace(string(b), "{", `{"permissions": [{"action": "shell", "resource": "rm *", "effect": "deny"}],`, 1)
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := runSpring(t, bin, dir, cfg, "--print", "go"); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	reqs := mock.Requests()
	if len(reqs) != 2 {
		t.Fatalf("got %d requests, want 2", len(reqs))
	}
	var second struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(reqs[1], &second); err != nil {
		t.Fatal(err)
	}
	if m := second.Messages[len(second.Messages)-1]; m.Role != "tool" || m.Content != "denied by config" {
		t.Errorf("last message = %+v", m)
	}
	if _, err := os.Stat(filepath.Join(dir, "x")); err != nil {
		t.Error("the file was removed")
	}
}

func TestProviderErrorExit1(t *testing.T) {
	bin := build(t)
	// A 4xx is not retried (a 500 would be, for about a minute and a half).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	_, stderr, code := runSpring(t, bin, t.TempDir(), writeCfg(t, srv.URL), "--print", "hi")
	if code != 1 {
		t.Fatalf("exit %d, want 1 (stderr %q)", code, stderr)
	}
	if strings.Count(strings.TrimSpace(stderr), "\n") != 0 {
		t.Errorf("want a one-line message, got %q", stderr)
	}
}

func TestConfigSourceFlag(t *testing.T) {
	bin := build(t)
	mock := testutil.NewMock(t,
		[]string{`{"choices":[{"delta":{"content":"ok"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"},
	)
	// The opencode file is broken for this run: springcode source must not read it.
	oc := filepath.Join(t.TempDir(), "opencode.jsonc")
	if err := os.WriteFile(oc, []byte(`{"model": "nope/none"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	sp := filepath.Join(t.TempDir(), "springcode.jsonc")
	body := `{
  "model": "mock/m",
  "providers": {"mock": {"package": "@ai-sdk/openai-compatible", "name": "Mock",
    "settings": {"baseURL": "` + mock.URL + `", "apiKey": "k"},
    "models": {"m": {"limit": {"context": 8000}}}}}
}`
	if err := os.WriteFile(sp, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{"OPENCODE_CONFIG=" + oc, "SPRINGCODE_CONFIG=" + sp}
	stdout, stderr, code := runSpringEnv(t, bin, t.TempDir(), env, "--config-source", "springcode", "--print", "hi")
	if code != 0 || strings.TrimSpace(stdout) != "ok" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	// An invalid flag value is a config error.
	_, stderr, code = runSpringEnv(t, bin, t.TempDir(), env, "--config-source", "bogus", "--print", "hi")
	if code != 2 {
		t.Fatalf("bad flag: exit %d, stderr %q", code, stderr)
	}
}

func TestVersionFlag(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"-version"}, &out, &errb); code != exitOK {
		t.Fatalf("exit %d (stderr %q)", code, errb.String())
	}
	if got := out.String(); got != "spring dev\n" {
		t.Errorf("stdout = %q, want %q", got, "spring dev\n")
	}
}

// TestPrintSubagentEndToEnd: the main model calls the subagent tool, the
// sub-agent answers on its own model, and --print waits for it and answers
// the background result before exiting.
func TestPrintSubagentEndToEnd(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	scDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(scDir, "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scDir, "springcode.jsonc"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	agentFile := "---\ndescription: Answers small questions\nmode: subagent\nmodel: mock/m2\n---\nYou answer briefly.\n"
	if err := os.WriteFile(filepath.Join(scDir, "agents", "muse.md"), []byte(agentFile), 0o644); err != nil {
		t.Fatal(err)
	}

	// Requests are routed by model, because the child's request and the
	// parent's next one race.
	var mu sync.Mutex
	var parent, child []string
	parentN := 0
	sse := func(w http.ResponseWriter, payloads ...string) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, p := range payloads {
			fmt.Fprintf(w, "data: %s\n\n", p)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
	var probes []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/chat/completions" {
			// The LM Studio probe (GET /api/v1/models): not LM Studio.
			probes = append(probes, r.Method+" "+r.URL.Path)
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.Unmarshal(body, &req)
		stop := `{"choices":[{"delta":{},"finish_reason":"stop"}]}`
		if req.Model == "m2" {
			child = append(child, string(body))
			sse(w, `{"choices":[{"delta":{"content":"child-says-42"}}]}`, stop)
			return
		}
		parent = append(parent, string(body))
		parentN++
		if parentN == 1 {
			args, _ := json.Marshal(map[string]string{"agent": "muse", "description": "ask", "prompt": "what is the answer?"})
			call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
				"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
					"function": map[string]any{"name": "subagent", "arguments": string(args)}}}}}}})
			sse(w, string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
			return
		}
		sse(w, `{"choices":[{"delta":{"content":"parent-done"}}]}`, stop)
	}))
	defer srv.Close()

	cfg := filepath.Join(t.TempDir(), "opencode.jsonc")
	body := `{"model": "mock/m1",
  "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "name": "Mock",
    "options": {"baseURL": "` + srv.URL + `", "apiKey": "k"},
    "models": {"m1": {"name": "M1", "limit": {"context": 8000}}, "m2": {"name": "M2", "limit": {"context": 8000}}}}}
}`
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runSpringEnv(t, bin, dir,
		[]string{"OPENCODE_CONFIG=" + cfg, "SPRINGCODE_CONFIG=" + filepath.Join(scDir, "springcode.jsonc")},
		"--print", "ask muse")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(child) != 1 || !strings.Contains(child[0], "what is the answer?") {
		t.Fatalf("child requests = %d, want 1 with the prompt", len(child))
	}
	var req struct {
		Messages []struct {
			Role, Content string
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(parent[len(parent)-1]), &req); err != nil {
		t.Fatal(err)
	}
	if len(parent) < 2 || len(req.Messages) == 0 {
		t.Fatalf("parent made %d requests", len(parent))
	}
	if len(probes) == 0 {
		t.Error("the child's model was not checked for LM Studio")
	}
	for _, p := range probes {
		if p != "GET /api/v1/models" {
			t.Errorf("unexpected request %s", p)
		}
	}
	got := req.Messages[len(req.Messages)-1]
	re := regexp.MustCompile(`^<background-result agent="muse" id="[^"]+">child-says-42</background-result>$`)
	if got.Role != "user" || !re.MatchString(got.Content) {
		t.Fatalf("parent's last message = %+v, want the background result", got)
	}
	if !strings.Contains(stdout, "parent-done") {
		t.Errorf("stdout = %q", stdout)
	}
}
