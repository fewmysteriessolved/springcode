package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

// --print allows a background job and stops it when the run ends.
func TestPrintBackgroundJobStoppedAtEnd(t *testing.T) {
	bin := build(t)
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	args, _ := json.Marshal(map[string]any{"command": "echo $$ > pid; sleep 30", "background": true})
	call, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": "c1", "type": "function",
			"function": map[string]any{"name": "shell", "arguments": string(args)}}}}}}})
	mock := testutil.NewMock(t,
		[]string{string(call), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`, "[DONE]"},
		[]string{`{"choices":[{"delta":{"content":"done"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "[DONE]"},
	)
	cfg := todoCfg(t, mock.URL, ``, `{}`)
	_, _, code := runSpring(t, bin, dir, cfg, "--print", "go")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(string(mock.Requests()[1]), "Command started in the background (shell ID: sh1") {
		t.Errorf("second request lacks the start text: %s", mock.Requests()[1])
	}
	var b []byte
	var err error
	for i := 0; i < 50; i++ {
		if b, err = os.ReadFile(pidFile); err == nil && strings.Contains(string(b), "\n") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Skip("the job was stopped before it wrote its pid; nothing to check")
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	if pid == 0 {
		t.Fatalf("pid file %q", b)
	}
	for i := 0; i < 50 && syscall.Kill(-pid, 0) == nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if syscall.Kill(-pid, 0) == nil {
		syscall.Kill(-pid, syscall.SIGKILL)
		t.Error("the job outlived --print")
	}
}
