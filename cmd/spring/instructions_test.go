package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func okScript() []string {
	return []string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"}
}

func TestPrintInstructions(t *testing.T) {
	bin := build(t)
	dir, cfgDir, sdir, home := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real // the process sees its folder without links
	}
	var auth atomic.Value
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization") + "|" + r.Header.Get("X-Api-Key"))
		if r.URL.Path == "/gone" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte("REMOTE-RULES"))
	}))
	defer remote.Close()

	mock := testutil.NewMock(t, okScript())
	cfg := filepath.Join(cfgDir, "opencode.jsonc")
	put(t, cfg, `{"model": "mock/m",
  "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "options": {"baseURL": "`+mock.URL+`", "apiKey": "SECRETKEY"},
  "models": {"m": {}}}},
  "instructions": ["extra/*.md", "`+remote.URL+`/doc?token=SECRETTOKEN", "`+remote.URL+`/gone?token=SECRETTOKEN"]}`)
	put(t, filepath.Join(cfgDir, "AGENTS.md"), "GLOBAL-RULES")
	put(t, filepath.Join(home, ".claude", "CLAUDE.md"), "CLAUDE-GLOBAL")
	put(t, filepath.Join(dir, "AGENTS.md"), "PROJECT-RULES")
	put(t, filepath.Join(dir, "extra", "x.md"), "EXTRA-RULES")

	stdout, stderr, code := runSpringEnv(t, bin, dir, []string{
		"OPENCODE_CONFIG=" + cfg, "SPRINGCODE_CONFIG=" + filepath.Join(sdir, "springcode.jsonc"),
		"HOME=" + home, "XDG_DATA_HOME=" + filepath.Join(home, "data")}, "--print", "hi")
	if code != 0 || strings.TrimSpace(stdout) != "done" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	body := string(mock.Requests()[0])
	last := -1
	for _, want := range []string{
		"Instructions from: " + filepath.Join(cfgDir, "AGENTS.md") + `\nGLOBAL-RULES`,
		"Instructions from: " + filepath.Join(dir, "AGENTS.md") + `\nPROJECT-RULES`,
		"Instructions from: " + filepath.Join(dir, "extra", "x.md") + `\nEXTRA-RULES`,
		"Instructions from: " + remote.URL + `/doc\nREMOTE-RULES`,
	} {
		i := strings.Index(body, want)
		if i < 0 || i < last {
			t.Fatalf("%q missing or out of order (%d, after %d) in\n%.1500s", want, i, last, body)
		}
		last = i
	}
	if strings.Contains(body, "CLAUDE-GLOBAL") || strings.Contains(body, "SECRETTOKEN") {
		t.Fatalf("global CLAUDE.md read next to a global AGENTS.md, or a query shown:\n%s", body)
	}
	if got := auth.Load(); got != "|" {
		t.Fatalf("the URL got credentials: %v", got)
	}
	if !strings.Contains(stderr, "/gone") || !strings.Contains(stderr, "404") || strings.Contains(stderr, "SECRET") {
		t.Fatalf("stderr %q", stderr)
	}
}

// No instruction file anywhere: the request has nothing of them.
func TestPrintNoInstructions(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	mock := testutil.NewMock(t, okScript())
	_, stderr, code := runSpring(t, bin, dir, writeCfg(t, mock.URL), "--print", "hi")
	if code != 0 || stderr != "" {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if body := string(mock.Requests()[0]); strings.Contains(body, "Instructions from") {
		t.Fatal(body)
	}
}

func TestConfigSourceInstructions(t *testing.T) {
	bin := build(t)
	dir, ocDir, spDir, home := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	put(t, filepath.Join(ocDir, "AGENTS.md"), "OPENCODE-GLOBAL")
	put(t, filepath.Join(spDir, "AGENTS.md"), "SPRINGCODE-GLOBAL")
	put(t, filepath.Join(home, ".claude", "CLAUDE.md"), "CLAUDE-GLOBAL")
	for _, c := range []struct {
		source string
		want   string
		not    []string
	}{
		{"both", "SPRINGCODE-GLOBAL", []string{"OPENCODE-GLOBAL", "CLAUDE-GLOBAL"}},
		{"opencode", "OPENCODE-GLOBAL", []string{"SPRINGCODE-GLOBAL", "CLAUDE-GLOBAL"}},
		{"springcode", "SPRINGCODE-GLOBAL", []string{"OPENCODE-GLOBAL", "CLAUDE-GLOBAL"}},
	} {
		mock := testutil.NewMock(t, okScript())
		cfg := filepath.Join(ocDir, "opencode.jsonc")
		put(t, cfg, `{"model": "mock/m", "provider": {"mock": {"npm": "@ai-sdk/openai-compatible",
  "options": {"baseURL": "`+mock.URL+`", "apiKey": "k"}, "models": {"m": {}}}}}`)
		put(t, filepath.Join(spDir, "springcode.jsonc"), `{"providers": {"mock": {"package": "@ai-sdk/openai-compatible",
  "settings": {"baseURL": "`+mock.URL+`", "apiKey": "k"}, "models": {"m": {}}}}}`)
		_, stderr, code := runSpringEnv(t, bin, dir, []string{"OPENCODE_CONFIG=" + cfg,
			"SPRINGCODE_CONFIG=" + filepath.Join(spDir, "springcode.jsonc"), "HOME=" + home}, "--config-source", c.source, "--print", "hi")
		if code != 0 {
			t.Fatalf("%s: exit %d, stderr %q", c.source, code, stderr)
		}
		body := string(mock.Requests()[0])
		if !strings.Contains(body, c.want) {
			t.Errorf("%s: no %s in %.1000s", c.source, c.want, body)
		}
		for _, n := range c.not {
			if strings.Contains(body, n) {
				t.Errorf("%s: %s read", c.source, n)
			}
		}
	}
	// With neither global file, ~/.claude/CLAUDE.md stands in, whatever the source.
	empty := t.TempDir()
	for _, source := range []string{"opencode", "springcode"} {
		mock := testutil.NewMock(t, okScript())
		cfg := filepath.Join(empty, "opencode.jsonc")
		put(t, cfg, `{"model": "mock/m", "provider": {"mock": {"npm": "@ai-sdk/openai-compatible",
  "options": {"baseURL": "`+mock.URL+`", "apiKey": "k"}, "models": {"m": {}}}}}`)
		put(t, filepath.Join(empty, "springcode.jsonc"), `{"providers": {"mock": {"package": "@ai-sdk/openai-compatible",
  "settings": {"baseURL": "`+mock.URL+`", "apiKey": "k"}, "models": {"m": {}}}}}`)
		_, stderr, code := runSpringEnv(t, bin, dir, []string{"OPENCODE_CONFIG=" + cfg,
			"SPRINGCODE_CONFIG=" + filepath.Join(empty, "springcode.jsonc"), "HOME=" + home}, "--config-source", source, "--print", "hi")
		if code != 0 || !strings.Contains(string(mock.Requests()[0]), "CLAUDE-GLOBAL") {
			t.Errorf("%s: exit %d, stderr %q", source, code, stderr)
		}
	}
}
