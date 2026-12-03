package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// patchAgent is an agent whose registry has every file tool, on model.
func patchAgent(model string) *Agent {
	a := agentWith("read", "glob", "grep", "list", "shell", "edit", "write", "apply_patch")
	a.Model = model
	return a
}

func sentToolNames(a *Agent) []string {
	var out []string
	for _, d := range a.ToolDefs() {
		out = append(out, d.Name)
	}
	return out
}

func fileTools(names []string) string {
	var out []string
	for _, n := range names {
		if n == "edit" || n == "write" || n == "apply_patch" {
			out = append(out, n)
		}
	}
	return strings.Join(out, ",")
}

func TestUsesPatch(t *testing.T) {
	for model, want := range map[string]bool{
		"gpt-5": true, "gpt-5-codex": true, "openai/gpt-5.1": true, "GPT-5": true, "my-gpt-5-fine-tune": true,
		"gpt-4o": false, "gpt-4.1": false, "openai/gpt-4o-mini": false, "gpt-oss-20b": false, "openai/gpt-oss-120b": false,
		"qwen3": false, "claude-sonnet-4": false, "anthropic/claude-opus": false, "": false, "gpt5": false,
	} {
		if got := usesPatch(model); got != want {
			t.Errorf("usesPatch(%q) = %v, want %v", model, got, want)
		}
	}
}

func TestPolicyChoosesFileTools(t *testing.T) {
	for model, want := range map[string]string{
		"gpt-5": "apply_patch", "gpt-5-codex": "apply_patch", "openai/gpt-5.1": "apply_patch",
		"gpt-4o": "edit,write", "gpt-4.1": "edit,write", "gpt-oss-20b": "edit,write", "qwen3": "edit,write", "claude-sonnet-4": "edit,write",
	} {
		a := patchAgent(model)
		if got := fileTools(sentToolNames(a)); got != want {
			t.Errorf("%s: sent %q, want %q", model, got, want)
		}
	}
}

func TestPolicyConfigForcesBothWays(t *testing.T) {
	for _, c := range []struct {
		name, model string
		flags       map[string]bool
		want        string
	}{
		{"on for a claude model", "claude-sonnet-4", map[string]bool{"apply_patch": true}, "apply_patch"},
		{"off for a gpt model", "gpt-5", map[string]bool{"apply_patch": false}, "edit,write"},
		{"on keeps an explicit edit", "claude-sonnet-4", map[string]bool{"apply_patch": true, "edit": true}, "edit,apply_patch"},
		{"on keeps an explicit write", "gpt-5", map[string]bool{"apply_patch": true, "write": true}, "write,apply_patch"},
		{"edit false alone changes nothing here", "gpt-5", map[string]bool{"edit": false}, "apply_patch"},
		{"no flags, gpt", "gpt-5", nil, "apply_patch"},
	} {
		a := patchAgent(c.model)
		a.ToolSwitches = c.flags
		got := strings.Split(fileTools(sentToolNames(a)), ",")
		wantSet := strings.Split(c.want, ",")
		if len(got) != len(wantSet) {
			t.Errorf("%s: sent %v, want %v", c.name, got, wantSet)
			continue
		}
		for _, w := range wantSet {
			if !contains(got, w) {
				t.Errorf("%s: sent %v, want %v", c.name, got, wantSet)
			}
		}
	}
}

func TestPolicySwitchesWithModelPerRequest(t *testing.T) {
	a := patchAgent("claude-sonnet-4")
	if got := fileTools(sentToolNames(a)); strings.Contains(got, "apply_patch") {
		t.Fatalf("claude: %q", got)
	}
	a.Model = "gpt-5"
	if got := fileTools(sentToolNames(a)); got != "apply_patch" {
		t.Fatalf("after /model gpt-5: %q", got)
	}
	a.Model = "gpt-4.1"
	if got := fileTools(sentToolNames(a)); strings.Contains(got, "apply_patch") {
		t.Fatalf("after /model gpt-4.1: %q", got)
	}
}

func TestPolicyLeavesMCPToolsAlone(t *testing.T) {
	a := patchAgent("gpt-5")
	a.Extra = func() []tool.Tool { return []tool.Tool{mcpStub{name: "edit", src: "srv"}} }
	// The built-in edit came first; the MCP tool of the same name was already dropped.
	if got := fileTools(sentToolNames(a)); got != "apply_patch" {
		t.Errorf("got %q", got)
	}
	b := agentWith("read", "apply_patch")
	b.Model = "claude-sonnet-4"
	b.Extra = func() []tool.Tool { return []tool.Tool{mcpStub{name: "srv_apply_patch", src: "srv"}} }
	if !contains(sentToolNames(b), "srv_apply_patch") {
		t.Error("an MCP tool was dropped by the policy")
	}
}

func TestPlanModeHidesApplyPatch(t *testing.T) {
	a := patchAgent("gpt-5")
	a.Plan = true
	if got := fileTools(sentToolNames(a)); got != "" {
		t.Errorf("plan mode sent %q", got)
	}
	if got := a.SystemText(""); strings.Contains(got, "apply_patch") {
		t.Errorf("plan prompt names an unsent tool: %q", got)
	}
}

func TestPlanModeApplyPatchGuard(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "apply_patch", `{"patchText":"*** Begin Patch\n*** Add File: n.txt\n+x\n*** End Patch"}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, dir := newAgent(t, m, map[string]string{"edit": "allow"})
	a.Model = "gpt-5"
	a.Tools = tool.NewRegistry(append(tool.Builtins(), tool.NewPatch())...)
	a.Plan = true
	drain(t, run(context.Background(), a, "go"))
	if got := lastToolContent(t, m, 1); got != "not available in plan mode" {
		t.Errorf("tool result = %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "n.txt")); err == nil {
		t.Error("the file was written in plan mode")
	}
}

// The prompts of a patch model name neither edit nor write.
func TestPatchModelPromptsNameNoEditOrWrite(t *testing.T) {
	word := regexp.MustCompile(`\b(edit|write)\b`)
	for _, plan := range []bool{false, true} {
		a := patchAgent("gpt-5")
		a.Plan = plan
		texts := map[string]string{"system": a.SystemText("")}
		for _, d := range a.ToolDefs() {
			texts[d.Name] = d.Description
		}
		for name, s := range texts {
			if word.MatchString(s) {
				t.Errorf("plan=%v: %s names edit or write: %q", plan, name, s)
			}
			if leftover.MatchString(s) {
				t.Errorf("plan=%v: %s has a placeholder left: %q", plan, name, s)
			}
		}
	}
	// The same request for an edit model still names them.
	b := patchAgent("claude-sonnet-4")
	for _, d := range b.ToolDefs() {
		if d.Name == "write" && !strings.Contains(d.Description, "edit") {
			t.Error("write lost its pointer to edit")
		}
	}
}

// The patch model's request is smaller or equal: record the numbers.
func TestPatchModelRequestSize(t *testing.T) {
	size := func(a *Agent) int {
		n := len(a.SystemText(""))
		for _, d := range a.ToolDefs() {
			b, _ := json.Marshal(d)
			n += len(b)
		}
		return n
	}
	edit, patch := size(patchAgent("claude-sonnet-4")), size(patchAgent("gpt-5"))
	t.Logf("request bytes (system prompt and tool definitions): edit+write set %d, apply_patch set %d, difference %d", edit, patch, patch-edit)
	if patch > edit+1500 {
		t.Errorf("the patch set is %d bytes larger", patch-edit)
	}
}

// A patch model's request carries the patch tool and its schema.
func TestPatchModelRequestOnTheWire(t *testing.T) {
	m := testutil.NewMock(t, []string{delta("ok"), finish, "[DONE]"})
	a, _ := newAgent(t, m, nil)
	a.Model = "gpt-5"
	a.Tools = tool.NewRegistry(append(tool.Builtins(), tool.NewPatch())...)
	drain(t, run(context.Background(), a, "hi"))
	names := toolNames(t, m.Requests()[0])
	if !contains(names, "apply_patch") || contains(names, "edit") || contains(names, "write") {
		t.Errorf("sent %v", names)
	}
	if !strings.Contains(string(m.Requests()[0]), "patchText") {
		t.Error("schema not sent")
	}
}

// One edit rule that denies a file blocks the whole patch before any write.
func TestPatchDeniedFileBlocksWholePatch(t *testing.T) {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "apply_patch", `{"patchText":"*** Begin Patch\n*** Add File: ok.txt\n+x\n*** Add File: secret.txt\n+y\n*** End Patch"}`), finish, "[DONE]"},
		[]string{delta("ok"), finish, "[DONE]"},
	)
	a, dir := newAgent(t, m, nil)
	a.Model = "gpt-5"
	a.Tools = tool.NewRegistry(append(tool.Builtins(), tool.NewPatch())...)
	a.Rules = rules(false, [3]string{"edit", "secret.txt", "deny"})
	evs := drain(t, run(context.Background(), a, "go"))
	for _, e := range evs {
		if _, ok := e.(PermissionEvent); ok {
			t.Fatal("a denied patch asked")
		}
	}
	if got := lastToolContent(t, m, 1); got != "denied by config" {
		t.Errorf("tool result = %q", got)
	}
	for _, f := range []string{"ok.txt", "secret.txt"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("%s was written", f)
		}
	}
}

// A patch changes files, so the step is snapshotted like edit and write.
func TestApplyPatchIsSnapshotted(t *testing.T) {
	if readOnlyTools["apply_patch"] {
		t.Fatal("apply_patch is listed as read-only")
	}
	reg := tool.NewRegistry(tool.NewPatch())
	if !changesFiles(reg, []provider.ToolCall{{Name: "apply_patch"}}) {
		t.Error("apply_patch is not seen as changing files")
	}
}

// The permission key apply_patch (and patch) is the edit permission.
func TestApplyPatchPermissionIsEdit(t *testing.T) {
	for _, key := range []string{"apply_patch", "patch"} {
		r := rules(true, [3]string{key, "*", "deny"})
		if got := decide(r, "edit", "a.txt"); got != permission.Deny {
			t.Errorf("%s deny does not deny edit: %q", key, got)
		}
	}
}

func TestPatchGoldenRequest(t *testing.T) {
	a := patchAgent("gpt-5")
	got := fixDate(a.SystemText(""))
	want, err := os.ReadFile(filepath.Join("testdata", "prompts_patch", "system.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got != strings.NewReplacer("${DIR}", "/work", "${PLATFORM}", goos()).Replace(string(want)) {
		t.Errorf("patch model system prompt changed:\n%q", got)
	}
	for _, d := range a.ToolDefs() {
		want, err := os.ReadFile(filepath.Join("testdata", "prompts_patch", d.Name+".txt"))
		if err != nil {
			t.Fatal(err)
		}
		if d.Description != string(want) {
			t.Errorf("tool %s changed:\n%q\nwant\n%q", d.Name, d.Description, want)
		}
	}
}
