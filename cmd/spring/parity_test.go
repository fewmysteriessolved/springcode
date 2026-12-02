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
)

// The nine cases that failed on 2026-11-30 (spec, "Cases that failed"), each
// run through the built binary with --print against a scripted server. Every
// subtest checks what the model was sent or got back, not only that startup
// succeeded.

type call struct{ name, args string }

// psrv is a server that records each request's body and Authorization header
// and answers through reply (called with the lock held).
type psrv struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
	auth   []string
}

func newPsrv(t *testing.T, reply func(n int, body string) []string) *psrv {
	t.Helper()
	s := &psrv{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost { // the window lookup is not a model request
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		defer s.mu.Unlock()
		n := len(s.bodies)
		s.bodies = append(s.bodies, string(b))
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "text/event-stream")
		for _, p := range reply(n, string(b)) {
			fmt.Fprintf(w, "data: %s\n\n", p)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(s.Close)
	return s
}

func toolCallSSE(c call) string {
	b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": c.name, "arguments": c.args}}}}}}})
	return string(b)
}

const (
	sseStop = `{"choices":[{"delta":{},"finish_reason":"stop"}]}`
	sseDone = `{"choices":[{"delta":{"content":"done"}}]}`
)

// seqServer answers request i with calls[i], then with "done".
func seqServer(t *testing.T, calls ...call) *psrv {
	return newPsrv(t, func(n int, _ string) []string {
		if n < len(calls) {
			return []string{toolCallSSE(calls[n])}
		}
		return []string{sseDone, sseStop}
	})
}

func (s *psrv) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.bodies...)
}

// first is the body of the first request; the test stops if there was none.
func (s *psrv) first(t *testing.T) string {
	t.Helper()
	reqs := s.requests()
	if len(reqs) == 0 {
		t.Fatal("no request reached the server")
	}
	return reqs[0]
}

// toolMessages are the contents of the tool messages in a request body.
func toolMessages(t *testing.T, body string) []string {
	t.Helper()
	var r struct {
		Messages []struct{ Role, Content string }
	}
	if err := json.Unmarshal([]byte(body), &r); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range r.Messages {
		if m.Role == "tool" {
			out = append(out, m.Content)
		}
	}
	return out
}

// lastTools are the tool messages the model had when it was asked last.
func (s *psrv) lastTools(t *testing.T) []string {
	reqs := s.requests()
	if len(reqs) == 0 {
		t.Fatal("no request reached the server")
	}
	return toolMessages(t, reqs[len(reqs)-1])
}

// parityCfg writes an opencode.jsonc with provider "mock" (models m, m2) in a
// fresh folder, with extra (more JSON members, or "") after the provider.
func parityCfg(t *testing.T, url, apiKey, extra string) string {
	t.Helper()
	dir := t.TempDir()
	if extra != "" {
		extra = ",\n" + extra
	}
	body := `{"model": "mock/m", "provider": {"mock": {"npm": "@ai-sdk/openai-compatible", "name": "Mock",
  "options": {"baseURL": "` + url + `", "apiKey": "` + apiKey + `"},
  "models": {"m": {"name": "M"}, "m2": {"name": "M2"}}}}` + extra + "}"
	put(t, filepath.Join(dir, "opencode.jsonc"), body)
	return filepath.Join(dir, "opencode.jsonc")
}

func mustExist(t *testing.T, path string, want bool) {
	t.Helper()
	if _, err := os.Stat(path); (err == nil) != want {
		t.Errorf("%s exists = %v, want %v", path, err == nil, want)
	}
}

func parityRun(t *testing.T, bin, dir, cfg string) (stderr string) {
	t.Helper()
	_, stderr, code := runSpring(t, bin, dir, cfg, "--print", "go")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	return stderr
}

func TestParityConfig(t *testing.T) {
	bin := build(t)

	// A rule form that denies "rm *": the denied call leaves the file and
	// tells the model; an allowed command still runs.
	denyRm := func(t *testing.T, projectCfg string) {
		srv := seqServer(t, call{"shell", `{"command":"rm x"}`}, call{"shell", `{"command":"echo ok > y"}`})
		dir := t.TempDir()
		put(t, filepath.Join(dir, "x"), "keep")
		put(t, filepath.Join(dir, "opencode.jsonc"), projectCfg)
		parityRun(t, bin, dir, parityCfg(t, srv.URL, "k", ""))
		if got := srv.lastTools(t); len(got) != 2 || got[0] != "denied by config" || got[1] == "denied by config" {
			t.Errorf("tool messages %q", got)
		}
		mustExist(t, filepath.Join(dir, "x"), true)
		mustExist(t, filepath.Join(dir, "y"), true)
	}

	t.Run("1 permissions list", func(t *testing.T) {
		denyRm(t, `{"permissions": [{"action": "shell", "resource": "rm *", "effect": "deny"}]}`)
	})

	t.Run("2 patterned permission map", func(t *testing.T) {
		denyRm(t, `{"permission": {"bash": {"rm *": "deny"}}}`)
	})

	t.Run("3 permission deny string", func(t *testing.T) {
		read := func(projectCfg string) string {
			srv := seqServer(t, call{"read", `{"path":"a.txt"}`})
			dir := t.TempDir()
			put(t, filepath.Join(dir, "a.txt"), "secret-contents\n")
			put(t, filepath.Join(dir, "opencode.jsonc"), projectCfg)
			parityRun(t, bin, dir, parityCfg(t, srv.URL, "k", ""))
			got := srv.lastTools(t)
			if len(got) != 1 {
				t.Fatalf("tool messages %q", got)
			}
			return got[0]
		}
		if got := read(`{}`); !strings.Contains(got, "secret-contents") {
			t.Fatalf("without the rule, read gave %q", got)
		}
		if got := read(`{"permission": "deny"}`); got != "denied by config" || strings.Contains(got, "secret") {
			t.Errorf("read under permission deny gave %q", got)
		}
	})

	t.Run("4 skills list", func(t *testing.T) {
		srv := seqServer(t)
		dir := t.TempDir()
		put(t, filepath.Join(dir, "extra", "s", "SKILL.md"), "---\nname: listed-skill\ndescription: from a list\n---\nx\n")
		put(t, filepath.Join(dir, "opencode.jsonc"), `{"skills": ["extra", "https://example.com/skills"]}`)
		stderr := parityRun(t, bin, dir, parityCfg(t, srv.URL, "k", ""))
		if !strings.Contains(srv.first(t), "listed-skill") {
			t.Error("the listed skill is not in the request")
		}
		if !strings.Contains(stderr, "skills[1]: URLs are not supported") {
			t.Errorf("stderr %q", stderr)
		}
	})

	modelCase := func(t *testing.T, model string) (model2 string, stderr string) {
		srv := seqServer(t)
		dir := t.TempDir()
		put(t, filepath.Join(dir, "opencode.jsonc"), `{"model": `+model+`}`)
		stderr = parityRun(t, bin, dir, parityCfg(t, srv.URL, "k", ""))
		var r struct{ Model string }
		if err := json.Unmarshal([]byte(srv.first(t)), &r); err != nil {
			t.Fatal(err)
		}
		return r.Model, stderr
	}

	t.Run("5 model object", func(t *testing.T) {
		if got, stderr := modelCase(t, `{"providerID": "mock", "model": "m2"}`); got != "m2" || stderr != "" {
			t.Errorf("model %q, stderr %q", got, stderr)
		}
	})

	t.Run("6 model with variant", func(t *testing.T) {
		got, stderr := modelCase(t, `"mock/m2#high"`)
		if got != "m2" || !strings.Contains(stderr, "variant") || !strings.Contains(stderr, "not applied yet") {
			t.Errorf("model %q, stderr %q", got, stderr)
		}
	})

	t.Run("7 file reference", func(t *testing.T) {
		srv := seqServer(t)
		dir := t.TempDir()
		cfg := parityCfg(t, srv.URL, "{file:key.txt}", "")
		put(t, filepath.Join(filepath.Dir(cfg), "key.txt"), "sekret\n")
		parityRun(t, bin, dir, cfg)
		srv.mu.Lock()
		defer srv.mu.Unlock()
		if len(srv.auth) == 0 || srv.auth[0] != "Bearer sekret" {
			t.Errorf("Authorization %q", srv.auth)
		}
	})

	t.Run("8 config in a parent folder", func(t *testing.T) {
		srv := seqServer(t)
		root := t.TempDir()
		dir := filepath.Join(root, "a", "b")
		put(t, filepath.Join(dir, "x"), "")
		put(t, filepath.Join(root, "opencode.jsonc"), `{"model": "mock/m2"}`)
		parityRun(t, bin, dir, parityCfg(t, srv.URL, "k", ""))
		if !strings.Contains(srv.first(t), `"model":"m2"`) {
			t.Errorf("request %.200s", srv.first(t))
		}
	})

	t.Run("9 agent keys", func(t *testing.T) {
		// The parent (model m) starts muse; muse (model m2) tries rm, then echo.
		childCalls := []call{{"shell", `{"command":"rm x"}`}, {"shell", `{"command":"echo ok > y"}`}}
		var parent, child []string
		srv := newPsrv(t, func(_ int, body string) []string {
			if strings.Contains(body, `"model":"m2"`) {
				child = append(child, body)
				if n := len(child) - 1; n < len(childCalls) {
					return []string{toolCallSSE(childCalls[n])}
				}
				return []string{`{"choices":[{"delta":{"content":"child-end"}}]}`, sseStop}
			}
			parent = append(parent, body)
			if len(parent) == 1 {
				return []string{toolCallSSE(call{"subagent", `{"agent":"muse","description":"d","prompt":"go"}`})}
			}
			return []string{sseDone, sseStop}
		})
		dir := t.TempDir()
		put(t, filepath.Join(dir, "x"), "keep")
		put(t, filepath.Join(dir, "opencode.jsonc"), `{"agents": {
  "muse": {"description": "quick jobs", "mode": "subagent", "model": "mock/m2", "system": "MUSEPROMPT", "temperature": 0.3,
    "permissions": [{"action": "shell", "resource": "rm *", "effect": "deny"}]},
  "oldie": {"description": "retired agent", "mode": "subagent", "disabled": true}}}`)
		parityRun(t, bin, dir, parityCfg(t, srv.URL, "k", ""))
		srv.mu.Lock()
		defer srv.mu.Unlock()
		if len(parent) == 0 || !strings.Contains(parent[0], "quick jobs") {
			t.Fatalf("muse is not offered to the model")
		}
		if strings.Contains(parent[0], "retired agent") {
			t.Error("a disabled agent is offered")
		}
		if len(child) != 3 {
			t.Fatalf("%d requests from the agent", len(child))
		}
		var c struct {
			Temperature *float64
			Messages    []struct{ Role, Content string }
		}
		if err := json.Unmarshal([]byte(child[0]), &c); err != nil {
			t.Fatal(err)
		}
		if c.Temperature == nil || *c.Temperature != 0.3 {
			t.Errorf("temperature %v", c.Temperature)
		}
		if !strings.Contains(c.Messages[0].Content, "MUSEPROMPT") {
			t.Errorf("system message %.200q", c.Messages[0].Content)
		}
		if got := toolMessages(t, child[2]); len(got) != 2 || got[0] != "denied by config" || got[1] == "denied by config" {
			t.Errorf("the agent's tool messages %q", got)
		}
		mustExist(t, filepath.Join(dir, "x"), true)
		mustExist(t, filepath.Join(dir, "y"), true)
	})
}

// What the README promises about rules, run through the binary.
func TestParityReadmeClaims(t *testing.T) {
	bin := build(t)

	// With a shell deny rule, a command that can't be analysed is refused;
	// without one it runs.
	t.Run("unanalysed command", func(t *testing.T) {
		run := func(rules string) (string, bool) {
			srv := seqServer(t, call{"shell", `{"command":"eval \"$CMD\"; echo ran > out"}`})
			dir := t.TempDir()
			put(t, filepath.Join(dir, "opencode.jsonc"), rules)
			parityRun(t, bin, dir, parityCfg(t, srv.URL, "k", ""))
			got := srv.lastTools(t)
			_, err := os.Stat(filepath.Join(dir, "out"))
			return got[0], err == nil
		}
		if msg, ran := run(`{"permission": {"bash": {"rm *": "deny"}}}`); ran || !strings.Contains(msg, "can't be checked against your shell deny rules") {
			t.Errorf("with a deny rule: ran %v, %q", ran, msg)
		}
		if msg, ran := run(`{}`); !ran {
			t.Errorf("without one: %q", msg)
		}
	})

	t.Run("malformed rule stops startup", func(t *testing.T) {
		dir := t.TempDir()
		put(t, filepath.Join(dir, "opencode.jsonc"), `{"permission": {"bash": {"rm *": "nope"}}}`)
		_, stderr, code := runSpring(t, bin, dir, parityCfg(t, "http://127.0.0.1:0", "k", ""), "--print", "go")
		if code != 2 || !strings.Contains(stderr, filepath.Join(dir, "opencode.jsonc")) || !strings.Contains(stderr, "permission.bash.rm *") {
			t.Errorf("exit %d, stderr %q", code, stderr)
		}
	})

	// The limits the README states, so that they stay true.
	t.Run("limits", func(t *testing.T) {
		srv := seqServer(t, call{"grep", `{"pattern":"TOPSECRET","path":"."}`}, call{"read", `{"path":"link.txt"}`}, call{"read", `{"path":"secrets/a.txt"}`}, call{"shell", `{"command":"cat secrets/a.txt"}`})
		dir := t.TempDir()
		put(t, filepath.Join(dir, "secrets", "a.txt"), "TOPSECRET value\n")
		if err := os.Symlink(filepath.Join(dir, "secrets", "a.txt"), filepath.Join(dir, "link.txt")); err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(dir, "opencode.jsonc"), `{"permission": {"read": {"secrets/*": "deny"}}}`)
		parityRun(t, bin, dir, parityCfg(t, srv.URL, "k", ""))
		got := srv.lastTools(t)
		if len(got) != 4 || !strings.Contains(got[0], "TOPSECRET") {
			t.Errorf("grep over the folder: %q", got)
		}
		if len(got) == 4 && !strings.Contains(got[3], "TOPSECRET") {
			t.Errorf("cat of the denied file: %q", got[3])
		}
		if len(got) == 4 && !strings.Contains(got[1], "TOPSECRET") {
			t.Errorf("read through a symlink: %q", got[1])
		}
		if len(got) == 4 && got[2] != "denied by config" {
			t.Errorf("read of the denied path itself: %q", got[2])
		}
	})

	// Rules of an agent defined in two files add up: the earlier deny stays
	// unless the later file has a matching allow.
	t.Run("agent rules add up", func(t *testing.T) {
		run := func(later string) (msg string, removed bool) {
			var child []string
			srv := newPsrv(t, func(_ int, body string) []string {
				if strings.Contains(body, `"model":"m2"`) {
					child = append(child, body)
					if len(child) == 1 {
						return []string{toolCallSSE(call{"shell", `{"command":"rm x"}`})}
					}
					return []string{sseDone, sseStop}
				}
				if !strings.Contains(body, `"role":"tool"`) {
					return []string{toolCallSSE(call{"subagent", `{"agent":"muse","description":"d","prompt":"go"}`})}
				}
				return []string{sseDone, sseStop}
			})
			dir := t.TempDir()
			put(t, filepath.Join(dir, "x"), "keep")
			put(t, filepath.Join(dir, "opencode.jsonc"), `{"agents": {"muse": `+later+`}}`)
			cfg := parityCfg(t, srv.URL, "k", `"agents": {"muse": {"description": "d", "mode": "subagent", "model": "mock/m2",
  "permissions": [{"action": "shell", "resource": "rm *", "effect": "deny"}]}}`)
			parityRun(t, bin, dir, cfg)
			srv.mu.Lock()
			defer srv.mu.Unlock()
			if len(child) != 2 {
				t.Fatalf("%d requests from the agent", len(child))
			}
			got := toolMessages(t, child[1])
			_, err := os.Stat(filepath.Join(dir, "x"))
			return got[0], err != nil
		}
		if msg, removed := run(`{"model": "mock/m2"}`); removed || msg != "denied by config" {
			t.Errorf("without rules in the later file: removed %v, %q", removed, msg)
		}
		if msg, removed := run(`{"permissions": [{"action": "shell", "resource": "rm *", "effect": "allow"}]}`); !removed {
			t.Errorf("with a matching allow: removed %v, %q", removed, msg)
		}
	})

	// A specific allow beats a "*" deny that is above it in priority or in
	// the same file, as the /config limit in the README says.
	t.Run("allow pattern under a deny row", func(t *testing.T) {
		const allow = `{"permission": {"bash": {"echo *": "allow"}}}`
		const denyRow = `{"permission": {"bash": "deny"}}`
		run := func(global, project, spring string) string {
			srv := seqServer(t, call{"shell", `{"command":"echo hi"}`})
			dir := t.TempDir()
			if project != "" {
				put(t, filepath.Join(dir, "opencode.jsonc"), project)
			}
			sp := filepath.Join(t.TempDir(), "springcode.jsonc")
			put(t, sp, spring)
			cfg := parityCfg(t, srv.URL, "k", global)
			_, stderr, code := runSpringEnv(t, bin, dir, []string{"OPENCODE_CONFIG=" + cfg, "SPRINGCODE_CONFIG=" + sp}, "--print", "go")
			if code != 0 {
				t.Fatalf("exit %d, stderr %q", code, stderr)
			}
			return srv.lastTools(t)[0]
		}
		if got := run("", allow, denyRow); got == "denied by config" {
			t.Errorf("project opencode.jsonc allow under a springcode deny row: %q", got)
		}
		if got := run(allow[1:len(allow)-1], "", denyRow); got != "denied by config" {
			t.Errorf("global opencode.jsonc allow under a springcode deny row: %q", got)
		}
		if got := run("", "", `{"permission": {"bash": {"*": "deny", "echo *": "allow"}}}`); got == "denied by config" {
			t.Errorf("allow pattern in springcode.jsonc itself: %q", got)
		}
	})
}
