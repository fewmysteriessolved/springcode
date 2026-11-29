package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/provider"
)

const defaultTimeoutMS = 120000

type shellTool struct{}

// pickShell chooses the shell that runs commands. Models write POSIX
// commands, so $SHELL is used only when it is bash, zsh or sh (not fish or
// nu); otherwise /bin/bash if it exists, else /bin/sh.
func pickShell(env string, exists func(string) bool) string {
	switch filepath.Base(env) {
	case "bash", "zsh", "sh":
		if env != "" {
			return env
		}
	}
	if exists("/bin/bash") {
		return "/bin/bash"
	}
	return "/bin/sh"
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func (shellTool) Name() string          { return "shell" }
func (shellTool) Def() provider.ToolDef { return def("shell") }
func (shellTool) Permission(args json.RawMessage) (string, string) {
	var a struct{ Command string }
	_ = json.Unmarshal(args, &a)
	return "shell", a.Command
}

func (shellTool) Run(c Context, args json.RawMessage) (Result, error) {
	var a struct {
		Command, Workdir string
		Timeout          *int
	}
	if err := parse(args, &a); err != nil {
		return Result{}, err
	}
	if strings.TrimSpace(a.Command) == "" {
		return Result{}, fmt.Errorf("command must not be empty")
	}
	timeout := defaultTimeoutMS
	if a.Timeout != nil && *a.Timeout > 0 {
		timeout = *a.Timeout
	}
	parent := c.Ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeout)*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(ctx, pickShell(os.Getenv("SHELL"), fileExists), "-c", a.Command)
	cmd.Dir = resolve(c, a.Workdir)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 200 * time.Millisecond
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf

	err := cmd.Run()
	out := Cap(buf.String())
	title := strings.SplitN(strings.TrimSpace(a.Command), "\n", 2)[0]
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return Result{Output: out, Title: title}, fmt.Errorf("command timed out after %d ms", timeout)
	case parent.Err() != nil:
		return Result{Output: out, Title: title}, parent.Err()
	}
	if ee, ok := err.(*exec.ExitError); ok {
		out = strings.TrimRight(out, "\n") + fmt.Sprintf("\n[exit code %d]", ee.ExitCode())
	} else if err != nil {
		return Result{}, err
	}
	return Result{Output: out, Title: title}, nil
}
