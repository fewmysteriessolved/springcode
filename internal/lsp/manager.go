package lsp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Timings, variables so tests can read them; they are the values the
// feature promises.
var (
	startTimeout = 10 * time.Second // initialize must finish within this
	waitTimeout  = 3 * time.Second  // most a hook waits for diagnostics
	settleTime   = 300 * time.Millisecond
	stopGrace    = 2 * time.Second // shutdown, then kill
)

// maxReported is how many diagnostics one hook result shows.
const maxReported = 10

// Server states, as Status shows them.
const (
	StateIdle     = "idle"
	StateRunning  = "running"
	StateBroken   = "broken"
	StateNotFound = "not found"
)

// ServerConfig is one language server: what to run and which files it takes.
type ServerConfig struct {
	Name       string
	Command    []string
	Extensions []string // with the dot, e.g. ".go"
	Env        map[string]string
	Init       map[string]any // initializationOptions
}

// Status is one server's state for /config.
type Status struct {
	Name    string
	State   string
	Command []string
}

// Manager starts the configured servers when a file they claim is first
// edited, and keeps them until Stop. A nil *Manager does nothing.
type Manager struct {
	root string
	note func(string)

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	servers []*server
	closed  bool
}

// NewManager makes a manager for the project at root. note receives the
// one-line messages (a server that failed to start or crashed); it may be nil.
func NewManager(root string, servers []ServerConfig, note func(string)) *Manager {
	m := &Manager{root: root, note: note}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	for _, c := range servers {
		m.servers = append(m.servers, &server{cfg: c, state: StateIdle, seen: map[string]*doc{}, updates: make(chan struct{}, 1)})
	}
	return m
}

type doc struct {
	version int
	last    map[string]bool // messages of the errors of the last report
	diags   []diagnostic    // latest publish
	count   int             // publishes received
}

type diagnostic struct {
	Range struct {
		Start struct{ Line, Character int }
	}
	Severity int
	Message  string
}

// publishParams is textDocument/publishDiagnostics.
type publishParams struct {
	URI         string       `json:"uri"`
	Version     *int         `json:"version"`
	Diagnostics []diagnostic `json:"diagnostics"`
}

type server struct {
	cfg ServerConfig

	// run serialises use of the server: start, open, wait, stop.
	run     sync.Mutex
	client  *Client
	cmd     *exec.Cmd
	exited  chan struct{}
	updates chan struct{} // a publish arrived

	// mu guards what the read loop touches and the state Status reads.
	mu    sync.Mutex
	state string
	seen  map[string]*doc // by URI
}

func (s *server) setState(st string) {
	s.mu.Lock()
	s.state = st
	s.mu.Unlock()
}

func (s *server) getState() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Status lists the servers and their states.
func (m *Manager) Status() []Status {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, 0, len(m.servers))
	for _, s := range m.servers {
		st := s.getState()
		if st == StateIdle && !found(s.cfg.Command) {
			st = StateNotFound
		}
		out = append(out, Status{Name: s.cfg.Name, State: st, Command: slices.Clone(s.cfg.Command)})
	}
	return out
}

func found(cmd []string) bool {
	if len(cmd) == 0 {
		return false
	}
	_, err := exec.LookPath(cmd[0])
	return err == nil
}

// claims says whether the server takes the file.
func (s *server) claims(abs string) bool {
	ext := strings.ToLower(filepath.Ext(abs))
	for _, e := range s.cfg.Extensions {
		if strings.ToLower(e) == ext {
			return true
		}
	}
	return false
}

// Hook opens or updates the file (as it is on disk) in the server that
// claims it and returns the block of new errors to append to the tool's
// result: "" when there are none, no server takes the file, or anything goes
// wrong. display is the path as the tool showed it.
func (m *Manager) Hook(ctx context.Context, abs, display string) string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ""
	}
	var s *server
	for _, c := range m.servers {
		if c.claims(abs) && c.getState() != StateBroken {
			s = c
			break
		}
	}
	m.mu.Unlock()
	if s == nil || !found(s.cfg.Command) {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	text, err := os.ReadFile(abs)
	if err != nil {
		return ""
	}
	errs := m.diagnose(ctx, s, abs, string(text))
	if len(errs) == 0 {
		return ""
	}
	return "LSP errors in " + display + ":\n" + strings.Join(errs, "\n")
}

func (m *Manager) diagnose(ctx context.Context, s *server, abs, text string) []string {
	s.run.Lock()
	defer s.run.Unlock()
	if m.ctx.Err() != nil || s.getState() == StateBroken {
		return nil
	}
	if s.client == nil {
		if !m.start(ctx, s) {
			return nil
		}
	}
	uri := fileURI(abs)
	s.mu.Lock()
	d := s.seen[uri]
	if d == nil {
		d = &doc{last: map[string]bool{}}
		s.seen[uri] = d
	}
	before := d.count
	d.version++
	version := d.version
	s.mu.Unlock()
	select { // forget publishes of earlier documents
	case <-s.updates:
	default:
	}
	var nerr error
	if version == 1 {
		nerr = s.client.Notify("textDocument/didOpen", map[string]any{"textDocument": map[string]any{
			"uri": uri, "languageId": languageID(abs), "version": version, "text": text}})
	} else {
		nerr = s.client.Notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": version},
			"contentChanges": []any{map[string]any{"text": text}}})
	}
	if nerr != nil {
		m.breakServer(s, "stopped answering")
		return nil
	}
	if !m.waitSettled(ctx, s, d, before) {
		return nil
	}
	s.mu.Lock()
	diags := slices.Clone(d.diags)
	prev := d.last
	cur := map[string]bool{}
	var fresh []diagnostic
	for _, g := range diags {
		if g.Severity != 1 {
			continue
		}
		cur[g.Message] = true
		if !prev[g.Message] {
			fresh = append(fresh, g)
		}
	}
	d.last = cur
	s.mu.Unlock()
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []string
	for _, g := range fresh {
		if len(out) == maxReported {
			out = append(out, fmt.Sprintf("+%d more errors", len(fresh)-maxReported))
			break
		}
		ln := g.Range.Start.Line
		col := g.Range.Start.Character + 1
		if ln >= 0 && ln < len(lines) {
			col = RuneCol(lines[ln], g.Range.Start.Character)
		}
		out = append(out, fmt.Sprintf("%d:%d %s", ln+1, col, oneLine(g.Message)))
	}
	return out
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "..."
	}
	return s
}

// waitSettled waits for a publish for the document newer than before, then
// for 300 ms without another; at most waitTimeout. False when nothing came
// or the server died.
func (m *Manager) waitSettled(ctx context.Context, s *server, d *doc, before int) bool {
	deadline := time.NewTimer(waitTimeout)
	defer deadline.Stop()
	var settle <-chan time.Time
	var settleT *time.Timer
	defer func() {
		if settleT != nil {
			settleT.Stop()
		}
	}()
	got := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return d.count > before
	}
	if got() {
		settleT = time.NewTimer(settleTime)
		settle = settleT.C
	}
	for {
		select {
		case <-s.updates:
			if got() {
				if settleT == nil {
					settleT = time.NewTimer(settleTime)
				} else {
					if !settleT.Stop() {
						select {
						case <-settleT.C:
						default:
						}
					}
					settleT.Reset(settleTime)
				}
				settle = settleT.C
			}
		case <-settle:
			return true
		case <-deadline.C:
			return got()
		case <-ctx.Done():
			return false
		case <-m.ctx.Done():
			return false
		case <-s.client.Done():
			m.breakServer(s, "crashed")
			return false
		case <-s.client.Stalled():
			m.breakServer(s, "stopped reading its input")
			return false
		}
	}
}

// breakServer marks the server broken for the session, with one note, and
// takes its process down. s.run is held.
func (m *Manager) breakServer(s *server, why string) {
	if m.ctx.Err() != nil || s.getState() == StateBroken {
		return
	}
	s.setState(StateBroken)
	s.kill()
	if m.note != nil {
		m.note(fmt.Sprintf("language server %s %s; no diagnostics from it for this session", s.cfg.Name, why))
	}
}

// kill ends the server's process group and waits for it.
func (s *server) kill() {
	if s.client == nil {
		return
	}
	if s.cmd != nil && s.cmd.Process != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		<-s.exited
	}
	s.client.Close()
	s.client, s.cmd = nil, nil
}

// start runs the server and the initialize handshake, within startTimeout.
func (m *Manager) start(ctx context.Context, s *server) bool {
	cmd := exec.Command(s.cfg.Command[0], s.cfg.Command[1:]...)
	cmd.Dir = m.root
	cmd.Env = os.Environ()
	for k, v := range s.cfg.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		return m.startFailed(s, err.Error())
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return m.startFailed(s, err.Error())
	}
	if err := cmd.Start(); err != nil {
		return m.startFailed(s, err.Error())
	}
	s.cmd = cmd
	s.exited = make(chan struct{})
	go func() { _ = cmd.Wait(); close(s.exited) }()
	s.client = NewClient(out, in, func(method string, params json.RawMessage) { s.onNotify(method, params) })
	sctx, cancel := context.WithTimeout(ctx, startTimeout)
	defer cancel()
	go func() { // a quit during the handshake does not wait for it
		select {
		case <-m.ctx.Done():
			cancel()
		case <-sctx.Done():
		}
	}()
	root := fileURI(m.root)
	_, err = s.client.Call(sctx, "initialize", map[string]any{
		"processId":             os.Getpid(),
		"rootUri":               root,
		"workspaceFolders":      []any{map[string]any{"uri": root, "name": filepath.Base(m.root)}},
		"initializationOptions": s.cfg.Init,
		"capabilities": map[string]any{
			"textDocument": map[string]any{
				"synchronization":    map[string]any{"didSave": false},
				"publishDiagnostics": map[string]any{"versionSupport": true},
			},
			"workspace": map[string]any{"configuration": true, "workspaceFolders": true},
		},
	})
	if err == nil {
		err = s.client.Notify("initialized", map[string]any{})
	}
	if err != nil {
		s.kill()
		if m.ctx.Err() != nil {
			return false
		}
		return m.startFailed(s, err.Error())
	}
	s.setState(StateRunning)
	return true
}

func (m *Manager) startFailed(s *server, why string) bool {
	s.setState(StateBroken)
	s.kill()
	if m.note != nil {
		m.note(fmt.Sprintf("language server %s did not start (%s); no diagnostics from it for this session", s.cfg.Name, oneLine(why)))
	}
	return false
}

func (s *server) onNotify(method string, params json.RawMessage) {
	if method != "textDocument/publishDiagnostics" {
		return
	}
	var p publishParams
	if json.Unmarshal(params, &p) != nil {
		return
	}
	s.mu.Lock()
	d := s.seen[p.URI]
	if d == nil {
		d = &doc{last: map[string]bool{}}
		s.seen[p.URI] = d
	}
	if p.Version != nil && *p.Version < d.version {
		s.mu.Unlock() // about a text older than the one sent last
		return
	}
	d.diags = p.Diagnostics
	d.count++
	s.mu.Unlock()
	select {
	case s.updates <- struct{}{}:
	default:
	}
}

// Stop asks every running server to shut down and exit, and kills those that
// have not gone after two seconds. It is safe to call twice.
func (m *Manager) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.closed = true
	servers := slices.Clone(m.servers)
	m.mu.Unlock()
	m.cancel()
	var wg sync.WaitGroup
	for _, s := range servers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.run.Lock()
			defer s.run.Unlock()
			if s.client == nil {
				return
			}
			// One budget for shutdown and exit together.
			ctx, cancel := context.WithTimeout(context.Background(), stopGrace)
			defer cancel()
			_, _ = s.client.Call(ctx, "shutdown", nil)
			_ = s.client.Notify("exit", nil)
			select {
			case <-s.exited:
			case <-ctx.Done():
			}
			s.kill()
			s.setState(StateIdle)
		}()
	}
	wg.Wait()
}

func fileURI(p string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(p)}).String()
}

func languageID(p string) string {
	switch ext := strings.ToLower(filepath.Ext(p)); ext {
	case ".go":
		return "go"
	case ".ts", ".tsx":
		return "typescript"
	case ".js", ".jsx":
		return "javascript"
	case ".py":
		return "python"
	case ".rs":
		return "rust"
	default:
		return strings.TrimPrefix(ext, ".")
	}
}
