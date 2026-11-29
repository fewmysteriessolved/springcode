package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

var invalidName = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// toolName namespaces a server's tool opencode-style: both parts reduced to
// [a-zA-Z0-9_-], joined with "_". "github" + "search_repos" becomes
// "github_search_repos"; "my.server" + "do thing" becomes "my_server_do_thing".
func toolName(server, t string) string {
	return invalidName.ReplaceAllString(server, "_") + "_" + invalidName.ReplaceAllString(t, "_")
}

// mcpTool is one MCP server's tool behind the agent's Tool interface.
type mcpTool struct {
	server  string // raw server name (config key)
	rawName string // the server's own tool name
	name    string // namespaced: <server>_<tool>
	def     provider.ToolDef
	sess    Session
	mgr     *Manager // told when the transport turns out closed
}

func newTool(m *Manager, server string, info ToolInfo, sess Session) *mcpTool {
	n := toolName(server, info.Name)
	return &mcpTool{
		mgr:     m,
		server:  server,
		rawName: info.Name,
		name:    n,
		def:     provider.ToolDef{Name: n, Description: info.Description, Schema: info.Schema},
		sess:    sess,
	}
}

func (t *mcpTool) Name() string { return t.name }

func (t *mcpTool) Def() provider.ToolDef { return t.def }

// Source is the server name, so token costs and plan mode can tell MCP tools
// from built-ins.
func (t *mcpTool) Source() string { return t.server }

// Permission makes each MCP tool its own action, so the config can allow or
// deny one without the rest. Unknown actions ask by default.
func (t *mcpTool) Permission(json.RawMessage) (string, string) { return t.name, "*" }

func (t *mcpTool) Run(c tool.Context, args json.RawMessage) (tool.Result, error) {
	var m map[string]any
	if s := strings.TrimSpace(string(args)); s != "" && s != "null" {
		if err := json.Unmarshal(args, &m); err != nil {
			return tool.Result{}, fmt.Errorf("invalid arguments: %w", err)
		}
	}
	parent := c.Ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, callTimeout)
	defer cancel()
	text, isErr, err := t.sess.CallTool(ctx, t.rawName, m)
	if err != nil {
		if errors.Is(err, ErrConnectionLost) && t.mgr != nil {
			t.mgr.lost(t.server, t.sess)
		}
		return tool.Result{}, err
	}
	text = tool.Cap(text)
	res := tool.Result{Output: text, Title: titleOf(text)}
	if isErr {
		msg := strings.TrimSpace(text)
		if msg == "" {
			msg = "MCP tool returned an error"
		}
		return res, errors.New(msg)
	}
	return res, nil
}

// titleOf is the one-line summary shown in the transcript: the first line of
// the output, cut to 60 cells.
func titleOf(text string) string {
	line := text
	if i := strings.IndexByte(line, '\n'); i >= 0 {
		line = line[:i]
	}
	r := []rune(strings.TrimSpace(line))
	if len(r) > 60 {
		return string(r[:59]) + "…"
	}
	return string(r)
}
