// Package mcp connects to MCP servers from the config and exposes their
// tools to the agent. Tool names follow opencode's convention: <server>_<tool>,
// with anything outside [a-zA-Z0-9_-] replaced by "_".
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// ToolInfo is one tool a server offers, before namespacing. Schema is the
// JSON schema of its parameters; {} when the server sent none.
type ToolInfo struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// Session is a live connection to one MCP server. The SDK adapter implements
// it (sdk.go); tests use fakes.
type Session interface {
	ListTools(ctx context.Context) ([]ToolInfo, error)
	// CallTool runs the tool by its raw name and returns the text result.
	// isError is the server's own failure flag; err is a transport or
	// protocol problem.
	CallTool(ctx context.Context, name string, args map[string]any) (text string, isError bool, err error)
	Close() error
}

// Status is one server's state for the UI.
type Status struct {
	Name      string
	Kind      string // "stdio" or "remote"
	Enabled   bool
	Connected bool
	Tools     int
	Err       string
}

type server struct {
	name, kind string
	enabled    bool
	session    Session
	tools      []ToolInfo
	err        error
	closed     bool
}

// Manager holds the configured MCP servers and their connections. It is safe
// for concurrent use: the agent reads Tools while a turn runs, and the UI may
// toggle servers between turns.
type Manager struct {
	mu      sync.Mutex
	order   []string
	servers map[string]*server
}

// New returns an empty manager. Connect dials real servers; tests build one
// with Add.
func New() *Manager { return &Manager{servers: map[string]*server{}} }

const (
	dialTimeout = 10 * time.Second // initialize handshake per server
	listTimeout = 10 * time.Second // tools/list after connecting
)

// Connect dials every non-disabled server in cfgs, in parallel, and returns
// the manager with each server's status recorded. A failed dial or listing
// leaves the server present but disconnected; its error shows in /mcp and
// the sidebar.
func Connect(ctx context.Context, cfgs map[string]config.MCPServer) *Manager {
	m := New()
	names := make([]string, 0, len(cfgs))
	for name := range cfgs {
		names = append(names, name)
	}
	sort.Strings(names)
	var wg sync.WaitGroup
	for _, name := range names {
		cfg := cfgs[name]
		if cfg.Disabled {
			m.Add(name, kindOf(cfg), false, nil, nil, nil)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sess, err := dial(ctx, name, cfg)
			if err == nil {
				lctx, cancel := context.WithTimeout(ctx, listTimeout)
				tools, lerr := sess.ListTools(lctx)
				cancel()
				if lerr != nil {
					sess.Close()
					err = fmt.Errorf("list tools: %w", lerr)
				} else {
					m.Add(name, kindOf(cfg), true, sess, tools, nil)
					return
				}
			}
			m.Add(name, kindOf(cfg), true, nil, nil, err)
		}()
	}
	wg.Wait()
	return m
}

// Add registers one server. Connect uses it for every dial outcome; tests use
// it to build managers without real connections.
func (m *Manager) Add(name, kind string, enabled bool, sess Session, tools []ToolInfo, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.servers[name]; !ok {
		m.order = append(m.order, name)
	}
	m.servers[name] = &server{name: name, kind: kind, enabled: enabled, session: sess, tools: tools, err: err}
}

// Len reports how many servers are configured.
func (m *Manager) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.servers)
}

// Tools returns a wrapper for every tool of every enabled, connected server,
// in stable order. The agent rebuilds its registry from this between turns.
func (m *Manager) Tools() []tool.Tool {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []tool.Tool
	for _, name := range m.order {
		s := m.servers[name]
		if !s.enabled || s.session == nil {
			continue
		}
		for _, t := range s.tools {
			out = append(out, newTool(name, t, s.session))
		}
	}
	return out
}

// SetEnabled turns a server's tools on or off for this run. The config file
// is not touched; the state resets on the next start.
func (m *Manager) SetEnabled(name string, on bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.servers[name]; ok {
		s.enabled = on
	}
}

// Statuses snapshots every server for the UI, in stable order.
func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(m.order))
	for _, name := range m.order {
		s := m.servers[name]
		st := Status{Name: s.name, Kind: s.kind, Enabled: s.enabled, Tools: len(s.tools)}
		switch {
		case s.err != nil:
			st.Err = oneLine(s.err.Error())
		case s.session != nil && !s.closed:
			st.Connected = true
		}
		out = append(out, st)
	}
	return out
}

// Close ends every live connection. It is idempotent and only runs at exit.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range m.order {
		s := m.servers[name]
		if s.session != nil && !s.closed {
			s.session.Close()
			s.closed = true
		}
	}
}

// kindOf reports the transport a server config selects: remote when it has a
// url (or says so), stdio otherwise.
func kindOf(cfg config.MCPServer) string {
	switch cfg.Type {
	case "remote":
		return "remote"
	case "local", "stdio":
		return "stdio"
	}
	if cfg.URL != "" {
		return "remote"
	}
	return "stdio"
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
