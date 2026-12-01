package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// rules is the mode's defaults with each "action resource effect" on top.
func rules(manual bool, lines ...[3]string) permission.Rules {
	var set permission.Set
	for _, l := range lines {
		set.Global = append(set.Global, permission.Rule{Action: l[0], Resource: l[1], Effect: l[2]})
	}
	r := permission.NewRules(new(permission.Mode), set, nil)
	r.Mode().SetManual(manual)
	return r
}

// callTool has a's model call one tool, answering every prompt with allow.
// It returns the prompts and the tool message.
func callTool(t *testing.T, r permission.Rules, plan bool, name string, args any, allow bool) ([]PermissionEvent, string) {
	t.Helper()
	b, _ := json.Marshal(args)
	m := testutil.NewMock(t,
		[]string{toolCall("c1", name, string(b)), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	a.Rules, a.Plan = r, plan
	a.Extra = func() []tool.Tool { return []tool.Tool{mcpStub{name: "srv_do", src: "srv"}} }
	ch := run(context.Background(), a, "go")
	var asked []PermissionEvent
	for {
		switch e := next(t, ch).(type) {
		case PermissionEvent:
			asked = append(asked, e)
			e.Reply <- allow
		case TurnDoneEvent:
			if e.Err != nil {
				t.Fatal(e.Err)
			}
			return asked, lastToolContent(t, m, 1)
		}
	}
}

func shellArgs(command string) map[string]string { return map[string]string{"command": command} }

// denied checks that a command is denied without a prompt.
func denied(t *testing.T, r permission.Rules, command string) {
	t.Helper()
	asked, got := callTool(t, r, false, "shell", shellArgs(command), true)
	if len(asked) > 0 || got != "denied by config" {
		t.Errorf("%s: %d prompts, result %q", command, len(asked), got)
	}
}

func TestShellChainDenied(t *testing.T) {
	denied(t, rules(false, [3]string{"shell", "rm *", "deny"}), "cd x && rm -rf y")
}

func TestSudoRmDenied(t *testing.T) {
	denied(t, rules(false, [3]string{"shell", "rm *", "deny"}), "sudo rm -rf y")
}

// A grant or an "always" never gets past a deny.
func TestGrantKeepsDeny(t *testing.T) {
	r := rules(true, [3]string{"shell", "rm *", "deny"})
	_ = r.Always([]permission.Request{{Action: "shell"}})
	denied(t, r, "ls; rm y")
}

const opaqueRefusal = "This command can't be checked against your shell deny rules (eval runs commands that aren't visible). Rewrite it without eval or other dynamic execution."

func TestOpaqueBlockedWithDeny(t *testing.T) {
	for _, plan := range []bool{false, true} {
		asked, got := callTool(t, rules(false, [3]string{"bash", "rm *", "deny"}), plan, "shell", shellArgs(`eval "echo hi"`), true)
		if len(asked) > 0 || got != opaqueRefusal {
			t.Errorf("plan %v: %d prompts, result %q", plan, len(asked), got)
		}
	}
}

func TestOpaqueAllowedWithoutDeny(t *testing.T) {
	asked, got := callTool(t, rules(false, [3]string{"edit", "*", "deny"}), false, "shell", shellArgs(`eval "echo hi"`), false)
	if len(asked) > 0 || got != "hi\n" {
		t.Errorf("%d prompts, result %q", len(asked), got)
	}
}

// A deny on the workdir counts without any shell deny.
func TestOpaqueOutsideWorkdir(t *testing.T) {
	out := t.TempDir()
	args := map[string]string{"command": `eval "echo hi"`, "workdir": out}
	asked, got := callTool(t, rules(false, [3]string{"external_directory", out + "/*", "deny"}), false, "shell", args, true)
	if len(asked) > 0 || got != "denied by config" {
		t.Errorf("deny: %d prompts, result %q", len(asked), got)
	}
	asked, got = callTool(t, rules(false), false, "shell", args, false)
	if len(asked) > 0 || got != "hi\n" {
		t.Errorf("no rule: %d prompts, result %q", len(asked), got)
	}
}

// In manual mode it asks each time, whatever was granted.
func TestOpaqueAsksDespiteGrant(t *testing.T) {
	r := rules(true)
	_ = r.Always([]permission.Request{{Action: "shell"}, {Action: "external_directory"}})
	asked, _ := callTool(t, r, false, "shell", shellArgs(`eval "echo hi"`), false)
	want := []permission.Request{
		{Action: "external_directory", Resources: []string{"*"}, NoAlways: true},
		{Action: "shell", Resources: []string{`eval "echo hi"`}, NoAlways: true},
	}
	if len(asked) != 1 || !reflect.DeepEqual(asked[0].Asks, want) || asked[0].Action != "shell" || asked[0].Resource != `eval "echo hi"` {
		t.Errorf("prompts %+v", asked)
	}
}

// The rules of the agent making the call count.
func TestSubagentOpaqueBlocked(t *testing.T) {
	a, _ := newAgent(t, testutil.NewMock(t), nil)
	a.Rules = rules(false)
	muse := &fakeProv{reply: func(_ context.Context, n int, _ provider.Request) []provider.Event {
		if n == 0 {
			return callsReply(provider.ToolCall{ID: "s1", Name: "shell", Args: `{"command":"eval \"echo hi\""}`},
				provider.ToolCall{ID: "r1", Name: "read", Args: `{"path":"./a.txt"}`})
		}
		return textReply("done")
	}}
	def := museDef()
	def.Rules = []permission.Rule{{Action: "shell", Resource: "*", Effect: "deny"}}
	r := newRunner(t, a, []agents.Def{def}, map[string]provider.Provider{"local/muse": muse}, 3, nil)
	col := collect(t, r, nil)
	id, err := r.Start(context.Background(), "muse", "d", "p", "", true)
	if err != nil {
		t.Fatal(err)
	}
	col.waitDone(t, id)
	if got := toolResult(muse.requests()[1], "s1"); got != opaqueRefusal {
		t.Errorf("shell result %q", got)
	}
	if got := r.children[id].ag.Project; got != a.Project {
		t.Errorf("project %+v, want %+v", got, a.Project)
	}
}

func TestPlanShellStillAsks(t *testing.T) {
	granted := rules(true)
	_ = granted.Always([]permission.Request{{Action: "shell"}, {Action: "external_directory"}})
	for name, r := range map[string]permission.Rules{
		"auto": rules(false), "grant": granted, "rule": rules(true, [3]string{"shell", "*", "allow"}),
	} {
		asked, got := callTool(t, r, true, "shell", shellArgs("echo hi; sudo ls"), false)
		want := []permission.Request{
			{Action: "shell", Resources: []string{"echo hi", "sudo ls"}, Save: []string{"echo *"}, NoAlways: true},
			{Action: "shell", Resources: []string{"ls"}, Inner: true, NoAlways: true},
		}
		if len(asked) != 1 || got != "user denied permission" {
			t.Fatalf("%s: %d prompts, result %q", name, len(asked), got)
		}
		if e := asked[0]; !reflect.DeepEqual(e.Asks, want) || e.Action != "shell" || e.Resource != "echo hi; sudo ls" {
			t.Errorf("%s: %+v", name, e)
		}
	}
	// Only the folder asks by the rules: the command is still part of it.
	asked, _ := callTool(t, rules(true, [3]string{"shell", "*", "allow"}), true, "shell", shellArgs("cat /nosuch/f"), false)
	if len(asked) != 1 || len(asked[0].Asks) != 2 || asked[0].Action != "shell" || !asked[0].Asks[1].NoAlways {
		t.Errorf("folder: %+v", asked)
	}
	// Only another spelling asks by the rules: the command itself still shows.
	asked, _ = callTool(t, rules(false, [3]string{"shell", "ls *", "ask"}), true, "shell", shellArgs("sudo ls x"), false)
	if len(asked) != 1 || len(asked[0].Asks) != 2 || asked[0].Resource != "sudo ls x" {
		t.Errorf("other spelling: %+v", asked)
	}
	asked, _ = callTool(t, rules(false), true, "srv_do", map[string]string{}, false)
	if want := []permission.Request{{Action: "srv_do", Resources: []string{"*"}, NoAlways: true}}; len(asked) != 1 || !reflect.DeepEqual(asked[0].Asks, want) {
		t.Errorf("MCP: %+v", asked)
	}
}

func TestExternalAsksInManual(t *testing.T) {
	out := t.TempDir()
	file := filepath.Join(out, "f")
	if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := map[string]string{"path": file}
	asked, got := callTool(t, rules(true), false, "read", args, true)
	if len(asked) != 1 || got != "1: x\n" {
		t.Fatalf("%d prompts, result %q", len(asked), got)
	}
	want := []permission.Request{{Action: "external_directory", Resources: []string{out + "/*"}}}
	if e := asked[0]; e.Action != "external_directory" || e.Resource != out+"/*" || !reflect.DeepEqual(e.Asks, want) {
		t.Errorf("%+v", e)
	}
	if asked, _ := callTool(t, rules(false), false, "read", args, true); len(asked) > 0 {
		t.Errorf("auto: %+v", asked)
	}
	r := rules(true)
	_ = r.Always(want)
	if asked, _ := callTool(t, r, false, "read", args, true); len(asked) > 0 {
		t.Errorf("granted: %+v", asked)
	}
}

// The event's headline is the call itself; folders and other spellings are
// among its other asks.
func TestEventHeadline(t *testing.T) {
	asked, _ := callTool(t, rules(true, [3]string{"shell", "ls *", "ask"}), false, "shell", shellArgs("sudo ls /nosuch/d; pwd"), false)
	if len(asked) != 1 {
		t.Fatalf("%d prompts", len(asked))
	}
	e := asked[0]
	if e.Action != "shell" || e.Resource != "sudo ls /nosuch/d; pwd" || len(e.Asks) != 3 {
		t.Errorf("%+v", e)
	}
	if o := e.Others(); len(o) != 2 || o[0].Action != "external_directory" || !o[1].Inner || !o[1].NoAlways {
		t.Errorf("others %+v", o)
	}
	// Only the other spelling asks.
	asked, _ = callTool(t, rules(false, [3]string{"shell", "ls *", "ask"}), false, "shell", shellArgs("sudo ls x"), false)
	if len(asked) != 1 || asked[0].Resource != "sudo ls x" || len(asked[0].Others()) != 1 || !asked[0].Asks[0].NoAlways {
		t.Errorf("inner alone: %+v", asked)
	}
}

// A prompt for a shell call shows the command as written: a rule's resources
// lack its redirects.
func TestPromptShowsRawCommand(t *testing.T) {
	folder := [3]string{"shell", "*", "allow"}
	for _, tc := range []struct {
		name, command string
		r             permission.Rules
		plan          bool
		action        string
		others        int
	}{
		{"redirect", "echo x > main.go", rules(true), false, "shell", 0},
		{"heredoc", "cat > main.go <<X\npackage x\nX", rules(true), false, "shell", 0},
		{"plan", "echo x > main.go", rules(false), true, "shell", 0},
		{"opaque", `eval "echo x" > main.go`, rules(true), false, "shell", 1},
		{"opaque in plan", `eval "echo x" > main.go`, rules(false), true, "shell", 0},
		// Answering it with "always" grants the folder, not the shell.
		{"only the folder", "echo x > /nosuch/f", rules(true, folder), false, "external_directory", 1},
	} {
		asked, _ := callTool(t, tc.r, tc.plan, "shell", shellArgs(tc.command), false)
		if len(asked) != 1 {
			t.Errorf("%s: %d prompts", tc.name, len(asked))
			continue
		}
		e := asked[0]
		if e.Resource != tc.command || e.Action != tc.action || len(e.Others()) != tc.others {
			t.Errorf("%s: %s %q, others %+v", tc.name, e.Action, e.Resource, e.Others())
		}
	}
}

func TestBadArgumentsNoPrompt(t *testing.T) {
	for name, args := range map[string]any{"edit": map[string]int{"path": 1}, "shell": map[string]string{}} {
		asked, got := callTool(t, rules(true), false, name, args, true)
		if len(asked) > 0 || !strings.HasPrefix(got, "error: ") {
			t.Errorf("%s: %d prompts, result %q", name, len(asked), got)
		}
	}
}

// A follow-up is a request for the agent it goes to, whatever name is given.
func TestSubagentRequestName(t *testing.T) {
	r := &Runner{children: map[string]*child{"s1": {def: agents.Def{Name: "muse"}}}}
	for args, want := range map[string]string{
		`{"agent":"muse"}`:                   "muse",
		`{"agent":"other","sessionID":"s1"}`: "muse",
		`{"agent":"other","sessionID":"no"}`: "other",
		`{}`:                                 "*",
	} {
		reqs, err := NewSubagentTool(r).Requests(tool.Context{}, json.RawMessage(args))
		if err != nil || !reflect.DeepEqual(reqs, []permission.Request{{Action: "subagent", Resources: []string{want}}}) {
			t.Errorf("%s: %+v, %v", args, reqs, err)
		}
	}
	if _, err := NewSubagentTool(r).Requests(tool.Context{}, json.RawMessage(`{"agent":1}`)); err == nil {
		t.Error("bad arguments made requests")
	}
}

// M4: a deny a later universal rule overrides doesn't refuse an opaque
// command, when external_directory is allowed too (the third rule): `*`
// denies external_directory as well, so without it the command is refused
// (see TestOpaqueRefusedWhenUniversalDeny).
func TestOpaqueAllowedWhenDenyOverridden(t *testing.T) {
	r := rules(false, [3]string{"*", "*", "deny"}, [3]string{"bash", "*", "allow"}, [3]string{"external_directory", "*", "allow"})
	asked, got := callTool(t, r, false, "shell", shellArgs(`eval "echo hi"`), false)
	if len(asked) > 0 || got != "hi\n" {
		t.Errorf("%d prompts, result %q", len(asked), got)
	}
}

// M5: an external_directory deny that can match refuses an opaque command
// too, with its own message; the shell message stays for shell denies.
func TestOpaqueRefusedWithExternalDirectoryDeny(t *testing.T) {
	other := t.TempDir()
	const want = "This command can't be checked against your external_directory deny rules (eval runs commands that aren't visible). Rewrite it without eval or other dynamic execution."
	for _, plan := range []bool{false, true} {
		r := rules(false, [3]string{"external_directory", other + "/*", "deny"})
		asked, got := callTool(t, r, plan, "shell", shellArgs(`eval "echo hi"`), true)
		if len(asked) > 0 || got != want {
			t.Errorf("plan %v: %d prompts, result %q", plan, len(asked), got)
		}
	}
	both := rules(false, [3]string{"external_directory", other + "/*", "deny"}, [3]string{"shell", "rm *", "deny"})
	if asked, got := callTool(t, both, false, "shell", shellArgs(`eval "echo hi"`), true); len(asked) > 0 || got != opaqueRefusal {
		t.Errorf("both: %d prompts, result %q", len(asked), got)
	}
}

// Residual 4: `*: deny` with only bash allowed also denies
// external_directory, so the command is still refused, and the model is told
// it is the external_directory rules that can't be checked.
func TestOpaqueRefusedWhenUniversalDeny(t *testing.T) {
	const want = "This command can't be checked against your external_directory deny rules (eval runs commands that aren't visible). Rewrite it without eval or other dynamic execution."
	r := rules(false, [3]string{"*", "*", "deny"}, [3]string{"bash", "*", "allow"})
	asked, got := callTool(t, r, false, "shell", shellArgs(`eval "echo hi"`), true)
	if len(asked) > 0 || got != want {
		t.Errorf("%d prompts, result %q", len(asked), got)
	}
	// A deny of shell itself keeps the shell message.
	r = rules(false, [3]string{"*", "*", "deny"})
	if _, got := callTool(t, r, false, "shell", shellArgs(`eval "echo hi"`), true); got != opaqueRefusal {
		t.Errorf("shell deny: %q", got)
	}
}
