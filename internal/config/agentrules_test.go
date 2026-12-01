package config

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

// An agent block reaches internal/agents as written: with the file's own
// order, nothing expanded, and the line it starts at.
func TestAgentBlockBytesAndLines(t *testing.T) {
	o, _ := srcEnv(t, `// comment
{
  "agents": {
    "a": {"permission": {"z": "ask", /* c */ "a": "deny",},
      "prompt": "{file:p}"},
    "b": 5,
  },
  "agent": {"c": {}},
}`, "")
	cfg, _ := load(t, o)
	if len(cfg.AgentBlocks) != 2 || cfg.AgentBlocks[0].Key != "agent" || cfg.AgentBlocks[1].Key != "agents" {
		t.Fatalf("%+v", cfg.AgentBlocks)
	}
	b := cfg.AgentBlocks[1]
	if b.File != o.OpencodeGlobal || len(b.Agents) != 2 || b.Agents[0].Name != "a" || b.Agents[1].Name != "b" {
		t.Fatalf("%+v", b)
	}
	a := b.Agents[0]
	if want := "{\"permission\": {\"z\": \"ask\",         \"a\": \"deny\" },\n      \"prompt\": \"{file:p}\"}"; string(a.Raw) != want {
		t.Errorf("raw %q", a.Raw)
	}
	if a.Line != 4 || b.Agents[1].Line != 6 || cfg.AgentBlocks[0].Agents[0].Line != 8 {
		t.Errorf("lines %d %d %d", a.Line, b.Agents[1].Line, cfg.AgentBlocks[0].Agents[0].Line)
	}
}

func TestAgentRules(t *testing.T) {
	t.Setenv("EMPTY", "")
	dir := t.TempDir()
	file := filepath.Join(dir, "opencode.json")
	put(t, filepath.Join(dir, "act"), "bash\n")
	rules, tools, err := AgentRules(file, "agent.g", 7, []byte(`{"tools": {"write": false, "{file:act}": true},
	  "permission": {"{file:act}": {"*": "ask", "rm *": "deny"}}, "prompt": "x"}`), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 2 || tools["write"] || !tools["bash"] {
		t.Errorf("tools %v", tools)
	}
	wantLines(t, lines(rules), "edit | * | deny", "shell | * | allow", "shell | * | ask", "shell | rm * | deny")
	if rules[0].Source != file {
		t.Errorf("source %q", rules[0].Source)
	}

	for _, c := range []struct {
		obj, key, msg string
		line          int
		literal       bool
	}{
		{`{"permission": {"{file:act}": "deny"}}`, "agent.g.permission.{file:act}", "", 0, true}, // literal: an action
		{`{"tools": {"{env:NOPE}": false}}`, "agent.g.tools.{env:NOPE}", "NOPE is not set", 7, false},
		{`{"permission": {"bash": "{env:EMPTY}"}}`, "agent.g.permission.bash", `must be "allow", "ask" or "deny"`, 7, false},
		{"{\n\"permission\": {\"bash\": \"{file:no}\"}}", "agent.g.permission.bash", "cannot read no", 8, false},
		{`{"permission": {"bash": {"": "deny"}}}`, "agent.g.permission.bash.", "must not be empty", 7, true},
		{`{"permission": {"bash": "maybe"}}`, "agent.g.permission.bash", `must be "allow", "ask" or "deny"`, 7, true},
		{`{"permissions": [{"action": "", "resource": "x", "effect": "deny"}]}`, "agent.g.permissions[0].action", "must not be empty", 7, true},
	} {
		_, _, err := AgentRules(file, "agent.g", 7, []byte(c.obj), c.literal, nil)
		var re *permission.RuleError
		if c.msg == "" {
			if err != nil {
				t.Errorf("%s: %v", c.obj, err)
			}
			continue
		}
		if !errors.As(err, &re) || re.Key != c.key || re.Msg != c.msg || re.Line != c.line || re.File != file {
			t.Errorf("%s: %v", c.obj, err)
		}
	}
	// A literal reader leaves references as written.
	rules, _, err = AgentRules(file, "", 1, []byte(`{"permission": {"read": {"{env:HOME}/x": "deny"}}}`), true, nil)
	if err != nil || rules[0].Resource != "{env:HOME}/x" {
		t.Errorf("%v %v", rules, err)
	}
	if _, _, err = AgentRules(file, "", 1, []byte(`{"permission": {"read": {"{env:HOME}/x": "deny"}}}`), false, nil); err != nil {
		t.Error(err)
	}
	if strings.Contains(errString(AgentRules(file, "g", 1, []byte(`{"permission": {"read": "{file:act}x"}}`), false, nil)), "bash") {
		t.Error("a value leaked into an error")
	}
}

func errString(_ []permission.Rule, _ map[string]bool, err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// With a note function, a wrong type under tools, or a null rule part, is
// skipped with a note; an expansion failure under tools stays an error.
func TestAgentRulesSoft(t *testing.T) {
	file := filepath.Join(t.TempDir(), "opencode.json")
	var notes []string
	note := func(key, msg string) { notes = append(notes, key+": "+msg) }
	for _, obj := range []string{`{"tools": "Read, Grep"}`, `{"tools": ["read"]}`, `{"tools": null}`, `{"permission": null}`, `{"permissions": null}`} {
		rules, tools, err := AgentRules(file, "agent.g", 1, []byte(obj), false, note)
		if err != nil || len(rules) != 0 || len(tools) != 0 {
			t.Errorf("%s: %v %v %v", obj, rules, tools, err)
		}
	}
	if len(notes) != 2 || notes[0] != "tools: must be an object" {
		t.Errorf("%q", notes)
	}
	notes = nil
	_, tools, err := AgentRules(file, "agent.g", 1, []byte(`{"tools": {"write": "no", "grep": false}}`), false, note)
	if err != nil || len(tools) != 1 || tools["grep"] || len(notes) != 1 || notes[0] != "tools.write: must be true or false" {
		t.Errorf("%v %v %q", tools, err, notes)
	}
	for _, obj := range []string{`{"tools": {"{env:SPRINGCODE_UNSET_X}": false}}`, `{"permission": ["a"]}`, `{"permission": {"bash": 5}}`} {
		if _, _, err := AgentRules(file, "agent.g", 1, []byte(obj), false, note); err == nil {
			t.Errorf("%s: no error", obj)
		}
	}
}
