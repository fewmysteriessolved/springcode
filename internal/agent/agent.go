// Package agent runs the model/tool loop for one conversation turn.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/instructions"
	"github.com/fewmysteriessolved/springcode/internal/lsp"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/internal/usage"
	"github.com/fewmysteriessolved/springcode/prompts"
)

// Event is anything Run sends to its consumer.
type Event interface{}

type TextEvent struct{ Text string }

type ToolStartEvent struct{ ID, Name, Args string }

type ToolEndEvent struct {
	ID     string
	Result tool.Result
	Err    error
}

// PermissionEvent asks the consumer to approve a tool call. Reply is
// buffered, so answering never blocks.
type PermissionEvent struct {
	ID string
	// Action is that of the last of Asks that isn't another spelling of a
	// command, and Resource its resources joined, or a shell call's command
	// as written.
	Action, Resource string
	Asks             []permission.Request // what came out ask
	Preview          string               // unified diff of the pending change, when the tool can show one
	Reply            chan<- bool
}

// Others is Asks without the one Action and Resource show. A command stands
// for its own shell ask, not for a folder or another spelling.
func (e PermissionEvent) Others() []permission.Request {
	if len(e.Asks) == 0 {
		return nil
	}
	i := mainAsk(e.Asks)
	q := e.Asks[i]
	if (q.Action != "shell" || q.Inner) && strings.Join(q.Resources, "; ") != e.Resource {
		return e.Asks
	}
	return slices.Delete(slices.Clone(e.Asks), i, i+1)
}

// NoAlways reports whether the event must not be answered with "always": all
// of its asks must be possible to remember.
func (e PermissionEvent) NoAlways() bool {
	return len(e.Asks) == 0 || slices.ContainsFunc(e.Asks, func(q permission.Request) bool { return !q.CanAlways() })
}

// QuestionEvent asks the consumer to put the question tool's questions to the
// user. Reply is buffered, so answering never blocks.
type QuestionEvent struct {
	Questions []tool.Question
	Reply     chan<- QuestionReply
}

// QuestionReply is the user's answer: one list of chosen labels (or typed
// text) per question, or a dismissal.
type QuestionReply struct {
	Answers   [][]string
	Dismissed bool
}

// ReasoningEvent is streamed thinking. It is only for display timing: it is
// not stored in the session and not sent back to the model.
type ReasoningEvent struct{ Text, Summary string }

// ToolArgsEvent reports a streamed fragment of tool-call arguments (Bytes
// long). It only marks that output has started; nothing is stored.
type ToolArgsEvent struct{ Bytes int }

// UsageEvent ends one model request. CompletionTokens is the server's count,
// or an estimate (streamed bytes / 4) when Estimated is set.
type UsageEvent struct {
	Breakdown        tokens.Breakdown
	CompletionTokens int
	Estimated        bool
}

// RetryEvent says the request failed and will be sent again after Delay,
// as retry Attempt of Max (Max is 0 while the network is unreachable, which
// has no fixed number). The consumer drops everything this request has
// shown so far (text, reasoning, tool-call fragments): the next attempt
// replaces it as a whole, and none of it is stored. Reason is one clean line.
type RetryEvent struct {
	Attempt, Max int
	Delay        time.Duration
	Reason       string
}

// TurnDoneEvent is always the last event of a Run.
type TurnDoneEvent struct {
	Err         error
	Interrupted bool
}

type Agent struct {
	imgMu        sync.Mutex
	queuedImages []provider.Image
	mentionSeq   atomic.Int64
	// BeforeRequest persists any steering messages accepted by the composer.
	BeforeRequest func(context.Context, chan<- Event) error
	Provider      provider.Provider
	Model         string
	Tools         *tool.Registry
	// ToolSwitches are the tools the config turns on or off by their own
	// name where the permission key hides it: apply_patch, edit
	// and write. They decide which file tools a request offers (policy.go).
	ToolSwitches map[string]bool
	Rules        permission.Rules
	Session      *session.Session
	Dir          string
	Project      project.Project
	// Plan is plan mode: edit and write are not sent, shell and every
	// non-builtin tool always ask and the plan line is appended to the system
	// prompt. Set between turns.
	Plan bool
	// Extra returns tools added to Tools for each request (MCP servers' tools,
	// which come and go while a turn runs). It must be safe to call from the
	// agent's goroutine. nil means none.
	Extra func() []tool.Tool
	// Prompt, when set, follows the system prompt after a blank line (an
	// agent definition's prompt).
	Prompt string
	// Steps limits the tool rounds of one Run; 0 means no limit. When they
	// are used up, one last request without tools asks for the report.
	Steps int
	// Temperature is sent with each request when not nil.
	Temperature *float64
	// Effort is the model variant, sent as reasoning_effort when not "".
	// Set between turns.
	Effort string
	// Runner owns this agent's background sub-agents. Their finished
	// reports join the history at the start of every request. nil means
	// none.
	Runner *Runner
	// Jobs runs the background shell commands of this agent; its finished
	// jobs' notices join the history at the start of every request. nil
	// means none may start (sub-agents).
	Jobs *tool.Jobs
	// LSP reports new language-server errors after a file tool has written;
	// nil means none. It is shared with the sub-agents and stopped by
	// whoever made it.
	LSP *lsp.Manager
	// Instructions returns the instruction files (AGENTS.md and the like)
	// for the system prompt. It is called once at the start of each turn,
	// and the same text is sent with every request of that turn. nil means
	// none.
	Instructions func(ctx context.Context) []instructions.File

	// Window is the model's context window in tokens; nil or 0 means unknown,
	// and then nothing is summarized automatically. It must be safe to call
	// from the agent's goroutine and must not wait.
	Window func() int
	// Compaction is the `compaction` block of the config.
	Compaction compact.Settings
	// Summarizer is where summaries are asked for; nil means this agent's
	// own provider and model. SummarizerWindow is the window of the model
	// Summarizer returned, when known (0 otherwise: this model's is used).
	Summarizer       func() (provider.Provider, string)
	SummarizerWindow func(model string) int
	// Titles has the model write the session's title after the first turn;
	// off, the first message stays the title. TitleModel is where that is
	// asked (nil, or a nil provider: this agent's own), OnTitle is called
	// when a title was written. Sub-agents do none of it.
	Titles     bool
	TitleModel func() (provider.Provider, string)
	OnTitle    func()
	title      *titleJob

	// Stall is the `stall_check` config; off, a turn that ends without a tool
	// call just ends. StallModel is where the verdict is asked for (nil, or a
	// nil provider: this agent's own), StallNote reports a failed check.
	Stall      StallSettings
	StallModel func() (provider.Provider, string)
	StallNote  func(string)
	// asking counts the question dialogs open: the turn waits on the user.
	asking atomic.Int32

	// KeepPartial is for --print, where text goes out as it streams and cannot
	// be taken back: once a request has sent text, a failure ends the turn
	// (the partial answer is kept) instead of being retried.
	KeepPartial bool
	// Interactive is set when a UI reads the events and can answer a
	// QuestionEvent; without it the question tool returns an error.
	Interactive bool
	// Sleep waits for a retry; nil means a timer. It returns ctx's error
	// when ctx ends first.
	Sleep func(ctx context.Context, d time.Duration) error
	// Jitter returns [0,1) to spread retry waits over 0.8 to 1.2 times
	// their length; nil means a random value.
	Jitter func() float64
	// Now is the clock of the retry policy; nil means time.Now.
	Now func() time.Time

	// Snap saves the project's files as a tree and returns its hash (the
	// tracker's Take); nil means no snapshots. Around the tool calls of a
	// model response that may change files, the main agent and every
	// sub-agent call it: before the first and after the last, and the pair
	// is written to the session when the trees differ.
	Snap func(ctx context.Context) (string, error)
	// SnapAt is Snap that also returns when the tree was taken (a sequence
	// number and Unix nanoseconds); when set it is used instead of Snap.
	SnapAt func(ctx context.Context) (tree string, seq, at int64, err error)

	// snapTo is where a sub-agent's snapshots go: its parent's session and
	// the step that launched it. nil means this agent's own session and step.
	snapTo func() (*session.Session, int)

	// inbox returns follow-up messages queued for a sub-agent while it
	// runs; they join the history like Runner's results.
	inbox func() []provider.Message

	// turnStep is the session step the running turn belongs to, set when
	// Run starts (an auto-turn: from the reports it answers).
	turnStep atomic.Int64

	cs cstate

	instrMu   sync.Mutex
	lastInstr string // the instruction text loaded last
}

// UsageMeta tells the usage log where a request of this agent comes from:
// its project root, its session at the moment the request starts, and kind.
func (a *Agent) UsageMeta(kind string) func() usage.Meta {
	return func() usage.Meta {
		m := usage.Meta{Project: a.Project.Root, Kind: kind}
		if a.Session != nil {
			m.Session = a.Session.Metadata().ID
		}
		return m
	}
}

const interrupted = "[interrupted]"

// SystemPrompt is the embedded system prompt with the environment filled in.
func SystemPrompt(dir string) string {
	return strings.NewReplacer(
		"${DIR}", dir,
		"${DATE}", time.Now().Format("2006-01-02"),
		"${PLATFORM}", runtime.GOOS,
	).Replace(prompts.System())
}

// SystemText is the system prompt actually sent, built from its parts in
// one order, each after a blank line: the system prompt, Prompt, the
// instructions (the text of instructions.Render) and in plan mode the plan
// line. With no instructions it is what it was before there were any; "" is
// also the text that the System row of the context breakdown measures.
func (a *Agent) SystemText(instructions string) string {
	names := a.sentNames()
	s := prompts.Render(SystemPrompt(a.Dir), names)
	if a.Prompt != "" {
		s += "\n\n" + prompts.Render(a.Prompt, names)
	}
	if instructions != "" {
		s += "\n\n" + instructions
	}
	if a.Plan {
		// The plan line names the tools plan mode takes away, so it renders
		// with the registry's tools, before the plan filter.
		s += "\n\n" + strings.TrimSpace(prompts.Render(prompts.Plan(), a.registryNames()))
	}
	return s
}

// LoadInstructions reads the instruction files now and returns their text
// as the system prompt has it ("" when there are none). It also becomes
// what LastInstructions returns.
func (a *Agent) LoadInstructions(ctx context.Context) string {
	text := ""
	if a.Instructions != nil {
		text = instructions.Render(a.Instructions(ctx))
	}
	if ctx.Err() == nil { // a cancelled turn found only what was last known
		a.instrMu.Lock()
		a.lastInstr = text
		a.instrMu.Unlock()
	}
	return text
}

// LastInstructions is the instruction text loaded last: the one the latest
// turn sent, or the startup load before any turn.
func (a *Agent) LastInstructions() string {
	a.instrMu.Lock()
	defer a.instrMu.Unlock()
	return a.lastInstr
}

// postWrite is the language-server check for file tools, or nil: plan mode
// never starts a server.
func (a *Agent) postWrite() func(context.Context, string, string) string {
	if a.LSP == nil || a.Plan {
		return nil
	}
	return a.LSP.Hook
}

// sessionID is the ID of the agent's session, "" without one.
func (a *Agent) sessionID() string {
	if a.Session == nil {
		return ""
	}
	return a.Session.Metadata().ID
}

// Registry is the tools of the next request: Tools plus Extra. On a name
// collision the earlier tool wins.
func (a *Agent) Registry() *tool.Registry {
	if a.Extra == nil {
		return a.withFileTools(a.Tools)
	}
	r, _ := tool.Combine(a.Tools.List(), a.Extra())
	return a.withFileTools(r)
}

// ToolDefs is the tool list the next request sends: edit and write are left
// out in plan mode.
func (a *Agent) ToolDefs() []provider.ToolDef { return a.DefsOf(a.Registry()) }

// DefsOf is the tool list sent for registry r, each description rendered
// for the tools sent.
func (a *Agent) DefsOf(r *tool.Registry) []provider.ToolDef {
	defs := r.Defs()
	if a.Plan || !a.Interactive {
		out := defs[:0:0]
		for _, d := range defs {
			// Plan mode drops the tools that change files; a run without a
			// user to answer (--print, sub-agents) drops question.
			if !(a.Plan && planBlocked(d.Name)) && !(!a.Interactive && d.Name == "question") {
				out = append(out, d)
			}
		}
		defs = out
	}
	names := make([]string, len(defs))
	for i, d := range defs {
		names[i] = d.Name
	}
	if a.Jobs != nil {
		// Not a tool: the placeholder of text about background jobs, which
		// a sub-agent (no Jobs) does not get.
		names = append(names, "background")
	}
	for i := range defs {
		if defs[i].Name == "shell" && a.Jobs == nil {
			defs[i].Schema = tool.WithoutProperty(defs[i].Schema, "background")
		}
		defs[i].Description = renderEmbedded(defs[i].Name, defs[i].Description, names)
	}
	return defs
}

// renderEmbedded renders only springcode's own text of a built-in tool's
// description: its embedded prompt. What a tool appends after it (user skill
// and sub-agent descriptions) and the descriptions of MCP tools are left as
// they are.
func renderEmbedded(name, desc string, names []string) string {
	if !slices.Contains(tool.Names, name) {
		return desc
	}
	raw := prompts.Tool(name)
	for _, prefix := range []string{raw, strings.TrimRight(raw, "\n")} {
		if strings.HasPrefix(desc, prefix) {
			return prompts.Render(prefix, names) + desc[len(prefix):]
		}
	}
	return desc
}

// registryNames is the names of the registry's tools, plan filter or not.
// Without tools (a bare Agent) it is every built-in name.
func (a *Agent) registryNames() []string {
	if a.Tools == nil {
		var names []string
		for _, n := range tool.Names {
			if n != "apply_patch" || usesPatch(a.Model) {
				names = append(names, n)
			}
		}
		return names
	}
	var names []string
	for _, d := range a.Registry().Defs() {
		names = append(names, d.Name)
	}
	return names
}

// sentNames is the names of the tools the next request sends.
func (a *Agent) sentNames() []string {
	var names []string
	for _, n := range a.registryNames() {
		if !a.Plan || !planBlocked(n) {
			names = append(names, n)
		}
	}
	return names
}

func planBlocked(name string) bool { return name == "edit" || name == "write" || name == "apply_patch" }

// Run appends userText to the session and loops until the model answers
// without tool calls, ctx is cancelled or an error occurs. An empty
// userText adds no user message: the turn answers the sub-agent results
// that are pending, and sends nothing when there are none. The last event sent is always a TurnDoneEvent.
// When ctx is cancelled, the sub-agents the model launched are cancelled too.
func (a *Agent) Run(ctx context.Context, userText string, out chan<- Event) {
	a.title = nil
	err, intr := a.loop(ctx, userText, out)
	if j := a.title; j != nil {
		a.title = nil
		// Named in the background, after a turn that went through.
		if err == nil && !intr && ctx.Err() == nil {
			// The goroutine touches no state of the agent, not through the
			// usage wrappers either: their meta is fixed here.
			j.prov, j.model, j.titleModel, j.onTitle = a.Provider, a.Model, a.TitleModel, a.OnTitle
			j.meta = a.UsageMeta("title")()
			go a.nameSession(*j)
		}
	}
	if ctx.Err() != nil && a.Runner != nil {
		a.Runner.CancelFromModel()
	}
	done := TurnDoneEvent{Err: err, Interrupted: intr}
	if ctx.Err() == nil {
		select {
		case out <- done:
		case <-ctx.Done():
			a.sendDoneCancelled(out, done)
		}
		return
	}
	a.sendDoneCancelled(out, done)
}

// sendDoneCancelled gives a consumer that is still reading a short grace
// period to receive the final event, but never blocks forever.
func (a *Agent) sendDoneCancelled(out chan<- Event, done TurnDoneEvent) {
	select {
	case out <- done:
	case <-time.After(time.Second):
	}
}

func (a *Agent) emit(ctx context.Context, out chan<- Event, e Event) bool {
	select {
	case out <- e:
		return true
	case <-ctx.Done():
		return false
	}
}

// QueueImages attaches images to the next typed user message (clipboard
// pastes, which have no file for the read tool to open).
func (a *Agent) QueueImages(images []provider.Image) {
	a.imgMu.Lock()
	a.queuedImages = images
	a.imgMu.Unlock()
}

func (a *Agent) takeImages() []provider.Image {
	a.imgMu.Lock()
	defer a.imgMu.Unlock()
	images := a.queuedImages
	a.queuedImages = nil
	return images
}

// ResolveMentions turns user text into the user message an idle submission
// would add: each @path mention is read through the permission-checked read
// tool (limits, line ranges, folders) and attached after the text; a denied
// read attaches nothing. Used for idle submissions and for messages delivered
// mid-turn. It returns the context's error if the turn is cancelled.
func (a *Agent) ResolveMentions(ctx context.Context, out chan<- Event, userText string, images []provider.Image) (provider.Message, error) {
	return a.resolveMentions(ctx, out, userText, images, true)
}

func (a *Agent) resolveMentions(ctx context.Context, out chan<- Event, userText string, images []provider.Image, midTurn bool) (provider.Message, error) {
	step := int(a.turnStep.Load())
	var seq int64
	if midTurn {
		seq = a.mentionSeq.Add(1) // tool-call ids stay unique within the step
	}
	content := userText
	seen := map[string]bool{}
	for i, mention := range project.FileMentions(userText) {
		word := mention.Text
		if seen[word] || a.Tools == nil {
			continue
		}
		seen[word] = true
		args := map[string]any{"path": mention.Path}
		if mention.First > 0 {
			args["offset"] = mention.First
			args["limit"] = mention.Last - mention.First + 1
		}
		raw, _ := json.Marshal(args)
		id := fmt.Sprintf("mention-%d-%d", step, i)
		if midTurn {
			id = fmt.Sprintf("mention-%d-m%d-%d", step, seq, i)
		}
		body, ok := a.runOne(ctx, out, a.Tools, provider.ToolCall{ID: id, Name: "read", Args: string(raw)})
		if !ok {
			return provider.Message{}, ctx.Err()
		}
		content += "\n\n" + word + ":\n" + body.Output
		images = append(images, body.Images...)
	}
	return provider.Message{Role: provider.User, Content: content, Images: images}, nil
}

func (a *Agent) loop(ctx context.Context, userText string, out chan<- Event) (error, bool) {
	if userText == "" && (a.Runner == nil || a.Runner.Pending() == 0) {
		// An auto-turn whose results an earlier request already took:
		// there is nothing to answer, so no request is sent.
		return nil, false
	}
	step := 0
	if userText != "" {
		// A typed message makes earlier undos final and starts a step.
		if err := a.Session.Commit(); err != nil {
			return err, false
		}
		n, err := a.Session.BeginStep(userText, "")
		if err != nil {
			return err, false
		}
		step = n
		a.turnStep.Store(int64(step))
		a.cs.mu.Lock()
		a.cs.autoFailed = false // a new message: automatic compaction may try again
		a.cs.mu.Unlock()
		msg, err := a.resolveMentions(ctx, out, userText, a.takeImages(), false)
		if err != nil {
			return err, ctx.Err() != nil
		}
		if err := a.add(msg); err != nil {
			return err, false
		}
		if a.Session.Metadata().Title == "" {
			if err := a.Session.SetTitle(userText); err != nil {
				return err, false
			}
			if a.Titles {
				a.title = &titleJob{sess: a.Session, first: a.Session.Metadata().Title, text: userText}
			}
		}
	}
	a.cs.mu.Lock()
	a.cs.floor = 0 // the growth rule is per turn
	a.cs.mu.Unlock()
	instr := a.LoadInstructions(ctx)
	system := a.SystemText(instr)
	rounds, asked, stalls := 0, false, 0
	for {
		pend := a.pending()
		if step == 0 {
			// An auto-turn belongs to the latest step among the reports it
			// answers.
			for _, p := range pend {
				step = max(step, p.step)
			}
			if step == 0 {
				step = a.Session.Step()
			}
			a.turnStep.Store(int64(step))
		}
		hidden := len(pend) > 0
		for _, p := range pend {
			if err := a.Session.AppendStep(p.msg, p.step); err != nil {
				return err, false
			}
			hidden = hidden && !a.Session.StepVisible(p.step)
		}
		if hidden && userText == "" && rounds == 0 {
			// Reports of undone steps only: nothing to answer.
			return nil, false
		}
		final := a.Steps > 0 && rounds >= a.Steps
		if final && !asked {
			asked = true
			if err := a.add(provider.Message{Role: provider.User, Content: prompts.AgentReport()}); err != nil {
				return err, false
			}
		}
		reg := a.Registry()
		defs := a.DefsOf(reg)
		if final {
			defs = nil
		}
		if a.autoCompact(ctx, out, system, defs) {
			return a.saveInterrupted(""), true
		}
		var chat []provider.Message
		if a.BeforeRequest != nil {
			if err := a.BeforeRequest(ctx, out); err != nil {
				return err, ctx.Err() != nil
			}
		}
		var nums []int
		build := func() provider.Request {
			chat, nums = a.Session.ViewWithNumbers()
			return provider.Request{
				Model:    a.Model,
				Messages: append([]provider.Message{{Role: provider.System, Content: system}}, chat...),
				Tools:    defs,

				Temperature:     a.Temperature,
				ReasoningEffort: a.Effort,
			}
		}
		r, err, intr := a.request(ctx, out, build, system)
		if err != nil || intr {
			return err, intr
		}
		total := 0
		if r.prompt > 0 {
			total = r.prompt + r.completion
		}
		a.noteServer(system, defs, chat, nums, total)
		text, calls, prompt, completion, streamed := &r.text, r.calls, r.prompt, r.completion, r.streamed
		b := tokens.Measure(a.SystemText(""), instr, defs, reg.Source, chat, prompt)
		ue := UsageEvent{Breakdown: b, CompletionTokens: completion}
		if completion == 0 && streamed > 0 {
			ue.CompletionTokens, ue.Estimated = max(streamed/4, 1), true
		}
		if !a.emit(ctx, out, ue) {
			return a.saveInterrupted(text.String()), true
		}
		// After the report request, tool calls are dropped: none were offered.
		if len(calls) == 0 || final {
			if err := a.add(provider.Message{Role: provider.Assistant, Content: text.String()}); err != nil {
				return err, false
			}
			if !final && a.stalled(ctx, out, stalls) {
				stalls++
				continue
			}
			// The next message starts from a conversation that fits. A
			// sub-agent's last answer is its report: it stays the last message.
			if a.inbox != nil {
				return nil, false
			}
			return nil, a.autoCompact(ctx, out, system, defs)
		}
		if intr, err := a.runTools(ctx, out, reg, text.String(), calls); intr || err != nil {
			return err, intr
		}
		rounds++
	}
}

// attempt is what one try of a request produced.
type attempt struct {
	text                         strings.Builder
	calls                        []provider.ToolCall
	prompt, completion, streamed int
	err                          error // the request failed: Stream's or the stream's error
	cancelled                    bool
}

// request sends req and reads its answer, sending it again, as a whole,
// when it fails in a way that may pass. A failed try is dropped: its text,
// reasoning and tool-call fragments are neither stored nor kept, and the
// consumer is told through RetryEvent. Everything a try sends is identical:
// the pending reports and follow-ups were taken into the session before
// the first try. It returns an error or interrupted instead of an attempt
// when the turn ends.
func (a *Agent) request(ctx context.Context, out chan<- Event, build func() provider.Request, system string) (*attempt, error, bool) {
	var bo provider.Backoff // per request: each request starts its delays over
	var ov overflowState
	req := build()
	for {
		r := a.try(ctx, out, req)
		if r.cancelled {
			if r.err != nil && r.text.Len() == 0 { // the start failed because of the cancel
				return nil, nil, true
			}
			return nil, a.saveInterrupted(r.text.String()), true
		}
		if r.err == nil {
			return r, nil, false
		}
		sent := r.text.Len() > 0
		if provider.Classify(r.err) == provider.Overflow && !(a.KeepPartial && sent) {
			retry, err, cancelled := a.onOverflow(ctx, out, &ov, req, system, r.err)
			switch {
			case cancelled:
				return nil, a.saveInterrupted(r.text.String()), true
			case err != nil:
				if sent {
					if saveErr := a.saveInterrupted(r.text.String()); saveErr != nil {
						return nil, saveErr, false
					}
					return nil, err, true
				}
				return nil, err, false
			case retry:
				if !a.emit(ctx, out, RetryEvent{Reason: provider.Reason(r.err)}) {
					return nil, a.saveInterrupted(""), true
				}
				req = build() // the summary changed the conversation
				continue
			}
		}
		var delay time.Duration
		ok := !(a.KeepPartial && sent) // printed text cannot be taken back
		if ok {
			delay, ok = bo.Next(r.err, a.now(), a.jitterFunc())
		}
		if !ok {
			err := r.err
			if n := bo.Retries(); n > 0 {
				err = fmt.Errorf("%w after %d %s", err, n, plural(n, "retry", "retries"))
			}
			if !sent {
				return nil, err, false
			}
			// Keep what the user already saw; drop un-run tool calls.
			if serr := a.saveInterrupted(r.text.String()); serr != nil {
				return nil, serr, false
			}
			return nil, err, true
		}
		n, limit := bo.Attempt()
		if !a.emit(ctx, out, RetryEvent{Attempt: n, Max: limit, Delay: delay, Reason: provider.Reason(r.err)}) ||
			a.sleep(ctx, delay) != nil || ctx.Err() != nil {
			return nil, a.saveInterrupted(""), true
		}
	}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func (a *Agent) jitterFunc() func() float64 {
	if a.Jitter != nil {
		return a.Jitter
	}
	return rand.Float64
}

func (a *Agent) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

func (a *Agent) sleep(ctx context.Context, d time.Duration) error {
	if a.Sleep != nil {
		return a.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// try sends req once and reads the stream to its end, sending the events
// the consumer shows as they come.
func (a *Agent) try(ctx context.Context, out chan<- Event, req provider.Request) *attempt {
	r := &attempt{}
	ch, err := a.Provider.Stream(ctx, req)
	if err != nil {
		r.err, r.cancelled = err, ctx.Err() != nil
		return r
	}
	text := &r.text
stream:
	for {
		select {
		case <-ctx.Done():
			r.cancelled = true
			break stream
		case ev, ok := <-ch:
			if !ok {
				r.cancelled = ctx.Err() != nil
				break stream
			}
			switch ev.Kind {
			case provider.ReasoningDelta:
				r.streamed += len(ev.Text)
				if !a.emit(ctx, out, ReasoningEvent{Text: ev.Text, Summary: ev.Summary}) {
					r.cancelled = true
					break stream
				}
			case provider.ToolCallDelta:
				r.streamed += len(ev.Text)
				if !a.emit(ctx, out, ToolArgsEvent{Bytes: len(ev.Text)}) {
					r.cancelled = true
					break stream
				}
			case provider.TextDelta:
				text.WriteString(ev.Text)
				r.streamed += len(ev.Text)
				if !a.emit(ctx, out, TextEvent{Text: ev.Text}) {
					r.cancelled = true
					break stream
				}
			case provider.ToolCallDone:
				r.calls = append(r.calls, ev.Call)
			case provider.Usage:
				r.prompt = ev.PromptTokens
				r.completion = ev.CompletionTokens
			case provider.Done:
				r.err = ev.Err
				break stream
			}
		}
	}
	return r
}

// add appends a message of the running turn's step.
func (a *Agent) add(m provider.Message) error {
	return a.Session.AppendStep(m, int(a.turnStep.Load()))
}

// ReadDenied reports whether the permission rules deny reading path, checked
// like the read tool would, before anything is opened.
func (a *Agent) ReadDenied(path string) bool {
	if a.Tools == nil {
		return false
	}
	t, ok := a.Tools.Get("read")
	if !ok {
		return false
	}
	raw, _ := json.Marshal(map[string]any{"path": path})
	reqs, err := t.Requests(tool.Context{Dir: a.Dir, Project: a.Project}, raw)
	var opaque *tool.OpaqueError
	if errors.As(err, &opaque) {
		reqs = opaque.Requests
	} else if err != nil {
		return false
	}
	return a.Rules.Decide(reqs...).Effect == permission.Deny
}

// AppendToTurn adds a message to the session inside the running turn's step,
// so a message steered into the turn is undone together with the turn.
func (a *Agent) AppendToTurn(m provider.Message) error { return a.add(m) }

// stepped is a message that joins the history, with the step it belongs to.
type stepped struct {
	msg  provider.Message
	step int
}

// pending is what joins the history before a request: finished sub-agent
// reports, each with the step that launched its sub-agent, and queued
// follow-ups, which join the running turn's step.
func (a *Agent) pending() []stepped {
	var out []stepped
	if a.Runner != nil {
		for _, r := range a.Runner.TakeReports() {
			out = append(out, stepped{r.Message, r.Step})
		}
	}
	if a.inbox != nil {
		for _, m := range a.inbox() {
			out = append(out, stepped{m, int(a.turnStep.Load())})
		}
	}
	if a.Jobs != nil {
		for _, n := range a.Jobs.TakeNotices(a.sessionID()) {
			out = append(out, stepped{provider.Message{Role: provider.User, Content: compact.BackgroundShell(n.ID, n.Text)}, int(a.turnStep.Load())})
		}
	}
	return out
}

// saveInterrupted stores the partial assistant text with an interrupted marker.
func (a *Agent) saveInterrupted(partial string) error {
	msg := interrupted
	if partial != "" {
		msg = partial + " " + interrupted
	}
	return a.add(provider.Message{Role: provider.Assistant, Content: msg})
}

// runTools executes calls in order. The assistant message and the tool
// results are saved together afterwards, keeping only calls that got a
// result, so the stored history is always valid for the next request.
func (a *Agent) runTools(ctx context.Context, out chan<- Event, reg *tool.Registry, text string, calls []provider.ToolCall) (bool, error) {
	snap := a.snapBefore(ctx, reg, calls)
	var ran []provider.ToolCall
	var results []provider.Message
	stopped := false
	for _, c := range calls {
		if ctx.Err() != nil {
			stopped = true
			break
		}
		content, ok := a.runOne(ctx, out, reg, c)
		if !ok {
			stopped = true
			break
		}
		ran = append(ran, c)
		results = append(results, provider.Message{Role: provider.ToolRole, ToolCallID: c.ID, Content: content.Output, Images: content.Images})
	}
	snapErr := snap.finish() // also after a cancel: the files may have changed
	if stopped {
		text = strings.TrimSpace(text + " " + interrupted)
	}
	if err := a.add(provider.Message{Role: provider.Assistant, Content: text, ToolCalls: ran}); err != nil {
		return stopped, err
	}
	for _, r := range results {
		if err := a.add(r); err != nil {
			return stopped, err
		}
	}
	return stopped, snapErr
}

// runOne handles permission and execution of one call. It returns the
// content for the tool message, or false if the turn was cancelled first.
func (a *Agent) runOne(ctx context.Context, out chan<- Event, reg *tool.Registry, c provider.ToolCall) (tool.Result, bool) {
	if !a.emit(ctx, out, ToolStartEvent{ID: c.ID, Name: c.Name, Args: c.Args}) {
		return tool.Result{}, false
	}
	finish := func(res tool.Result, err error, content string) (tool.Result, bool) {
		if !a.emit(ctx, out, ToolEndEvent{ID: c.ID, Result: res, Err: err}) && ctx.Err() == nil {
			return tool.Result{}, false
		}
		res.Output = content
		return res, true
	}
	t, ok := reg.Get(c.Name)
	if !ok {
		msg := "unknown tool: " + c.Name
		return finish(tool.Result{Output: msg}, nil, msg)
	}
	if a.Plan && planBlocked(c.Name) {
		msg := "not available in plan mode"
		return finish(tool.Result{Output: msg}, nil, msg)
	}
	args := json.RawMessage(c.Args)
	if strings.TrimSpace(c.Args) == "" {
		args = json.RawMessage("{}")
	}
	tc := tool.Context{Dir: a.Dir, Project: a.Project, Ctx: ctx, Jobs: a.Jobs, SessionID: a.sessionID()}
	if a.Session != nil {
		tc.SetTodos = a.setTodos
	}
	if a.Interactive {
		tc.Ask = a.askUser(ctx, out)
	}
	tc.CheckURL = a.checkURL
	tc.PostWrite = a.postWrite()
	reqs, err := t.Requests(tc, args)
	var opaque *tool.OpaqueError
	switch {
	case errors.As(err, &opaque):
		if a.Rules.HasDeny("shell") {
			msg := opaque.Error()
			return finish(tool.Result{Output: msg}, nil, msg)
		}
		if a.Rules.HasDeny("external_directory") {
			// A deny of the working folder is a plain deny. The deny that
			// meets the unknown paths (a pattern, or `*`, which denies
			// external_directory as in opencode) can't be checked without
			// them.
			msg := opaque.ExternalMessage()
			var known []permission.Request
			for _, q := range opaque.Requests {
				if q.Action != "external_directory" || len(q.Resources) != 1 || q.Resources[0] != "*" {
					known = append(known, q)
				}
			}
			if a.Rules.Decide(known...).Effect == permission.Deny {
				msg = "denied by config"
			}
			return finish(tool.Result{Output: msg}, nil, msg)
		}
		reqs = opaque.Requests
	case err != nil:
		return finish(tool.Result{}, err, tool.Cap("error: "+err.Error()))
	}
	decision := a.Rules.Decide(reqs...)
	if a.Plan && decision.Effect != permission.Deny {
		// MCP tools; checked by type, not by the source string. The skill tool
		// has a source too but only reads instructions.
		_, sourced := t.(tool.Sourcer)
		_, readOnly := t.(tool.ReadOnly)
		decision.Asks = planAsks(decision.Asks, reqs, sourced && !readOnly)
		if len(decision.Asks) > 0 {
			decision.Effect = permission.Ask
		}
	}
	switch decision.Effect {
	case permission.Deny:
		msg := "denied by config"
		return finish(tool.Result{Output: msg}, nil, msg)
	case permission.Ask:
		reply := make(chan bool, 1)
		ev := PermissionEvent{ID: c.ID, Asks: decision.Asks, Reply: reply}
		main := decision.Asks[mainAsk(decision.Asks)]
		ev.Action, ev.Resource = main.Action, strings.Join(main.Resources, "; ")
		if h, ok := t.(tool.Headliner); ok {
			ev.Resource = h.Headline(args)
		}
		if p, ok := t.(tool.Previewer); ok {
			ev.Preview = p.Preview(tc, args)
		}
		if !a.emit(ctx, out, ev) {
			return tool.Result{}, false
		}
		select {
		case allowed := <-reply:
			if !allowed {
				msg := "user denied permission"
				return finish(tool.Result{Output: msg}, nil, msg)
			}
		case <-ctx.Done():
			return tool.Result{}, false
		}
	}
	res, err := t.Run(tc, args)
	content := tool.Cap(res.Output)
	if err != nil {
		content = tool.Cap("error: " + err.Error())
	}
	return finish(res, err, content)
}

// planAsks is what a call asks in plan mode, where shell and MCP tools always
// ask, whatever the rules or an earlier "always" say: either can change files
// or outside state. An answer to such an ask is for this call alone.
func planAsks(asks, reqs []permission.Request, mcp bool) []permission.Request {
	always := func(q permission.Request) bool { return mcp || q.Action == "shell" }
	var out []permission.Request
	for _, q := range asks {
		if always(q) && !q.Inner {
			return asks // it asks anyway
		}
		if !always(q) {
			out = append(out, q)
		}
	}
	for _, q := range reqs {
		if always(q) {
			q.NoAlways = true
			out = append(out, q)
		}
	}
	return out
}

// mainAsk is the index of the ask a prompt is about: the last that isn't
// Inner, or the last when all are.
func mainAsk(asks []permission.Request) int {
	for i := len(asks) - 1; i >= 0; i-- {
		if !asks[i].Inner {
			return i
		}
	}
	return len(asks) - 1
}

// checkURL is webfetch's check of a redirect target: it never asks, and only
// a deny stops the call (the first hop was approved already).
func (a *Agent) checkURL(url string) error {
	q := permission.Request{Action: "webfetch", Resources: []string{url}, DenyOnly: true}
	if a.Rules.Decide(q).Effect == permission.Deny {
		return errors.New("redirect to " + url + " denied by config")
	}
	return nil
}

// setTodos stores the todo list in this agent's own session: a sub-agent's
// list stays with it and never reaches the sidebar.
func (a *Agent) setTodos(items []tool.TodoItem) error {
	list := make([]session.Todo, len(items))
	for i, it := range items {
		list[i] = session.Todo{Content: it.Content, Status: it.Status}
	}
	return a.Session.SetTodos(list)
}

// askUser is the question tool's Ask: it emits a QuestionEvent and blocks
// until the UI answers. A cancelled turn or a dismissal returns
// tool.ErrDismissed.
func (a *Agent) askUser(ctx context.Context, out chan<- Event) func(context.Context, []tool.Question) ([][]string, error) {
	return func(c context.Context, qs []tool.Question) ([][]string, error) {
		a.asking.Add(1)
		defer a.asking.Add(-1)
		reply := make(chan QuestionReply, 1)
		if !a.emit(ctx, out, QuestionEvent{Questions: qs, Reply: reply}) {
			return nil, tool.ErrDismissed
		}
		select {
		case r := <-reply:
			if r.Dismissed {
				return nil, tool.ErrDismissed
			}
			return r.Answers, nil
		case <-ctx.Done():
			return nil, tool.ErrDismissed
		case <-c.Done():
			return nil, tool.ErrDismissed
		}
	}
}
