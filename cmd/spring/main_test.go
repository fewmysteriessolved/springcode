package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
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
	cmd.Env = append(append(os.Environ(), env...), "HOME="+home, "XDG_DATA_HOME="+filepath.Join(home, "data"))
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

func TestProviderErrorExit1(t *testing.T) {
	bin := build(t)
	mock := testutil.NewMock(t) // no script: every request gets a 500
	_, stderr, code := runSpring(t, bin, t.TempDir(), writeCfg(t, mock.URL), "--print", "hi")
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
