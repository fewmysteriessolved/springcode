package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/prompts"
)

// promptStub is a tool whose description is its embedded prompt text.
type promptStub struct{ name string }

func (s promptStub) Name() string { return s.name }
func (s promptStub) Def() provider.ToolDef {
	return provider.ToolDef{Name: s.name, Description: prompts.Tool(s.name), Schema: json.RawMessage(`{"type":"object"}`)}
}
func (s promptStub) Requests(tool.Context, json.RawMessage) ([]permission.Request, error) {
	return nil, nil
}
func (s promptStub) Run(tool.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{}, nil
}

func agentWith(names ...string) *Agent {
	var ts []tool.Tool
	for _, n := range names {
		ts = append(ts, promptStub{n})
	}
	return &Agent{Tools: tool.NewRegistry(ts...), Dir: "/work", Interactive: true}
}

func without(drop ...string) []string {
	var out []string
	for _, n := range tool.Names {
		skip := false
		for _, d := range drop {
			skip = skip || d == n
		}
		if !skip {
			out = append(out, n)
		}
	}
	return out
}

func fixDate(s string) string {
	return strings.ReplaceAll(s, time.Now().Format("2006-01-02"), "${DATE}")
}

func golden(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "prompts_base", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// With every tool the rendered texts are byte-identical to the texts before
// placeholders existed.
func TestFullSetRendersAsBefore(t *testing.T) {
	a := agentWith(tool.Names...)
	sys := golden(t, "system.txt")
	sys = strings.NewReplacer("${DIR}", "/work", "${PLATFORM}", goos()).Replace(sys)
	if got := fixDate(a.SystemText("")); got != sys {
		t.Errorf("system prompt changed:\n%q\nwant\n%q", got, sys)
	}
	defs := map[string]string{}
	for _, d := range a.ToolDefs() {
		defs[d.Name] = d.Description
	}
	for _, n := range tool.Names {
		if n == "apply_patch" {
			continue // only patch models are sent it: see policy_test.go
		}
		if got, want := defs[n], golden(t, n+".txt"); got != want {
			t.Errorf("tool %s changed:\n%q\nwant\n%q", n, got, want)
		}
	}
	a.Plan = true
	want := golden(t, "system.txt")
	want = strings.NewReplacer("${DIR}", "/work", "${PLATFORM}", goos()).Replace(want) + "\n\n" + strings.TrimSpace(golden(t, "plan.txt"))
	if got := fixDate(a.SystemText("")); got != want {
		t.Errorf("plan prompt changed:\n%q\nwant\n%q", got, want)
	}
}

var leftover = regexp.MustCompile(`\$\{(TOOL|IF|END)`)

// No text names a tool that is not in the request.
func TestNoAbsentToolNamed(t *testing.T) {
	for _, drop := range tool.Names {
		a := agentWith(without(drop)...)
		a.Prompt = "Agent says ${TOOL:read} here."
		texts := []string{a.SystemText("")}
		for _, d := range a.ToolDefs() {
			texts = append(texts, d.Description)
		}
		re := regexp.MustCompile(`\b` + drop + `\b`)
		for _, s := range texts {
			if drop != "read" && re.MatchString(s) {
				t.Errorf("without %s: text names it: %q", drop, s)
			}
			if leftover.MatchString(s) {
				t.Errorf("without %s: placeholder left in %q", drop, s)
			}
		}
	}
}

func TestPlanLineNamesOnlyExistingTools(t *testing.T) {
	a := agentWith("read", "grep")
	a.Plan = true
	got := a.SystemText("")
	if strings.Contains(got, "edit") || strings.Contains(got, "write") || strings.Contains(got, "unavailable") {
		t.Errorf("plan line names tools that do not exist: %q", got)
	}
	if !strings.Contains(got, "Plan mode: analyse") {
		t.Errorf("plan line missing: %q", got)
	}
	// With edit and write present they are blocked, so not sent, yet named.
	b := agentWith(tool.Names...)
	b.Plan = true
	if !strings.Contains(b.SystemText(""), "edit and write are unavailable") {
		t.Error("plan line lost its sentence")
	}
	for _, d := range b.ToolDefs() {
		if d.Name == "edit" || d.Name == "write" {
			t.Errorf("%s sent in plan mode", d.Name)
		}
	}
}

// The agent's own prompt passes through Render too.
func TestAgentPromptRendered(t *testing.T) {
	a := agentWith("read")
	a.Prompt = "Use ${TOOL:read}.${IF:shell} Run it.${END}"
	if got := a.SystemText(""); !strings.HasSuffix(got, "Use read.") {
		t.Errorf("got %q", got)
	}
}

// The context breakdown measures the rendered text it sends.
func TestSystemTextMeasuredRendered(t *testing.T) {
	a := agentWith("read", "grep")
	a.Prompt = "x ${IF:shell}SHELLONLY${END}y"
	if strings.Contains(a.SystemText(""), "SHELLONLY") {
		t.Fatal("dropped span present")
	}
	for _, d := range a.ToolDefs() {
		if strings.Contains(d.Description, "${") {
			t.Errorf("%s has placeholders: %q", d.Name, d.Description)
		}
	}
}

// Text that is not springcode's own (skill and sub-agent descriptions, MCP
// tools) is never rendered.
func TestUserTextNotRendered(t *testing.T) {
	const lit = "${TOOL:read} ${IF:shell}x${END}"
	a := agentWith("read")
	a.Extra = func() []tool.Tool {
		return []tool.Tool{
			literalStub{name: "srv_do", desc: lit},
			literalStub{name: "skill", desc: prompts.Tool("skill") + "- s: " + lit},
		}
	}
	got := map[string]string{}
	for _, d := range a.ToolDefs() {
		got[d.Name] = d.Description
	}
	if got["srv_do"] != lit {
		t.Errorf("mcp description changed: %q", got["srv_do"])
	}
	if want := prompts.Tool("skill") + "- s: " + lit; got["skill"] != want {
		t.Errorf("skill description changed: %q", got["skill"])
	}
}

type literalStub struct{ name, desc string }

func (s literalStub) Name() string { return s.name }
func (s literalStub) Def() provider.ToolDef {
	return provider.ToolDef{Name: s.name, Description: s.desc, Schema: json.RawMessage(`{"type":"object"}`)}
}
func (s literalStub) Requests(tool.Context, json.RawMessage) ([]permission.Request, error) {
	return nil, nil
}
func (s literalStub) Run(tool.Context, json.RawMessage) (tool.Result, error) {
	return tool.Result{}, nil
}
