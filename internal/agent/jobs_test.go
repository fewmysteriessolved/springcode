package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func bgArgs(command string) string {
	b, _ := json.Marshal(map[string]any{"command": command, "background": true})
	return string(b)
}

func withJobs(t *testing.T, a *Agent) *tool.Jobs {
	t.Helper()
	j := tool.NewJobs(t.TempDir())
	t.Cleanup(j.StopAll)
	a.Jobs = j
	return j
}

func finishTurn(t *testing.T, a *Agent, text string) {
	t.Helper()
	for _, e := range drain(t, run(context.Background(), a, text)) {
		if d, ok := e.(TurnDoneEvent); ok && d.Err != nil {
			t.Fatal(d.Err)
		}
	}
}

func waitJob(t *testing.T, j *tool.Jobs, a *Agent, id string) {
	t.Helper()
	job, ok := j.Get(a.sessionID(), id)
	if !ok {
		t.Fatalf("no job %s", id)
	}
	select {
	case <-job.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("job did not end")
	}
}

// The notice of a finished job is held until the next user message, joins
// that request once, and starts no turn of its own.
func TestBackgroundNoticeReachesNextRequestOnce(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "shell", bgArgs("echo hello; exit 2")), finish, "[DONE]"},
		[]string{delta("started"), finish, "[DONE]"},
		[]string{delta("noted"), finish, "[DONE]"},
		[]string{delta("again"), finish, "[DONE]"},
	)
	a, _ := newAgent(t, m, nil)
	a.Rules = rules(false)
	j := withJobs(t, a)
	finishTurn(t, a, "run it")
	waitJob(t, j, a, "sh1")
	if n := len(m.Requests()); n != 2 {
		t.Fatalf("%d requests before the next message: a notice started a turn", n)
	}
	finishTurn(t, a, "what now")
	req := messageText(t, m.Requests()[2])
	for _, want := range []string{`<background-result shell=`, "Background shell sh1 finished: exit 2 after ", "hello"} {
		if !strings.Contains(req, want) {
			t.Errorf("request lacks %q:\n%s", want, req)
		}
	}
	finishTurn(t, a, "and then")
	if got := strings.Count(messageText(t, m.Requests()[3]), "Background shell sh1 finished"); got != 1 {
		t.Errorf("notice in the history %d times", got)
	}
}

func TestBackgroundDenyRuleBlocksLikeForeground(t *testing.T) {
	for _, command := range []string{"rm -rf x", `eval "rm y"`} {
		var got [2]string
		for i, args := range []string{bgArgs(command), `{"command":` + jsonStr(command) + `}`} {
			m := testutil.NewMock(t,
				[]string{toolCall("c1", "shell", args), finish, "[DONE]"},
				[]string{delta("ok"), finish, "[DONE]"},
			)
			a, _ := newAgent(t, m, nil)
			a.Rules = rules(false, [3]string{"shell", "rm *", "deny"})
			j := withJobs(t, a)
			finishTurn(t, a, "go")
			got[i] = lastToolContent(t, m, 1)
			if j.Running() != 0 || len(j.List()) != 0 {
				t.Errorf("%q: a job started", command)
			}
		}
		if got[0] != got[1] || got[0] == "" || strings.HasPrefix(got[0], "Command started") {
			t.Errorf("%q: background %q, foreground %q", command, got[0], got[1])
		}
	}
}

func jsonStr(s string) string { b, _ := json.Marshal(s); return string(b) }

// A sub-agent has no Jobs: the property is dropped from its schema and a
// call is an error.
func TestSubAgentHasNoBackground(t *testing.T) {
	a := &Agent{Tools: tool.NewRegistry(tool.Builtins()...), Dir: "/work"}
	var schema string
	for _, d := range a.ToolDefs() {
		if d.Name == "shell" {
			schema = string(d.Schema)
		}
	}
	if schema == "" || strings.Contains(schema, `"background"`) || !strings.Contains(schema, `"timeout"`) {
		t.Errorf("sub-agent schema: %s", schema)
	}
	a.Jobs = tool.NewJobs(t.TempDir())
	for _, d := range a.ToolDefs() {
		if d.Name == "shell" && !strings.Contains(string(d.Schema), `"background"`) {
			t.Error("main agent lost the property")
		}
	}

	m := testutil.NewMock(t,
		[]string{toolCall("c1", "shell", bgArgs("sleep 30")), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	b, _ := newAgent(t, m, nil)
	b.Rules = rules(false)
	finishTurn(t, b, "go")
	if got := lastToolContent(t, m, 1); !strings.HasPrefix(got, "error: ") {
		t.Errorf("result %q", got)
	}
}

// messageText is the text of all messages of a request body, unescaped.
func messageText(t *testing.T, body []byte) string {
	t.Helper()
	var b struct{ Messages []struct{ Content string } }
	if err := json.Unmarshal(body, &b); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range b.Messages {
		out = append(out, m.Content)
	}
	return strings.Join(out, "\n---\n")
}

// The model can read the log of its own job whatever external_directory says:
// no prompt in manual mode, no refusal under a deny rule, other temp files
// still ask or are refused.
func TestReadOfJobLogNeedsNoExternalDirectory(t *testing.T) {
	for _, c := range []struct {
		name string
		r    func() permissionRules
	}{
		{"deny", func() permissionRules { return rules(false, [3]string{"external_directory", "*", "deny"}) }},
		{"manual", func() permissionRules { return rules(true) }},
	} {
		var results [2]string
		var asked [2]int
		for i, other := range []bool{false, true} {
			m := testutil.NewMock(t,
				[]string{toolCall("c1", "shell", bgArgs("echo logged-text")), finish, "[DONE]"},
				[]string{delta("ok"), finish, "[DONE]"},
			)
			a, _ := newAgent(t, m, nil)
			a.Rules = rules(false)
			j := withJobs(t, a)
			finishTurn(t, a, "go")
			a.Rules = c.r()
			waitJob(t, j, a, "sh1")
			path := filepath.Join(j.Root(), "shell", a.sessionID(), "sh1.log")
			if other {
				path = filepath.Join(j.Root(), "other.txt")
				os.WriteFile(path, []byte("secret"), 0o600)
			}
			args, _ := json.Marshal(map[string]string{"path": path})
			m2 := testutil.NewMock(t,
				[]string{toolCall("c2", "read", string(args)), finish, "[DONE]"},
				[]string{delta("ok"), finish, "[DONE]"},
			)
			a.Provider = provider.NewOpenAI(m2.URL, "", nil)
			ch := run(context.Background(), a, "read it")
			for {
				e := next(t, ch)
				if p, ok := e.(PermissionEvent); ok {
					asked[i]++
					p.Reply <- false
				}
				if _, ok := e.(TurnDoneEvent); ok {
					break
				}
			}
			results[i] = lastToolContent(t, m2, 1)
		}
		if asked[0] != 0 || !strings.Contains(results[0], "logged-text") {
			t.Errorf("%s: log: %d prompts, result %q", c.name, asked[0], results[0])
		}
		if strings.Contains(results[1], "secret") {
			t.Errorf("%s: another file in the same folder was readable: %q", c.name, results[1])
		}
	}
}

type permissionRules = permission.Rules

// A job belongs to the session that started it: after a switch its notice
// is not delivered into the other session, and comes back with its own.
func TestNoticeStaysWithItsSession(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "shell", bgArgs("echo from-a")), finish, "[DONE]"},
		[]string{delta("started"), finish, "[DONE]"},
		[]string{delta("in b"), finish, "[DONE]"},
		[]string{delta("in a"), finish, "[DONE]"},
	)
	a, dir := newAgent(t, m, nil)
	a.Rules = rules(false)
	j := withJobs(t, a)
	sessA := a.Session
	finishTurn(t, a, "run")
	waitJob(t, j, a, "sh1")

	sessB, err := session.Store{Root: filepath.Join(dir, ".sessions")}.New(dir, "m")
	if err != nil {
		t.Fatal(err)
	}
	a.Session = sessB
	finishTurn(t, a, "hello from b")
	if strings.Contains(messageText(t, m.Requests()[2]), "from-a") {
		t.Error("another session's notice delivered into B")
	}
	a.Session = sessA
	finishTurn(t, a, "back in a")
	if got := messageText(t, m.Requests()[3]); strings.Count(got, "Background shell sh1 finished") != 1 {
		t.Errorf("A did not get its notice once:\n%s", got)
	}
}

func TestIDsCountPerSession(t *testing.T) {
	j := tool.NewJobs(t.TempDir())
	t.Cleanup(j.StopAll)
	a, _ := j.Start("A", "sleep 30", t.TempDir(), 0)
	b, _ := j.Start("B", "sleep 30", t.TempDir(), 0)
	a2, _ := j.Start("A", "sleep 30", t.TempDir(), 0)
	if a.ID != "sh1" || b.ID != "sh1" || a2.ID != "sh2" {
		t.Errorf("ids %s %s %s", a.ID, b.ID, a2.ID)
	}
}

func TestSubAgentDescriptionHasNoBackground(t *testing.T) {
	a := &Agent{Tools: tool.NewRegistry(tool.Builtins()...), Dir: "/work"}
	desc := func() string {
		for _, d := range a.ToolDefs() {
			if d.Name == "shell" {
				return d.Description
			}
		}
		return ""
	}
	if got := desc(); got == "" || strings.Contains(got, "background") {
		t.Errorf("sub-agent description: %q", got)
	}
	a.Jobs = tool.NewJobs(t.TempDir())
	if !strings.Contains(desc(), "Set background to run a long command") {
		t.Errorf("main agent lost the sentence: %q", desc())
	}
}
