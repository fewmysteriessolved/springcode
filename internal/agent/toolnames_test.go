package agent

import (
	"sort"
	"strings"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func offered(tools map[string]bool) string {
	var all []tool.Tool
	for _, n := range []string{"read", "write", "edit", "shell", "subagent", "grep", "gh_pr", "gh_issue", "srv_do", "webfetch"} {
		all = append(all, mcpStub{name: n})
	}
	var out []string
	for _, t := range FilterTools(all, tools) {
		out = append(out, t.Name())
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func TestToolsMapOpencodeNames(t *testing.T) {
	all := "edit,gh_issue,gh_pr,grep,read,shell,srv_do,subagent,webfetch,write"
	for _, c := range []struct {
		name  string
		tools map[string]bool
		want  string
	}{
		{"none", nil, all},
		{"bash", map[string]bool{"bash": false}, "edit,gh_issue,gh_pr,grep,read,srv_do,subagent,webfetch,write"},
		{"write covers edit", map[string]bool{"write": false}, "gh_issue,gh_pr,grep,read,shell,srv_do,subagent,webfetch"},
		{"edit covers write", map[string]bool{"edit": false}, "gh_issue,gh_pr,grep,read,shell,srv_do,subagent,webfetch"},
		{"patch", map[string]bool{"patch": false}, "gh_issue,gh_pr,grep,read,shell,srv_do,subagent,webfetch"},
		{"apply_patch", map[string]bool{"apply_patch": false}, "gh_issue,gh_pr,grep,read,shell,srv_do,subagent,webfetch"},
		{"task", map[string]bool{"task": false}, "edit,gh_issue,gh_pr,grep,read,shell,srv_do,webfetch,write"},
		{"unknown", map[string]bool{"webfetch_x": false}, all},
		{"webfetch", map[string]bool{"webfetch": false}, "edit,gh_issue,gh_pr,grep,read,shell,srv_do,subagent,write"},
		{"glob gh", map[string]bool{"gh_*": false}, "edit,grep,read,shell,srv_do,subagent,webfetch,write"},
		{"star off, read on", map[string]bool{"*": false, "read": true}, "read"},
		{"star off, bash on", map[string]bool{"*": false, "bash": true}, "shell"},
		{"stricter wins", map[string]bool{"write": true, "edit": false}, "gh_issue,gh_pr,grep,read,shell,srv_do,subagent,webfetch"},
		{"stricter wins reversed", map[string]bool{"edit": true, "write": false}, "gh_issue,gh_pr,grep,read,shell,srv_do,subagent,webfetch"},
		{"all true", map[string]bool{"bash": true, "write": true}, all},
	} {
		if got := offered(c.tools); got != c.want {
			t.Errorf("%s: got  %s\nwant %s", c.name, got, c.want)
		}
	}
}

func TestToolFilterSubNames(t *testing.T) {
	on := toolFilter(map[string]bool{"bash": false, "write": false})
	for name, want := range map[string]bool{"shell": false, "write": false, "edit": false, "read": true, "subagent": false} {
		if on(name) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
}
