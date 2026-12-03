package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func shellCall(id string, args map[string]any) string {
	a, _ := json.Marshal(args)
	c, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{
		"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function",
			"function": map[string]any{"name": "shell", "arguments": string(a)}}}}}}})
	return string(c)
}

// A SIGHUP or SIGTERM while a background job runs stops the job before
// springcode exits, in --print.
func TestPrintSignalStopsBackgroundJob(t *testing.T) {
	bin := build(t)
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGTERM} {
		dir := t.TempDir()
		pidFile := filepath.Join(dir, "pid")
		stop := `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`
		// The second turn runs a foreground sleep, so the run is still
		// going when the signal comes.
		mock := testutil.NewMock(t,
			[]string{shellCall("c1", map[string]any{"command": "echo $$ > pid; sleep 60", "background": true}), stop, "[DONE]"},
			[]string{shellCall("c2", map[string]any{"command": "sleep 30"}), stop, "[DONE]"},
		)
		cfg := todoCfg(t, mock.URL, ``, `{}`)
		home := t.TempDir()
		cmd := exec.Command(bin, "--print", "go")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "OPENCODE_CONFIG="+cfg, "HOME="+home, "XDG_DATA_HOME="+filepath.Join(home, "data"),
			"SPRINGCODE_CONFIG="+filepath.Join(home, "springcode.jsonc"))
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		var b []byte
		for i := 0; i < 250; i++ {
			if d, err := os.ReadFile(pidFile); err == nil && strings.Contains(string(d), "\n") {
				b = d
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
		if pid == 0 {
			cmd.Process.Kill()
			t.Fatalf("%v: the job never wrote its pid", sig)
		}
		time.Sleep(500 * time.Millisecond)
		cmd.Process.Signal(sig)
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			cmd.Process.Kill()
			syscall.Kill(-pid, syscall.SIGKILL)
			t.Fatalf("%v: spring did not exit", sig)
		}
		code := cmd.ProcessState.ExitCode()
		if code != 128+int(sig) {
			t.Errorf("%v: exit %d, want %d", sig, code, 128+int(sig))
		}
		for i := 0; i < 100 && syscall.Kill(-pid, 0) == nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
		if syscall.Kill(-pid, 0) == nil {
			syscall.Kill(-pid, syscall.SIGKILL)
			t.Errorf("%v: the job outlived spring", sig)
		}
	}
}
