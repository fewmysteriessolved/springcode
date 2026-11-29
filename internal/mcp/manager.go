// Package mcp connects to MCP servers from the config and exposes their
// tools to the agent. Tool names follow opencode's convention: <server>_<tool>,
// with anything outside [a-zA-Z0-9_-] replaced by "_".
//
// Servers connect in the background: New records them, StartAll dials every
// enabled one in parallel, and each state change is reported through Next.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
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
// it (sdk.go); tests use fakes. A Session may also implement
// Wait() error, which returns when the connection ends; the manager then
// marks the server lost.
type Session interface {
	ListTools(ctx context.Context) ([]ToolInfo, error)
	// CallTool runs the tool by its raw name and returns the text result.
	// isError is the server's own failure flag; err is a transport or
	// protocol problem, wrapping ErrConnectionLost when the transport closed.
	CallTool(ctx context.Context, name string, args map[string]any) (text string, isError bool, err error)
	Close() error
}

// ErrConnectionLost marks a call that failed because the connection closed.
var ErrConnectionLost = errors.New("connection lost")

// State is a server's lifecycle state.
type State string

const (
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateFailed   State = "failed"
	StateOff      State = "off"
)

// Status is one server's state for the UI.
type Status struct {
	Name   string
	Kind   string // "stdio" or "remote"
	State  State
	Reason string // why it failed; "" otherwise
	Tools  int    // tools offered while running
}

// DialFunc opens one connection. stderr receives a local server's stderr.
type DialFunc func(ctx context.Context, name string, cfg config.MCPServer, stderr io.Writer) (Session, error)

// Options configures a Manager.
type Options struct {
	// LogDir holds <server>.log with each local server's stderr; "" discards it.
	LogDir string
	// Dial replaces the SDK dial; tests use it.
	Dial DialFunc
}

type server struct {
	name    string
	cfg     config.MCPServer
	state   State
	reason  string
	session Session
	tools   []ToolInfo
	log     *logWriter
	gen     int                // bumped on every start and stop; stale dials see a mismatch
	cancel  context.CancelFunc // cancels the dial in flight
}

// Manager holds the configured MCP servers and their connections. It is safe
// for concurrent use: the agent reads Tools on every request, the UI starts
// and stops servers, and dials finish in the background.
type Manager struct {
	mu      sync.Mutex
	cond    *sync.Cond // signals state changes to Wait and Next
	order   []string
	servers map[string]*server
	opts    Options
	queue   []Status // changes not yet taken by Next
	closed  bool
}

var (
	connectTimeout = 15 * time.Second  // dial plus tools/list, per server
	callTimeout    = 120 * time.Second // one tools/call
	closeTimeout   = 3 * time.Second   // Close, for all servers together
)

// New records cfgs without dialling anything. Enabled servers start in the
// starting state until StartAll dials them; disabled ones are off.
func New(cfgs map[string]config.MCPServer, opts Options) *Manager {
	if opts.Dial == nil {
		opts.Dial = dial
	}
	m := &Manager{servers: map[string]*server{}, opts: opts}
	m.cond = sync.NewCond(&m.mu)
	names := make([]string, 0, len(cfgs))
	for name := range cfgs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		s := &server{name: name, cfg: cfgs[name], state: StateStarting}
		switch {
		case name == ReservedName:
			s.state, s.reason = StateFailed, reservedReason
		case s.cfg.Disabled:
			s.state = StateOff
		}
		m.order = append(m.order, name)
		m.servers[name] = s
	}
	return m
}

// ReservedName is the token source of built-in tools; no server may use it.
const ReservedName = "builtin"

const reservedReason = `the name "builtin" is reserved: rename this server`

// StartAll dials every server still waiting to start, each in its own
// goroutine. It returns at once.
func (m *Manager) StartAll() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, name := range m.order {
		if s := m.servers[name]; s.state == StateStarting && s.cancel == nil {
			m.startLocked(s)
		}
	}
}

// Start dials a server that is off or failed. It returns at once; the
// outcome arrives through Next.
func (m *Manager) Start(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.servers[name]
	if s == nil || m.closed || s.state == StateRunning || (s.state == StateStarting && s.cancel != nil) {
		return
	}
	m.startLocked(s)
}

// reservedLocked keeps a server named "builtin" failed instead of dialling it.
func (m *Manager) reservedLocked(s *server) bool {
	if s.name != ReservedName {
		return false
	}
	s.state, s.reason = StateFailed, reservedReason
	m.changedLocked(s)
	return true
}

// Stop ends a server's connection (the process is closed in the
// background) and removes its tools at once.
func (m *Manager) Stop(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.servers[name]; s != nil {
		m.stopLocked(s)
		s.state = StateOff
		m.changedLocked(s)
	}
}

// Restart stops a server and starts it again.
func (m *Manager) Restart(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.servers[name]; s != nil && !m.closed {
		m.stopLocked(s)
		m.startLocked(s)
	}
}

// Remove stops a server and forgets it.
func (m *Manager) Remove(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.servers[name]
	if s == nil {
		return
	}
	m.stopLocked(s)
	s.state = StateOff
	m.changedLocked(s)
	delete(m.servers, name)
	for i, n := range m.order {
		if n == name {
			m.order = append(m.order[:i:i], m.order[i+1:]...)
			break
		}
	}
}

// SetConfig replaces a server's config for its next start.
func (m *Manager) SetConfig(name string, cfg config.MCPServer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.servers[name]; s != nil {
		s.cfg = cfg
	}
}

// Config returns a server's current config.
func (m *Manager) Config(name string) config.MCPServer {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.servers[name]; s != nil {
		return s.cfg
	}
	return config.MCPServer{}
}

func (m *Manager) startLocked(s *server) {
	if m.reservedLocked(s) {
		return
	}
	s.gen++
	gen := s.gen
	s.state, s.reason = StateStarting, ""
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	s.cancel = cancel
	m.changedLocked(s)
	go m.connect(ctx, cancel, s.name, gen, s.cfg)
}

// stopLocked drops the session and any dial in flight; the caller sets the
// new state.
func (m *Manager) stopLocked(s *server) {
	s.gen++
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.session != nil {
		// Close the log now: a restart reopens (truncates) the same file
		// while the old process may still be writing to it.
		s.log.Close()
		go closeSession(s.session, s.log)
	}
	s.session, s.tools, s.log, s.reason = nil, nil, nil, ""
}

func (m *Manager) connect(ctx context.Context, cancel context.CancelFunc, name string, gen int, cfg config.MCPServer) {
	defer cancel()
	log := m.openLog(name)
	sess, err := m.opts.Dial(ctx, name, cfg, log)
	var tools []ToolInfo
	if err == nil {
		if tools, err = sess.ListTools(ctx); err != nil {
			err = fmt.Errorf("list tools: %w", err)
		}
	}
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		err = fmt.Errorf("timed out after %s", connectTimeout)
	}
	if err != nil {
		if sess != nil {
			sess.Close() // reaps the process, so its last stderr line is in
			sess = nil
		}
		if last := log.LastLine(); last != "" {
			err = fmt.Errorf("%w: %s", err, last)
		}
	}

	m.mu.Lock()
	s := m.servers[name]
	if s == nil || s.gen != gen || m.closed {
		m.mu.Unlock()
		if sess != nil {
			go closeSession(sess, log)
		} else {
			log.Close()
		}
		return
	}
	s.cancel = nil
	if err != nil {
		s.state, s.reason = StateFailed, oneLine(err.Error())
		log.Close()
	} else {
		s.state, s.session, s.tools, s.log = StateRunning, sess, tools, log
	}
	m.changedLocked(s)
	m.mu.Unlock()

	if w, ok := sess.(interface{ Wait() error }); ok {
		go func() {
			w.Wait()
			m.lost(name, sess)
		}()
	}
}

// lost marks a running server failed when sess is still its session.
func (m *Manager) lost(name string, sess Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.servers[name]
	if s == nil || s.session != sess || s.state != StateRunning || m.closed {
		return
	}
	m.stopLocked(s)
	s.state, s.reason = StateFailed, "connection lost"
	m.changedLocked(s)
}

func closeSession(sess Session, log *logWriter) {
	sess.Close()
	log.Close()
}

func (m *Manager) openLog(name string) *logWriter {
	if m.opts.LogDir == "" {
		return openLog("")
	}
	return openLog(filepath.Join(m.opts.LogDir, invalidName.ReplaceAllString(name, "_")+".log"))
}

// changedLocked queues s's status for Next and wakes Wait. A change not yet
// taken replaces the server's earlier one, so the queue holds at most one
// entry per server even with no reader (--print).
func (m *Manager) changedLocked(s *server) {
	st := m.statusLocked(s)
	for i := range m.queue {
		if m.queue[i].Name == st.Name {
			m.queue[i] = st
			m.cond.Broadcast()
			return
		}
	}
	m.queue = append(m.queue, st)
	m.cond.Broadcast()
}

// Next blocks until a server's state changes and returns its new status. It
// returns false once the manager is closed.
func (m *Manager) Next() (Status, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for len(m.queue) == 0 && !m.closed {
		m.cond.Wait()
	}
	if m.closed {
		return Status{}, false
	}
	st := m.queue[0]
	m.queue = m.queue[1:]
	return st, true
}

// Wait blocks until no server is starting. --print uses it so the first
// request already has every server's tools; each dial is bounded by the
// connect timeout. Servers must have been started (StartAll) first.
func (m *Manager) Wait() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for !m.closed {
		busy := false
		for _, s := range m.servers {
			if s.state == StateStarting {
				busy = true
				break
			}
		}
		if !busy {
			return
		}
		m.cond.Wait()
	}
}

// Len reports how many servers are configured.
func (m *Manager) Len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.servers)
}

// Tools returns a wrapper for every tool of every running server, in stable
// order. The agent calls it for each request.
func (m *Manager) Tools() []tool.Tool {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []tool.Tool
	for _, name := range m.order {
		s := m.servers[name]
		if s.state != StateRunning {
			continue
		}
		for _, t := range s.tools {
			out = append(out, newTool(m, name, t, s.session))
		}
	}
	return out
}

// Statuses snapshots every server for the UI, in stable order.
func (m *Manager) Statuses() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(m.order))
	for _, name := range m.order {
		out = append(out, m.statusLocked(m.servers[name]))
	}
	return out
}

func (m *Manager) statusLocked(s *server) Status {
	return Status{Name: s.name, Kind: kindOf(s.cfg), State: s.state, Reason: s.reason, Tools: len(s.tools)}
}

// Close stops every server in parallel and returns once all are closed or
// the close timeout has passed. It is idempotent and ends Next and Wait.
func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	type pair struct {
		sess Session
		log  *logWriter
	}
	var live []pair
	for _, name := range m.order {
		s := m.servers[name]
		s.gen++
		if s.cancel != nil {
			s.cancel()
			s.cancel = nil
		}
		if s.session != nil {
			live = append(live, pair{s.session, s.log})
		}
		s.session, s.tools, s.log, s.state = nil, nil, nil, StateOff
	}
	m.cond.Broadcast()
	m.mu.Unlock()

	var wg sync.WaitGroup
	for _, p := range live {
		wg.Add(1)
		go func() {
			defer wg.Done()
			closeSession(p.sess, p.log)
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(closeTimeout):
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
