package agent

import (
	"context"
	"errors"
	"fmt"
	"github.com/fewmysteriessolved/springcode/internal/compact"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/internal/usage"
)

// Sub-agent states, as SubStateEvent.State.
const (
	StateQueued    = "queued"
	StateWaiting   = "waiting for model"
	StateRunning   = "running"
	StateDone      = "done"
	StateFailed    = "failed"
	StateCancelled = "cancelled"
)

const defaultMaxParallel = 3

// SubEvent is one event of a sub-agent: one of its agent events
// (PermissionEvent included: answer it as the parent's), a SubStateEvent or
// a SubDoneEvent.
type SubEvent struct {
	ID, Agent string
	Ev        Event
}

// SubStateEvent reports a sub-agent's new state. Err is set for
// StateFailed.
type SubStateEvent struct {
	ID, State string
	Err       error
}

// SubDoneEvent follows the done or failed state. Its report is already
// queued for TakeResults. FromModel tells whether the main model launched
// the sub-agent (only then should an idle parent start a turn).
type SubDoneEvent struct {
	ID, Report string
	FromModel  bool
}

type RunnerOptions struct {
	Defs   []agents.Def
	Parent *Agent
	Store  session.Store
	// MaxParallel is how many sub-agents run at once; 0 means 3.
	MaxParallel int
	// Resolve turns an agent's "provider/model" into a provider and model
	// ID. Agents without a model use the parent's.
	Resolve func(modelRef string) (provider.Provider, string, error)
	// Ensure makes sure the model is available, asking the user to load it
	// if needed; the sub-agent waits as StateWaiting meanwhile. nil means
	// always available. It is not called for agents without a model.
	Ensure func(ctx context.Context, modelRef string) error
	// Window is the context window of a model ref, without waiting; 0 is
	// unknown. nil means unknown for agents with a model of their own.
	Window func(modelRef string) int
}

// Runner runs the parent's sub-agents in the background: at most
// MaxParallel at once, the rest queued in order. Its methods are safe for
// concurrent use.
type Runner struct {
	opts      RunnerOptions
	admission sync.Mutex // serializes admission side effects with shutdown
	defs      map[string]agents.Def

	mu       sync.Mutex
	children map[string]*child
	queue    []*child
	running  int
	results  []Report
	idle     chan struct{} // closed while nothing runs or waits
	isIdle   bool
	closed   bool
	base     *Base // set while the parent runs a primary agent's setup

	evMu     sync.Mutex
	evQueue  []SubEvent
	pumping  bool
	evClosed bool
	events   chan SubEvent
	stop     chan struct{} // closed by Close: the pump gives up
	pumpWG   sync.WaitGroup
	once     sync.Once

	wg sync.WaitGroup // one per run goroutine
}

// child is one sub-agent. Its fields are guarded by Runner.mu; ag is only
// used by the goroutine of its current run.
type child struct {
	id   string
	def  agents.Def
	ag   *Agent
	base context.Context // values of the Start ctx, never its cancellation

	fromModel bool
	step      int // the parent's step that launched (or last followed up) it
	state     string
	next      string             // the user text of the next run
	inbox     []string           // follow-ups that arrived while it ran
	cancel    context.CancelFunc // set while a run goroutine exists
}

func NewRunner(opts RunnerOptions) *Runner {
	if opts.MaxParallel <= 0 {
		opts.MaxParallel = defaultMaxParallel
	}
	r := &Runner{opts: opts, defs: map[string]agents.Def{}, children: map[string]*child{},
		events: make(chan SubEvent), stop: make(chan struct{}), idle: make(chan struct{}), isIdle: true}
	close(r.idle)
	for _, d := range opts.Defs {
		r.defs[d.Name] = d
	}
	return r
}

// SubDefs are the agents that can run as sub-agents, sorted by name.
func (r *Runner) SubDefs() []agents.Def {
	var out []agents.Def
	for _, d := range r.opts.Defs {
		if d.IsSub() {
			out = append(out, d)
		}
	}
	return out
}

// Events delivers every sub-agent's events, in order per sub-agent. It must
// be read until Close: undelivered events pile up in memory (never blocking
// a sub-agent or the caller of Start). Close closes it.
func (r *Runner) Events() <-chan SubEvent { return r.events }

// Start launches agent def on prompt and returns its ID (its session ID)
// at once. With sessionID set it sends prompt as a follow-up to that
// sub-agent instead, under the agent it already has: queued for its current
// run, or as a new run on its session if it has finished. fromModel marks
// launches by the main model: CancelFromModel stops those. ctx only lends
// its values; its cancellation does not stop the sub-agent.
func (r *Runner) Start(ctx context.Context, def, description, prompt, sessionID string, fromModel bool) (string, error) {
	return r.StartWith(ctx, def, description, prompt, sessionID, fromModel, nil)
}

// StartWith is Start for a launch that begins a step of the parent session
// (an @name launch). begin is called once everything that can fail before
// the sub-agent exists has been resolved (agent, model, session), and its
// step is the one the sub-agent's report belongs to; a launch that fails
// before that leaves no step and begins nothing. nil begin: the step the
// launch happens in (the running turn's for the model, else the newest).
func (r *Runner) StartWith(ctx context.Context, def, description, prompt, sessionID string, fromModel bool, begin func() (int, error)) (string, error) {
	r.admission.Lock()
	defer r.admission.Unlock()
	if r.isClosed() {
		return "", errClosed
	}
	if sessionID != "" {
		step := r.launchStep(fromModel)
		if begin != nil {
			if !r.hasChild(sessionID) {
				return "", fmt.Errorf("unknown sub-agent session %q", sessionID)
			}
			var err error
			if step, err = begin(); err != nil {
				return "", err
			}
		}
		return r.followUp(sessionID, prompt, fromModel, step)
	}
	d, ok := r.defs[def]
	if !ok || !d.IsSub() {
		names := make([]string, 0)
		for _, s := range r.SubDefs() {
			names = append(names, s.Name)
		}
		return "", fmt.Errorf("unknown agent %q; available: %s", def, strings.Join(names, ", "))
	}
	p := r.opts.Parent
	prov, model := p.Provider, p.Model
	if d.Model != "" {
		if r.opts.Resolve == nil {
			return "", d.ModelError(fmt.Errorf("agent %s: cannot resolve model %s", d.Name, d.Model))
		}
		var err error
		if prov, model, err = r.opts.Resolve(d.Model); err != nil {
			return "", d.ModelError(fmt.Errorf("agent %s: %w", d.Name, err))
		}
	}
	parentID := ""
	if p.Session != nil {
		parentID = p.Session.Metadata().ID
	}
	step := 0
	if begin == nil {
		step = r.launchStep(fromModel)
	} else if p.Session != nil {
		step = p.Session.NextStep()
	}
	sess, err := r.opts.Store.NewChildOf(p.Dir, model, parentID, description, step)
	if err != nil {
		return "", err
	}
	if begin != nil {
		n, err := begin()
		if err == nil && n != step {
			err = errors.New("the session changed while the sub-agent started")
		}
		if err != nil {
			r.opts.Store.Remove(sess.Meta.ID)
			return "", err
		}
	}
	tools, extra, rules := p.Tools, p.Extra, p.Rules
	r.mu.Lock()
	if b := r.base; b != nil {
		tools, extra, rules = b.Tools, b.Extra, b.Rules
	}
	r.mu.Unlock()
	allowed := toolFilter(d.Tools)
	ag := &Agent{
		Provider: prov,
		Model:    model,
		Tools:    tool.NewRegistry(filterTools(tools.List(), allowed)...),
		Rules:    rules.With(d.Rules),
		// The config's choice of file tools holds for sub-agents too.
		ToolSwitches: p.ToolSwitches,
		Session:      sess,
		Dir:          p.Dir,
		Project:      p.Project,
		Plan:         p.Plan,
		LSP:          p.LSP,
		Prompt:       d.Prompt,

		Instructions: p.Instructions,
		Steps:        d.Steps,

		Sleep: p.Sleep, Jitter: p.Jitter, Now: p.Now,

		Temperature: d.Temperature,

		// Own session and window, the same settings and summarizer.
		Compaction: p.Compaction, Summarizer: p.Summarizer, SummarizerWindow: p.SummarizerWindow,
	}
	// A variant comes with the agent's own model; without one it runs the
	// parent's model and effort.
	ag.Effort = d.Variant
	if d.Model == "" {
		ag.Effort = p.Effort
	}
	switch {
	case d.Model == "":
		ag.Window = p.Window
	case r.opts.Window != nil:
		ref, window := d.Model, r.opts.Window
		ag.Window = func() int { return window(ref) }
	}
	if extra != nil {
		ag.Extra = func() []tool.Tool { return filterTools(extra(), allowed) }
	}
	c := &child{id: sess.Meta.ID, def: d, ag: ag, base: context.WithoutCancel(ctx), fromModel: fromModel, step: step, next: prompt}
	// Its snapshots belong to the parent's session, under the step that
	// launched it (or last followed it up).
	ag.Snap, ag.SnapAt = p.Snap, p.SnapAt
	if p.Session != nil {
		ag.snapTo = func() (*session.Session, int) {
			r.mu.Lock()
			defer r.mu.Unlock()
			return p.Session, c.step
		}
	}
	ag.inbox = func() []provider.Message { return r.takeInbox(c) }

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return "", errClosed
	}
	r.children[c.id] = c
	r.schedule(c)
	return c.id, nil
}

// Base is the plain setup sub-agents start from: the tools, MCP tools and
// rules of the config, whatever agent (BUILD with settings of its own, PLAN
// or a primary agent) runs the main chat.
type Base struct {
	Tools *tool.Registry
	Extra func() []tool.Tool
	Rules permission.Rules
}

// SetBase makes sub-agents started from now on use b instead of the
// parent's current tools, Extra and rules; nil means the parent's.
func (r *Runner) SetBase(b *Base) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.base = b
}

// Base is the setup set by SetBase, nil when there is none.
func (r *Runner) Base() *Base {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.base
}

var errClosed = errors.New("sub-agents are shut down")

func (r *Runner) isClosed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.closed
}

// launchStep is the parent's step a launch right now belongs to: the running
// turn's when the model launches, the newest step for @name.
func (r *Runner) launchStep(fromModel bool) int {
	p := r.opts.Parent
	if p == nil {
		return 0
	}
	if fromModel {
		if s := int(p.turnStep.Load()); s > 0 {
			return s
		}
	}
	if p.Session != nil {
		return p.Session.Step()
	}
	return 0
}

func (r *Runner) hasChild(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.children[id]
	return ok
}

func (r *Runner) followUp(id, prompt string, fromModel bool, step int) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return "", errClosed
	}
	c, ok := r.children[id]
	if !ok {
		return "", fmt.Errorf("unknown sub-agent session %q", id)
	}
	switch c.state {
	case StateQueued, StateWaiting, StateRunning:
		c.inbox = append(c.inbox, prompt)
		c.step = max(c.step, step)
	default:
		c.fromModel, c.step, c.next = fromModel, step, prompt
		r.schedule(c)
	}
	return id, nil
}

// takeInbox hands a running child's follow-ups to its loop.
func (r *Runner) takeInbox(c *child) []provider.Message {
	r.mu.Lock()
	defer r.mu.Unlock()
	var msgs []provider.Message
	for _, t := range c.inbox {
		msgs = append(msgs, provider.Message{Role: provider.User, Content: t})
	}
	c.inbox = nil
	return msgs
}

// schedule runs c if a slot is free, else queues it. r.mu is held.
func (r *Runner) schedule(c *child) {
	if r.isIdle {
		r.isIdle = false
		r.idle = make(chan struct{})
	}
	if r.running < r.opts.MaxParallel {
		r.launch(c)
		return
	}
	r.queue = append(r.queue, c)
	r.setState(c, StateQueued, nil)
}

// launch starts a run goroutine for c in a free slot. r.mu is held.
func (r *Runner) launch(c *child) {
	r.running++
	ctx, cancel := context.WithCancel(c.base)
	c.cancel = cancel
	text := c.next
	c.next = ""
	if c.def.Model != "" && r.opts.Ensure != nil {
		r.setState(c, StateWaiting, nil)
	} else {
		r.setState(c, StateRunning, nil)
	}
	r.wg.Add(1)
	go r.run(ctx, cancel, c, text)
}

// setState records and announces a state. r.mu is held, so state events
// keep their order even across runs of the same child.
func (r *Runner) setState(c *child, state string, err error) {
	c.state = state
	r.emit(SubEvent{ID: c.id, Agent: c.def.Name, Ev: SubStateEvent{ID: c.id, State: state, Err: err}})
}

func (r *Runner) run(ctx context.Context, cancel context.CancelFunc, c *child, text string) {
	defer r.wg.Done()
	defer cancel()
	if c.def.Model != "" && r.opts.Ensure != nil {
		if err := r.opts.Ensure(ctx, c.def.Model); err != nil {
			r.finish(ctx, c, c.def.ModelError(err))
			return
		}
		r.mu.Lock()
		r.setState(c, StateRunning, nil)
		r.mu.Unlock()
	}
	for {
		done := r.turn(ctx, c, text)
		if done.Err != nil || ctx.Err() != nil {
			r.finish(ctx, c, done.Err)
			return
		}
		r.mu.Lock()
		if len(c.inbox) > 0 {
			// Follow-ups that came during the last request: one more run.
			text = strings.Join(c.inbox, "\n\n")
			c.inbox = nil
			r.mu.Unlock()
			continue
		}
		r.finishLocked(c, StateDone, report(c.ag.Session), nil)
		r.mu.Unlock()
		return
	}
}

// turn runs one Run of the child's agent, forwarding its events, and
// returns its TurnDoneEvent.
func (r *Runner) turn(ctx context.Context, c *child, text string) TurnDoneEvent {
	out := make(chan Event)
	ctx = usage.WithKind(ctx, "sub")
	go func() {
		c.ag.Run(ctx, text, out)
		close(out)
	}()
	var done TurnDoneEvent
	for ev := range out {
		if d, ok := ev.(TurnDoneEvent); ok {
			done = d
		}
		r.emit(SubEvent{ID: c.id, Agent: c.def.Name, Ev: ev})
	}
	return done
}

// report is the final answer of the last run.
func report(s *session.Session) string {
	if v := s.View(); len(v) > 0 && v[len(v)-1].Role == provider.Assistant {
		return v[len(v)-1].Content
	}
	return ""
}

// finish ends a run that stopped early: cancelled if ctx was, else failed.
func (r *Runner) finish(ctx context.Context, c *child, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ctx.Err() != nil {
		r.finishLocked(c, StateCancelled, "", nil)
		return
	}
	if err == nil {
		err = errors.New("stopped")
	}
	r.finishLocked(c, StateFailed, "", err)
}

// finishLocked ends c's run: it frees the slot, queues the result, announces
// the state and starts the next queued child. r.mu is held.
func (r *Runner) finishLocked(c *child, state, rep string, err error) {
	if c.cancel != nil {
		c.cancel = nil
		r.running--
	}
	c.inbox = nil
	switch state {
	case StateFailed:
		rep = "failed: " + err.Error()
	case StateCancelled:
		rep = StateCancelled
	}
	r.results = append(r.results, Report{Step: c.step, Message: provider.Message{
		Role:    provider.User,
		Content: compact.BackgroundResult(c.def.Name, c.id, rep),
	}})
	r.setState(c, state, err)
	if state != StateCancelled {
		r.emit(SubEvent{ID: c.id, Agent: c.def.Name, Ev: SubDoneEvent{ID: c.id, Report: rep, FromModel: c.fromModel}})
	}
	for r.running < r.opts.MaxParallel && len(r.queue) > 0 {
		next := r.queue[0]
		r.queue = r.queue[1:]
		r.launch(next)
	}
	if r.running == 0 && len(r.queue) == 0 && !r.isIdle {
		r.isIdle = true
		close(r.idle)
	}
}

// Pending is the number of finished reports TakeResults would return. An
// auto-turn with nothing pending has nothing to answer.
func (r *Runner) Pending() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.results)
}

// Wait blocks until no sub-agent runs, waits for its model or is queued, or
// until ctx ends.
func (r *Runner) Wait(ctx context.Context) error {
	r.mu.Lock()
	idle := r.idle
	r.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close shuts the Runner down: every sub-agent is cancelled (@ launches
// too) and waited for, Start fails from then on, undelivered events are
// dropped and Events is closed. It returns once every goroutine of the
// Runner has ended, even if Events is no longer read. Safe to call twice.
func (r *Runner) Close() {
	r.once.Do(func() {
		r.admission.Lock()
		r.mu.Lock()
		r.closed = true
		queued := r.queue
		r.queue = nil
		for _, c := range queued {
			r.finishLocked(c, StateCancelled, "", nil)
		}
		for _, c := range r.children {
			if c.cancel != nil {
				c.cancel()
			}
		}
		r.mu.Unlock()
		r.admission.Unlock()
		r.wg.Wait()
		r.evMu.Lock()
		r.evClosed = true
		r.evQueue = nil
		r.evMu.Unlock()
		close(r.stop)
		r.pumpWG.Wait()
		close(r.events)
	})
}

// CloseWithin is Close that waits at most d, for quitting when a tool
// ignores its cancellation. It reports whether closing finished; if not,
// it goes on in the background. Every call is bounded, a second one too.
func (r *Runner) CloseWithin(d time.Duration) bool {
	done := make(chan struct{})
	go func() { r.Close(); close(done) }()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-done:
		return true
	case <-t.C:
		return false
	}
}

// TakeResults returns the reports finished since the last call, in
// completion order, as background-result user messages. Each is returned
// once. Cancelled sub-agents report "cancelled", so the model is not left
// waiting.
func (r *Runner) TakeResults() []provider.Message {
	var out []provider.Message
	for _, rep := range r.TakeReports() {
		out = append(out, rep.Message)
	}
	return out
}

// Report is a finished sub-agent's result and the step of the parent
// session that launched it, which the result belongs to.
type Report struct {
	Message provider.Message
	Step    int
}

// TakeReports is TakeResults with the launching step of each result.
func (r *Runner) TakeReports() []Report {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.results
	r.results = nil
	return out
}

// CancelFromModel stops every sub-agent the main model launched: queued
// ones at once, running ones as soon as their run sees the cancellation.
// Sub-agents launched with @ keep running.
func (r *Runner) CancelFromModel() {
	r.mu.Lock()
	defer r.mu.Unlock()
	var kept, dropped []*child
	for _, c := range r.queue {
		if c.fromModel {
			dropped = append(dropped, c)
		} else {
			kept = append(kept, c)
		}
	}
	r.queue = kept
	for _, c := range dropped {
		r.finishLocked(c, StateCancelled, "", nil)
	}
	for _, c := range r.children {
		if c.fromModel && c.cancel != nil {
			c.cancel()
		}
	}
}

// Always is "always" for the asks of one sub-agent's PermissionEvent: what is
// saved counts for the project, the rest in that agent's rules only. Call it
// before answering the event.
func (r *Runner) Always(id string, asks []permission.Request) error {
	r.mu.Lock()
	c, ok := r.children[id]
	r.mu.Unlock() // saving may wait for another process
	if !ok {
		return fmt.Errorf("unknown sub-agent session %q", id)
	}
	return c.ag.Rules.Always(asks)
}

// emit queues e for Events without blocking. One pump goroutine at a time
// delivers the queue in order, and ends when it is empty.
func (r *Runner) emit(e SubEvent) {
	r.evMu.Lock()
	defer r.evMu.Unlock()
	if r.evClosed {
		return
	}
	r.evQueue = append(r.evQueue, e)
	if !r.pumping {
		r.pumping = true
		r.pumpWG.Add(1)
		go r.pump()
	}
}

func (r *Runner) pump() {
	defer r.pumpWG.Done()
	for {
		r.evMu.Lock()
		if len(r.evQueue) == 0 {
			r.pumping = false
			r.evQueue = nil
			r.evMu.Unlock()
			return
		}
		e := r.evQueue[0]
		r.evQueue[0] = SubEvent{}
		r.evQueue = r.evQueue[1:]
		r.evMu.Unlock()
		select {
		case r.events <- e:
		case <-r.stop:
			r.evMu.Lock()
			r.pumping = false
			r.evMu.Unlock()
			return
		}
	}
}

// toolFilter is a sub-agent's tool filter: the agent's tools map, with
// subagent always off, so sub-agents never nest.
func toolFilter(tools map[string]bool) func(string) bool {
	on := toolsMap(tools)
	return func(name string) bool { return name != "subagent" && on(name) }
}

// FilterTools keeps the tools an agent definition's tools map leaves on, as
// a primary agent uses them (subagent included unless the map turns it off).
func FilterTools(ts []tool.Tool, tools map[string]bool) []tool.Tool {
	return filterTools(ts, toolsMap(tools))
}

// EnableGlobalDefaultOff turns on, in each agent definition, the tools that
// are off by default and that the global config's tools map names with true
// (todowrite), unless the definition's own tools map says something about
// them. Call it once on the definitions before they are used.
func EnableGlobalDefaultOff(defs []agents.Def, rules permission.Rules) {
	for _, name := range tool.DefaultOff {
		by := rules.Deciding(name)
		if by.Source == "" || by.Action != name || by.Effect != permission.Allow {
			continue // not named by the config, or not turned on
		}
		for i := range defs {
			if mentions(defs[i].Tools, name) {
				continue
			}
			if defs[i].Tools == nil {
				defs[i].Tools = map[string]bool{}
			}
			defs[i].Tools[name] = true
		}
	}
}

// mentions reports whether a tools map has an entry for name: its own or a
// glob that covers it.
func mentions(tools map[string]bool, name string) bool {
	for p := range tools {
		if strings.ContainsAny(p, "*?[") {
			if ok, _ := path.Match(p, name); ok {
				return true
			}
		} else if permission.NormalizeAction(p) == name {
			return true
		}
	}
	return false
}

// toolsMap applies an agent's tools map: an exact name wins, then the
// longest matching glob ("mcp_*"); tools not named stay on, except those
// that are off by default (tool.DefaultOff), which only their own name turns on. Names are
// opencode's: bash is shell, write, edit, patch and apply_patch are the
// edit tools (edit and write), task is subagent. Several spellings of one
// tool in the map leave it off if any of them does.
func toolsMap(tools map[string]bool) func(string) bool {
	exact := map[string]bool{}
	globs := map[string]bool{}
	for p, on := range tools {
		if strings.ContainsAny(p, "*?[") {
			globs[p] = on
			continue
		}
		p = permission.NormalizeAction(p)
		if had, ok := exact[p]; ok && !had {
			continue
		}
		exact[p] = on
	}
	pats := make([]string, 0, len(globs))
	for p := range globs {
		pats = append(pats, p)
	}
	sort.Slice(pats, func(i, j int) bool {
		if len(pats[i]) != len(pats[j]) {
			return len(pats[i]) > len(pats[j])
		}
		return pats[i] < pats[j]
	})
	return func(name string) bool {
		if on, ok := exact[permission.NormalizeAction(name)]; ok {
			return on
		}
		if tool.IsDefaultOff(name) {
			return false // only its own name turns it on, not "*" or a glob
		}
		for _, p := range pats {
			if ok, _ := path.Match(p, name); ok {
				return globs[p]
			}
		}
		return true
	}
}

func filterTools(ts []tool.Tool, allowed func(string) bool) []tool.Tool {
	var out []tool.Tool
	for _, t := range ts {
		if allowed(t.Name()) {
			out = append(out, t)
		}
	}
	return out
}

// agentOf is the agent name of sub-agent id.
func (r *Runner) agentOf(id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.children[id]; ok {
		return c.def.Name
	}
	return ""
}

// Busy reports whether a sub-agent runs or waits to run: the parent's turn
// may end while it works, and its report starts a later turn.
func (r *Runner) Busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running > 0 || len(r.queue) > 0
}
