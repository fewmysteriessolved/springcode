package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func okMock(t *testing.T) *testutil.MockServer {
	return testutil.NewMock(t,
		[]string{`{"choices":[{"delta":{"content":"ok"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"})
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A bad model in the project doesn't stop startup: it is noted, and the model
// of the files before counts.
func TestNotesOnStderrInPrint(t *testing.T) {
	bin := build(t)
	mock := okMock(t)
	root := t.TempDir()
	dir := filepath.Join(root, "sub")
	put(t, filepath.Join(dir, "x"), "")
	put(t, filepath.Join(root, "opencode.json"), `{"model": 3, "mcp": {"m": 7}}`)
	stdout, stderr, code := runSpring(t, bin, dir, writeCfg(t, mock.URL), "--print", "hi")
	if code != 0 || strings.TrimSpace(stdout) != "ok" {
		t.Fatalf("exit %d, %q, %q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "opencode.json: skipped model: ") || !strings.Contains(stderr, "opencode.json: skipped mcp.m: ") ||
		strings.Count(stderr, "\n") != 2 {
		t.Errorf("stderr = %q", stderr)
	}
}

// Notes also say why startup failed; a bad model alone falls back.
func TestNotesBeforeConfigError(t *testing.T) {
	bin := build(t)
	cfg := filepath.Join(t.TempDir(), "opencode.json")
	put(t, cfg, `{"model": "p/m", "providers": {"p": 5}}`)
	_, stderr, code := runSpring(t, bin, t.TempDir(), cfg, "--print", "hi")
	if code != 2 || !strings.Contains(stderr, cfg+": skipped providers.p: ") || !strings.Contains(stderr, `unknown provider "p"`) {
		t.Errorf("exit %d, %q", code, stderr)
	}
	mock := okMock(t)
	cfg = writeCfg(t, mock.URL)
	b, _ := os.ReadFile(cfg)
	put(t, cfg, strings.Replace(string(b), `"mock/m"`, `[1]`, 1))
	if _, stderr, code = runSpring(t, bin, t.TempDir(), cfg, "--print", "hi"); code != 0 || !strings.Contains(stderr, "skipped model") {
		t.Errorf("fallback: exit %d, %q", code, stderr)
	}
}

func TestVariantFlag(t *testing.T) {
	bin := build(t)
	mock := okMock(t)
	_, stderr, code := runSpring(t, bin, t.TempDir(), writeCfg(t, mock.URL), "-m", "mock/m#high", "--print", "hi")
	if code != 0 || stderr != "model variant \"high\" is not applied yet\n" {
		t.Fatalf("exit %d, %q", code, stderr)
	}
	if r := string(mock.Requests()[0]); !strings.Contains(r, `"model":"m"`) || strings.Contains(r, "high") {
		t.Errorf("request %s", r)
	}
}

// Nearest parent config and the skills of parent folders reach the app.
func TestParentConfigAndSkills(t *testing.T) {
	bin := build(t)
	mock := okMock(t)
	root := t.TempDir()
	dir := filepath.Join(root, "a", "b")
	put(t, filepath.Join(dir, "x"), "")
	b, _ := os.ReadFile(writeCfg(t, mock.URL))
	put(t, filepath.Join(root, "opencode.jsonc"), string(b))
	put(t, filepath.Join(root, ".opencode", "skills", "s", "SKILL.md"), "---\nname: upskill\ndescription: parent skill\n---\nx\n")
	_, stderr, code := runSpring(t, bin, dir, filepath.Join(root, "none.json"), "--print", "hi")
	if code != 0 {
		t.Fatalf("exit %d, %q", code, stderr)
	}
	if !strings.Contains(string(mock.Requests()[0]), "upskill") {
		t.Error("parent skill not offered")
	}
}

func TestFileRefInRuleExit2(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	put(t, filepath.Join(dir, "opencode.json"), "{\n\"permission\": {\"read\": {\"{file:nope}\": \"deny\"}}}")
	_, stderr, code := runSpring(t, bin, dir, writeCfg(t, "http://127.0.0.1:0"), "--print", "hi")
	if code != 2 || !strings.Contains(stderr, "opencode.json:2: permission.read.{file:nope}: cannot read nope") {
		t.Errorf("exit %d, %q", code, stderr)
	}
}
