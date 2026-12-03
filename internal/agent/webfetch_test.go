package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/testutil"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

func fetchAgent(t *testing.T, args string, cfg map[string]string) *Agent {
	m := testutil.NewMock(t,
		[]string{toolCall("c1", "webfetch", args), finish, usageChunk(50), "[DONE]"},
		[]string{delta("ok"), finish, usageChunk(80), "[DONE]"},
	)
	a, _ := newAgent(t, m, cfg)
	a.Tools = tool.NewRegistry(append(tool.Builtins(), tool.NewWebFetch())...)
	return a
}

// In manual mode the first call asks, with the site "always" would save.
func TestWebfetchAsksInManualMode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "page")
	}))
	defer srv.Close()
	a := fetchAgent(t, fmt.Sprintf(`{"url":%q}`, srv.URL+"/p"), nil)
	var asked PermissionEvent
	var out string
	for e := range run(context.Background(), a, "go") {
		switch e := e.(type) {
		case PermissionEvent:
			asked = e
			e.Reply <- true
		case ToolEndEvent:
			out = e.Result.Output
		}
	}
	if asked.Action != "webfetch" || asked.Resource != srv.URL+"/p" || len(asked.Asks) != 1 || len(asked.Asks[0].Save) != 2 {
		t.Errorf("ask %+v", asked)
	}
	if out != "page" {
		t.Errorf("output %q", out)
	}
}

// A redirect to a site a deny rule matches is stopped before it is requested.
func TestWebfetchRedirectDeniedByRule(t *testing.T) {
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer target.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/x", http.StatusFound)
	}))
	defer src.Close()
	a := fetchAgent(t, fmt.Sprintf(`{"url":%q}`, src.URL), nil)
	a.Rules = permission.NewRules(new(permission.Mode), permission.Set{Project: []permission.Rule{
		{Action: "webfetch", Resource: target.URL + "/*", Effect: permission.Deny},
	}}, nil)
	var errText string
	for _, e := range drain(t, run(context.Background(), a, "go")) {
		switch e := e.(type) {
		case PermissionEvent:
			t.Errorf("asked for %s", e.Action)
		case ToolEndEvent:
			if e.Err != nil {
				errText = e.Err.Error()
			}
		}
	}
	if !strings.Contains(errText, "denied by config") || hits.Load() != 0 {
		t.Errorf("output %q, target hits %d", errText, hits.Load())
	}
}

func TestWebfetchDenyRuleBlocks(t *testing.T) {
	a := fetchAgent(t, `{"url":"http://127.0.0.1:1/"}`, map[string]string{"webfetch": "deny"})
	for _, e := range drain(t, run(context.Background(), a, "go")) {
		if e, ok := e.(ToolEndEvent); ok && e.Result.Output != "denied by config" {
			t.Errorf("output %q", e.Result.Output)
		}
	}
}

func TestWebfetchSwitchedOffByToolsMap(t *testing.T) {
	ts := []tool.Tool{tool.NewWebFetch()}
	if len(FilterTools(ts, nil)) != 1 {
		t.Error("webfetch should be on by default")
	}
	if len(FilterTools(ts, map[string]bool{"webfetch": false})) != 0 {
		t.Error("tools: {webfetch: false} did not remove it")
	}
	a := fetchAgent(t, `{}`, nil)
	a.Tools = tool.NewRegistry(FilterTools(a.Tools.List(), map[string]bool{"webfetch": false})...)
	for _, d := range a.ToolDefs() {
		if d.Name == "webfetch" {
			t.Error("webfetch still in the request")
		}
	}
}
