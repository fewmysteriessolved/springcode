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
	"time"

	"github.com/fewmysteriessolved/springcode/prompts"
)

// longServer is a mock model server for TestLongSession. It tells a request
// for a summary from the others by its last message, and answers the others
// in order: a stream that breaks before finish_reason, two reads, then the
// answer. Every request it receives is kept.
type longServer struct {
	*httptest.Server
	mu    sync.Mutex
	reqs  []longReq
	calls int // requests that are not for a summary
}

type longReq struct {
	raw      []byte
	msgs     []longMsg
	summary  bool
	usageIn  int // the usage the server sent back, 0 when none
	usageOut int
}

type longMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func newLongServer(t *testing.T, afterFirstRun func(call int) []string) *longServer {
	t.Helper()
	s := &longServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []longMsg `json:"messages"`
		}
		_ = json.Unmarshal(body, &req)
		lr := longReq{raw: body, msgs: req.Messages}
		if n := len(req.Messages); n > 0 {
			last := req.Messages[n-1].Content
			lr.summary = last == prompts.Compact() || last == prompts.CompactUpdate()
		}
		s.mu.Lock()
		call := 0
		if !lr.summary {
			s.calls++
			call = s.calls
		}
		var events []string
		if lr.summary {
			lr.usageIn, lr.usageOut = 9000, 300
			events = []string{`{"choices":[{"delta":{"content":"## Objective\n- the task\n\n## Progress\n- two files read"}}]}`,
				`{"choices":[{"delta":{},"finish_reason":"stop"}]}`, usageEvent(lr.usageIn, lr.usageOut), "[DONE]"}
		} else {
			events = afterFirstRun(call)
			lr.usageIn, lr.usageOut = usageOf(events)
		}
		s.reqs = append(s.reqs, lr)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			fmt.Fprintf(w, "data: %s\n\n", e)
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func usageEvent(in, out int) string {
	return fmt.Sprintf(`{"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":%d}}`, in, out)
}

func usageOf(events []string) (in, out int) {
	for _, e := range events {
		var u struct {
			Usage struct {
				In  int `json:"prompt_tokens"`
				Out int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if json.Unmarshal([]byte(e), &u) == nil && u.Usage.In > 0 {
			return u.Usage.In, u.Usage.Out
		}
	}
	return 0, 0
}

func (s *longServer) requests() []longReq {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]longReq(nil), s.reqs...)
}

func readCall(t *testing.T, id, path string) string {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"path": path})
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function",
			"function": map[string]any{"name": "read", "arguments": string(args)}}}}}}})
	return string(call)
}

func filler(marker string, lines int) string {
	var b strings.Builder
	for i := 0; i < lines; i++ {
		fmt.Fprintf(&b, "%s line %03d %s\n", marker, i, strings.Repeat("x", 80))
	}
	return b.String()
}

// TestLongSession runs the binary through a whole long task against a mock
// server whose model window is 16384 tokens: an AGENTS.md is sent, a stream
// that breaks is retried, the conversation compacts and goes on, every
// accepted request is in the usage log, and -c sends the checkpoint.
func TestLongSession(t *testing.T) {
	bin := build(t)
	dir, cfgDir, spDir, home, data := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	put(t, filepath.Join(dir, "AGENTS.md"), "LONG-SESSION-RULES: answer in one word.")
	put(t, filepath.Join(dir, "big.txt"), filler("OLDMARK", 120))   // about 3k tokens
	put(t, filepath.Join(dir, "small.txt"), filler("KEEPMARK", 60)) // about 1.5k tokens

	srv := newLongServer(t, func(call int) []string {
		switch call {
		case 1: // the stream breaks before finish_reason
			return []string{`{"choices":[{"delta":{"role":"assistant"}}]}`}
		case 2:
			return []string{readCall(t, "c1", "big.txt"), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
				usageEvent(2500, 20), "[DONE]"}
		case 3:
			return []string{readCall(t, "c2", "small.txt"), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
				usageEvent(8800, 20), "[DONE]"}
		}
		return []string{`{"choices":[{"delta":{"content":"finished"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`,
			usageEvent(3000, 7), "[DONE]"}
	})
	cfg := filepath.Join(cfgDir, "opencode.jsonc")
	put(t, cfg, `{"model": "mock/m", "provider": {"mock": {"npm": "@ai-sdk/openai-compatible",
  "options": {"baseURL": "`+srv.URL+`", "apiKey": "k"},
  "models": {"m": {"limit": {"context": 16384}}}}}}`)
	env := []string{"OPENCODE_CONFIG=" + cfg, "SPRINGCODE_CONFIG=" + filepath.Join(spDir, "springcode.jsonc"),
		"HOME=" + home, "XDG_DATA_HOME=" + data}

	start := time.Now()
	stdout, stderr, code := runSpringEnv(t, bin, dir, env, "--print", "read both files and answer")
	t.Logf("first run took %v", time.Since(start))
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	reqs := srv.requests()
	for i, r := range reqs {
		t.Logf("request %d: summary=%v messages=%d usage=%d/%d", i, r.summary, len(r.msgs), r.usageIn, r.usageOut)
	}

	// 1. The AGENTS.md is in the first request's system message.
	if len(reqs) == 0 || len(reqs[0].msgs) == 0 || reqs[0].msgs[0].Role != "system" ||
		!strings.Contains(reqs[0].msgs[0].Content, "Instructions from: "+filepath.Join(dir, "AGENTS.md")) ||
		!strings.Contains(reqs[0].msgs[0].Content, "LONG-SESSION-RULES: answer in one word.") {
		t.Fatalf("AGENTS.md not in the first system message: %.800s", string(reqs[0].raw))
	}

	// 2. The broken stream was retried: one more request than the script
	// needs, the same body, one answer on stdout and one in the session.
	if !strings.Contains(stderr, "retrying in") {
		t.Errorf("no retry line in stderr %q", stderr)
	}
	if len(reqs) < 2 || string(reqs[0].raw) != string(reqs[1].raw) {
		t.Errorf("the retry is not the same request")
	}
	if strings.TrimSpace(stdout) != "finished" {
		t.Errorf("stdout %q, want the answer once", stdout)
	}
	sessFile := onlySession(t, data)
	if n := strings.Count(readFile(t, sessFile), `"finished"`); n != 1 {
		t.Errorf("the answer is in the session %d times, want 1", n)
	}

	// 3. The conversation compacted and went on: a summary request, then a
	// request that starts with the checkpoint, then the answer.
	sumAt := -1
	for i, r := range reqs {
		if r.summary {
			if sumAt >= 0 {
				t.Fatalf("more than one summary request")
			}
			sumAt = i
		}
	}
	if sumAt < 0 {
		t.Fatalf("no summary request among %d requests; stderr %q", len(reqs), stderr)
	}
	if !strings.Contains(stderr, "compacted · ") {
		t.Errorf("no compaction line in stderr %q", stderr)
	}
	if sumAt+1 >= len(reqs) {
		t.Fatalf("nothing after the summary")
	}
	next := reqs[sumAt+1].msgs
	if len(next) < 3 || next[0].Role != "system" || next[1].Role != "user" || !strings.HasPrefix(next[1].Content, "<conversation-checkpoint>") {
		t.Fatalf("the request after the summary does not start with the checkpoint: %.1500s", string(reqs[sumAt+1].raw))
	}
	if strings.Contains(string(reqs[sumAt+1].raw), "OLDMARK") {
		t.Errorf("the old messages are still sent after the summary")
	}
	if !strings.Contains(string(reqs[sumAt+1].raw), "KEEPMARK") {
		t.Errorf("the kept messages are not sent after the summary")
	}
	if last := reqs[len(reqs)-1]; last.summary || len(last.msgs) < 2 {
		t.Errorf("the turn did not finish after the summary")
	}

	// 4. The usage log holds one entry per request the server accepted, with
	// the kinds print and compact and the totals the mock sent.
	es := readUsage(t, data)
	if len(es) != len(reqs) {
		t.Fatalf("%d entries for %d requests: %+v", len(es), len(reqs), es)
	}
	var in, out, compacts, prints, estimated int
	for _, e := range es {
		in, out = in+e.Input, out+e.Output
		switch e.Kind {
		case "compact":
			compacts++
		case "print":
			prints++
		default:
			t.Errorf("unexpected kind in %+v", e)
		}
		if e.Estimated {
			estimated++
		}
	}
	wantIn, wantOut := 0, 0
	for _, r := range reqs {
		wantIn, wantOut = wantIn+r.usageIn, wantOut+r.usageOut
	}
	if compacts != 1 || prints != len(reqs)-1 {
		t.Errorf("kinds: %d print, %d compact for %d requests", prints, compacts, len(reqs))
	}
	if estimated != 1 { // the broken stream sent no usage
		t.Errorf("%d estimated entries, want 1 (the broken stream)", estimated)
	}
	if in < wantIn || out < wantOut {
		t.Errorf("totals %d in / %d out, the mock sent %d / %d", in, out, wantIn, wantOut)
	}
	exact := 0
	for _, e := range es {
		if !e.Estimated {
			exact += e.Input
		}
	}
	if exact != wantIn {
		t.Errorf("reported input tokens %d, the mock sent %d", exact, wantIn)
	}

	// 5. spring -c --print in the same folder sends the checkpoint and the
	// kept messages, not the old ones.
	srv2 := newLongServer(t, func(int) []string {
		return []string{`{"choices":[{"delta":{"content":"again"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, usageEvent(100, 1), "[DONE]"}
	})
	cfg2 := filepath.Join(cfgDir, "opencode2.jsonc")
	put(t, cfg2, strings.ReplaceAll(readFile(t, cfg), srv.URL, srv2.URL))
	env2 := append(append([]string(nil), env[1:]...), "OPENCODE_CONFIG="+cfg2)
	stdout, stderr, code = runSpringEnv(t, bin, dir, env2, "-c", "--print", "and now?")
	if code != 0 || strings.TrimSpace(stdout) != "again" {
		t.Fatalf("-c: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	r2 := srv2.requests()
	if len(r2) != 1 {
		t.Fatalf("-c sent %d requests", len(r2))
	}
	m := r2[0].msgs
	if len(m) < 4 || m[1].Role != "user" || !strings.HasPrefix(m[1].Content, "<conversation-checkpoint>") {
		t.Fatalf("-c does not start with the checkpoint: %.1500s", string(r2[0].raw))
	}
	if strings.Contains(string(r2[0].raw), "OLDMARK") || !strings.Contains(string(r2[0].raw), "KEEPMARK") ||
		!strings.Contains(string(r2[0].raw), "and now?") {
		t.Errorf("-c sends the old messages, or lacks the kept ones or the new one: %.1500s", string(r2[0].raw))
	}
}

func onlySession(t *testing.T, data string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(data, "springcode", "sessions", "*", "*.jsonl"))
	if len(files) == 0 {
		files, _ = filepath.Glob(filepath.Join(data, "springcode", "sessions", "*.jsonl"))
	}
	var found []string
	for _, f := range files {
		if st, err := os.Stat(f); err == nil && !st.IsDir() {
			found = append(found, f)
		}
	}
	if len(found) != 1 {
		t.Fatalf("session files %v", found)
	}
	return found[0]
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
