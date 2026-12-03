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

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

const defaultTimeoutMS = 120000

// DefaultTimeout is how long a shell command may run unless told otherwise.
const DefaultTimeout = defaultTimeoutMS * time.Millisecond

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

type shellArgs struct {
	Command, Workdir string
	Timeout          *int
	Background       bool
}

func parseShell(args json.RawMessage) (a shellArgs, err error) {
	if err = parse(args, &a); err == nil && strings.TrimSpace(a.Command) == "" {
		err = fmt.Errorf("command must not be empty")
	}
	return a, err
}

func (shellTool) Requests(c Context, args json.RawMessage) ([]permission.Request, error) {
	a, err := parseShell(args)
	if err != nil {
		return nil, err
	}
	return shellRequests(c, a.Command, a.Workdir)
}

// Headline is the command as written: its resources lack the redirects.
func (shellTool) Headline(args json.RawMessage) string {
	a, _ := parseShell(args)
	return a.Command
}

func (shellTool) Run(c Context, args json.RawMessage) (Result, error) {
	a, err := parseShell(args)
	if err != nil {
		return Result{}, err
	}
	if a.Background {
		return runBackground(c, a)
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

	err = cmd.Run()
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

// runBackground starts the command as a job and returns at once. The call
// was analysed and permission-checked like a foreground one before Run.
func runBackground(c Context, a shellArgs) (Result, error) {
	if c.Jobs == nil {
		return Result{}, fmt.Errorf("background commands are not available here")
	}
	var timeout time.Duration
	if a.Timeout != nil && *a.Timeout > 0 {
		timeout = time.Duration(*a.Timeout) * time.Millisecond
	}
	j, err := c.Jobs.Start(c.SessionID, a.Command, resolve(c, a.Workdir), timeout)
	if err != nil {
		return Result{}, err
	}
	title := strings.SplitN(strings.TrimSpace(a.Command), "\n", 2)[0]
	return Result{Title: title, Output: fmt.Sprintf("Command started in the background (shell ID: %s, pid %d). Output: %s. You will be notified when it exits. Do not start another copy and do not poll.", j.ID, j.Pid, j.Path)}, nil
}
