package ui

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/list"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/mcp"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/skills"
	"github.com/fewmysteriessolved/springcode/internal/snapshot"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/internal/ui/palette"
	"github.com/fewmysteriessolved/springcode/internal/usage"
)

// Deps is everything the UI needs from the rest of the program.
type Deps struct {
	// ClipboardImage reads PNG bytes from the clipboard; nil uses the
	// system clipboard. Tests inject a fake.
	ClipboardImage func(ctx context.Context) ([]byte, error)
	Agent          *agent.Agent
	Config         *config.Config
	Spring         config.Spring
	// MCP holds the configured MCP servers and their connections; nil in
	// tests that do not care about them.
	MCP *mcp.Manager
	// SpringPath is the global springcode file /mcp and /config write; ""
	// writes nothing.
	SpringPath string
	// StartTracker takes the snapshot baseline. It runs off the UI loop; nil
	// means no tracker. Messages wait until it has finished.
	StartTracker func() (*snapshot.Tracker, error)
	Store        session.Store
	// Window is the configured context window; 0 means look it up async.
	Window int
	// Run starts one turn. When nil, Agent.Run is used. Tests fake it.
	Run func(ctx context.Context, text string, out chan<- agent.Event)
	// Runner runs the main agent's sub-agents; nil means none. The UI reads
	// its events for as long as it runs and closes it on quit.
	Runner *agent.Runner
	// Agents are the loaded agent definitions: primary ones join the Tab
	// cycle.
	Agents []agents.Def
	// LoadAsks brings the load prompts of AskLoad; nil means none.
	LoadAsks <-chan LoadAsk
	// Skills are every discovered skill, disabled ones too; /skills turns
	// them on and off.
	Skills []skills.Skill
	// Saved are the project's saved "always" answers; nil means none.
	Saved *permission.Saved
	// Notes are shown in the chat at startup (skipped agent and skill files,
	// unreadable saved answers).
	Notes []string
	// StartInstructions starts fetching the URLs of the instructions; nil
	// means none. It runs off the UI loop, after the first frame.
	StartInstructions func()
	// Usage is the usage log; nil records nothing. Providers the UI makes
	// are wrapped with it, and quitting flushes it.
	Usage *usage.Log
	// Windows caches context windows; nil means a cache of its own.
	Windows *tokens.Windows
	// Compact runs a manual /compact. When nil, Agent.Compact is used. Tests
	// fake it.
	Compact func(ctx context.Context, out chan<- agent.Event) error
	// Version is shown at the right end of the status bar; "" shows none.
	Version string
	// CheckUpdate returns the tag of a newer release, "" when there is none;
	// nil means no updates. InstallUpdate installs one; set both or neither.
	CheckUpdate   func(ctx context.Context) (string, error)
	InstallUpdate func(ctx context.Context, tag string) error
}

// StopTurn cancels the turn m is running, if any. main calls it when the
// program ended without a quit (a signal), so the request's usage is
// still written by the deferred flush.
func StopTurn(m tea.Model) {
	if a, ok := m.(*app); ok && a.cancel != nil {
		a.cancel()
	}
}

// NoteMsg shows its text as a note in the chat. Other goroutines send it
// with Program.Send.
type NoteMsg string

// TitleMsg tells the UI that the session's title was rewritten in the
// background.
type TitleMsg struct{}

// agentMsg carries one agent event into the Bubble Tea loop.
type agentMsg struct{ ev agent.Event }

type app struct {
	deps       Deps
	chat       chat
	view       viewport.Model
	input      textarea.Model
	history    promptHistory
	frec       *frecency
	clipImages map[string]provider.Image // clipboard images by their [Image N] marker
	pastes     map[string]string
	waiting    messageQueue
	shellMode  bool
	shellBusy  bool
	shellStop  context.CancelFunc // cancels the running user shell command
	shellLimit time.Duration      // user shell timeout; zero means tool.DefaultTimeout
	spin       spinner.Model

	width, height int
	follow        bool // keep the viewport pinned to the bottom
	pressed       bool // a left press is down; pressX/pressY is where
	pressX        int
	selDown       bool   // a press inside the chat started a selection
	selDrag       bool   // the pointer moved with the button held
	selTicking    bool   // an edge-scroll tick is pending
	selX, selY    int    // last pointer position of the drag
	copyNote      string // "copied N characters", shown for a moment
	copySeq       int    // counts notes, so a stale timer is ignored
	pressY        int
	inputSel      *inputSelection // selected text in the prompt box
	inputDrag     bool            // a left press in the prompt box is down
	inputPress    inputSelection  // where, and on what text

	running   bool
	cancelled bool
	cancel    context.CancelFunc
	events    chan agent.Event

	mode          string      // modeBuild, modePlan or a primary agent's name
	applied       string      // the mode the agent was last set up for
	plain         baseAgent   // the setup before any agent's settings, see plainSetup
	saved         baseAgent   // the setup to restore when the entered agent is left
	entered       bool        // an agent's settings are applied over plain (not BUILD's)
	entry         *agents.Def // that agent
	pinned        bool        // the Runner was given plain at startup (BUILD has settings)
	agentRef      string      // model ref an agent switched to; "" none
	sidebarHidden bool        // /sidebar toggle, this run only
	statusbarOff  bool        // /statusbar toggle, this run only
	slashSel      int         // selected row of the slash list
	slashOff      string      // input text for which esc closed the slash list
	menu          *cmdMenu
	exitArmed     bool // first idle ctrl+c pressed
	exitSeq       int  // counts armings, so a stale timer is ignored

	perm     *permDialog   // open permission request or load prompt
	permQ    []*permDialog // requests waiting behind it, oldest first
	dlg      *listDialog   // open model picker or session list
	modelRef string        // human provider/model ref of the active model
	turnFrom time.Time     // when the running turn started, for its footer

	usage     tokens.Breakdown
	speed     speed
	refreshes int              // transcript re-renders, for tests
	now       func() time.Time // injectable clock
	files     []snapshot.FileStat
	filesErr  error

	filesBusy  bool // a Tracker.Stats command is in flight
	filesDirty bool // another refresh was requested meanwhile

	tracker      *snapshot.Tracker
	trackerReady bool // StartTracker finished (or there is none)
	queued       bool // a message is waiting for the tracker

	collisions map[string]bool // MCP tool names already reported as skipped

	mcpv         *mcpView          // open /mcp box
	cfgv         *configView       // open /config box
	pickDefault  bool              // the model picker chooses the default model
	pendingRules map[string]string // /config permission changes waiting for the turn to end
	skv          *skillsView       // open /skills box
	pmv          *permissionsView  // open /permissions box
	stv          *statsView        // open /stats screen
	statsSeq     int               // counts stats reads for the whole run, so no old result matches a new screen
	updv         *updateView       // open /update box
	newVersion   string            // a newer release exists: the hint shows
	updated      string            // the release installed this session
	updating     bool              // a /update check or install is running
	skillsDirty  bool              // a /skills change waits for the turn to end

	subs         map[string]*item  // sub-agent rows by ID
	subOrder     []*subAgent       // in launch order
	subCalls     map[string]string // parent subagent tool call ID to its args
	autoPending  bool              // a model-launched result arrived while running
	atOff        string            // input text for which esc closed the @ picker
	mentionFiles []string
	mentionBusy  bool      // a file scan for mentionFiles is running
	mentionGen   int       // bumped when mentionFiles is dropped; stale scans are ignored
	atSel        int       // selected row of the @ picker
	spinning     bool      // a spinner tick chain is running
	stopped      bool      // the user stopped work: no auto-turn until the next message
	lastKey      time.Time // last key typed into the input; zero after a send
	armTicking   bool      // an arming timer for an unarmed prompt is pending
	armSeq       int       // counts arming timers, so a stale one is ignored

	windows       *tokens.Windows
	quitCh        chan struct{} // closed when the app quits: goroutines sending events give up
	quitOnce      sync.Once
	compacting    bool // the running activity is a manual compaction, not a turn
	compactLater  bool // /compact typed during a turn: it runs when the turn ends
	autoAfterComp bool // an auto-turn waits for the compaction that follows the turn
	otherReq      int  // tokens of the visible compactions' own requests, for the sidebar

	restoring  bool        // an undo or redo is writing files: sends wait
	afterIdle  string      // "undo" or "redo" typed while a turn runs: it follows the turn
	undoInputs []undoInput // what undos put in the input, newest last

	// sessionTitle is copied from the agent's session on the UI goroutine
	// (on load and on each agent event), never read from the session while a
	// turn may be writing it.
	sessionTitle string
}

// New returns the root model.
func New(d Deps) tea.Model {
	// First: the spinner and input below copy styles built from the theme.
	th, ok := palette.Lookup(d.Spring.Theme)
	if !ok {
		th, _ = palette.Lookup("spring")
	}
	palette.Apply(th)
	sp := spinner.New(spinner.WithSpinner(spinner.MiniDot))
	sp.Style = styleDim
	ref := ""
	if d.Config != nil {
		ref = d.Config.Model
	}
	a := &app{
		modelRef:     ref,
		trackerReady: d.StartTracker == nil,
		deps:         d,
		mode:         modeBuild,
		applied:      modeBuild,
		statusbarOff: d.Spring.StatusbarHidden,
		view:         viewport.New(80, 20),
		input:        newInput(),
		spin:         sp,
		follow:       true,
		width:        80,
		height:       24,
		now:          time.Now,
	}
	a.chat.now = func() time.Time { return a.now() }
	a.chat.jobs = func(id string) (*tool.Job, bool) {
		if j := a.jobs(); j != nil {
			return j.Get(a.sessionID(), id)
		}
		return nil, false
	}
	a.chat.toolOut = toolView{output: d.Spring.ToolOutput, lines: d.Spring.ToolOutputLines}
	a.history = loadPromptHistory(d.SpringPath)
	a.frec = loadFrecency(d.SpringPath)
	a.quitCh = make(chan struct{})
	a.windows = d.Windows
	if a.windows == nil {
		a.windows = &tokens.Windows{}
	}
	if d.Runner != nil {
		// main gives the Runner the plain setup when `build` has settings of
		// its own, which Agent then has applied.
		if b := d.Runner.Base(); b != nil {
			a.pinned = true
			a.plain = baseAgent{tools: b.Tools, extra: b.Extra, rules: b.Rules}
		}
	}
	if d.StartTracker == nil {
		a.filesErr = errNoTracker
	}
	a.showSession() // -c / -s start with an existing session
	for _, n := range d.Notes {
		a.chat.items = append(a.chat.items, &item{kind: itemNote, text: n})
	}
	a.pendingNote()
	return a
}

func (a *app) Init() tea.Cmd {
	cmds := []tea.Cmd{textarea.Blink}
	if a.deps.StartTracker != nil {
		start := a.deps.StartTracker
		cmds = append(cmds, func() tea.Msg {
			t, err := start()
			return trackerMsg{tracker: t, err: err}
		})
	}
	if a.deps.MCP != nil {
		// Each server dials in its own goroutine; StartAll returns at once.
		a.deps.MCP.StartAll()
		cmds = append(cmds, a.waitMCP())
	}
	cmds = append(cmds, a.waitSub(), a.waitLoad(), a.loadInstructions(), a.waitJobs(), a.startUpdateCheck())
	if a.deps.Window == 0 && a.deps.Config != nil {
		if p, m, err := a.deps.Config.Resolve(a.modelRef); err == nil {
			cmds = append(cmds, a.windowCmd(a.modelRef, m, p))
		}
	}
	return tea.Batch(cmds...)
}

// instructionsMsg says the instruction files were read at startup.
type instructionsMsg struct{}

// loadInstructions reads the instruction files off the UI loop, so the
// sidebar counts them before the first message. It waits for the URLs (at
// most 5 s); Update never does.
func (a *app) loadInstructions() tea.Cmd {
	ag, start := a.deps.Agent, a.deps.StartInstructions
	if ag == nil || ag.Instructions == nil {
		return nil
	}
	return func() tea.Msg {
		if start != nil {
			start()
		}
		ag.LoadInstructions(context.Background())
		return instructionsMsg{}
	}
}

// chatWidth is the width available to the chat column.
func (a *app) chatWidth() int {
	if a.sidebarVisible() {
		return a.width - sidebarWidth
	}
	return a.width
}

// statusHeight is the rows the status bar takes.
func (a *app) statusHeight() int {
	if a.statusbarVisible() {
		return 1
	}
	return 0
}

func (a *app) layout() {
	w := a.chatWidth()
	a.input.SetWidth(max(w-styleInputBox.GetHorizontalFrameSize(), 10))
	inputH := inputHeight + styleInputBox.GetVerticalFrameSize()
	a.view.Width = w
	aboveH := 0
	for _, p := range []string{a.permView(), a.slashView(), a.atView(), a.waiting.view(), a.exitHint()} {
		if p != "" {
			aboveH += lipgloss.Height(p)
		}
	}
	a.view.Height = max(a.height-inputH-a.statusHeight()-aboveH, 1)
	a.refresh()
}

// refresh re-renders the transcript, staying at the bottom when following.
func (a *app) refresh() {
	a.refreshes++
	a.chat.frame = a.spin.View()
	if a.deps.Agent != nil {
		a.chat.dir = a.deps.Agent.Dir
	}
	a.view.SetContent(a.chat.View(a.chatWidth()))
	if a.follow {
		a.view.GotoBottom()
	}
}

// moveCursor selects the previous or next collapsible row and scrolls it
// into view.
func (a *app) moveCursor(dir int) {
	a.chat.MoveCursor(dir)
	a.refresh()
	if a.chat.Selected() < 0 {
		return
	}
	a.follow = false
	top := a.chat.cursorLine - a.view.Height/3
	if top < 0 {
		top = 0
	}
	a.view.SetYOffset(top)
}

// mainView is the chat column: transcript above the input box.
func (a *app) mainView() string {
	parts := []string{a.view.View()}
	if p := a.permView(); p != "" {
		parts = append(parts, p)
	}
	if p := a.slashView(); p != "" {
		parts = append(parts, p)
	}
	if p := a.atView(); p != "" {
		parts = append(parts, p)
	}
	if p := a.waiting.view(); p != "" {
		parts = append(parts, p)
	}
	if p := a.exitHint(); p != "" {
		parts = append(parts, p)
	}
	parts = append(parts, styleInputBox.Render(a.inputView()))
	return lipgloss.JoinVertical(lipgloss.Left, parts...)
}

func (a *app) View() string {
	if v := a.dialogView(); v != "" {
		return v
	}
	body := a.mainView()
	if a.sidebarVisible() {
		body = lipgloss.JoinHorizontal(lipgloss.Top, body, a.sidebarView(lipgloss.Height(body)))
	}
	if a.statusbarVisible() {
		body = lipgloss.JoinVertical(lipgloss.Left, body, a.statusbarView())
	}
	return body
}

// Update handles one message. A prompt shown unarmed gets its arming timer
// here, whichever message showed it.
func (a *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m, ok := msg.(armMsg); ok {
		a.onArm(m)
		return a, a.armTimer()
	}
	_, cmd := a.update(msg)
	return a, tea.Batch(cmd, a.armTimer(), a.loadMentionFiles())
}

func (a *app) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case editorResult:
		a.input.SetValue(m.text)
		a.resetPastes()
		if m.err != nil {
			a.note("editor: " + m.err.Error())
		}
		a.layout()
		return a, nil
	case tea.WindowSizeMsg:
		a.width, a.height = m.Width, m.Height
		a.layout()
		return a, nil
	case clipImageMsg:
		return a.onClipImage(m)
	case NoteMsg:
		a.note(string(m))
		return a, nil
	case jobMsg:
		return a, a.onJob(m)
	case TitleMsg:
		a.syncTitle()
		a.refresh()
		return a, nil
	case mentionFilesMsg:
		a.onMentionFiles(m)
		return a, nil
	case userShellResult:
		a.shellBusy = false
		if a.shellStop != nil {
			a.shellStop()
			a.shellStop = nil
		}
		if m.session != nil {
			if err := m.session.Append(userMessage(m.text)); err != nil {
				a.note(err.Error())
			}
		}
		if a.deps.Agent == nil || a.deps.Agent.Session == m.session {
			a.note(m.text)
		}
		return a, nil
	case windowMsg:
		if m.ref == a.modelRef {
			a.deps.Window = m.n
		}
		return a, nil
	case instructionsMsg:
		// Until a turn reports the server's count, the meter is an estimate.
		if !a.running {
			a.usage = a.estimateUsage()
		}
		return a, nil
	case trackerMsg:
		a.tracker, a.trackerReady = m.tracker, true
		if m.tracker != nil && a.deps.Agent != nil {
			// No turn runs yet: messages wait for the tracker. Sub-agents
			// copy Snap when they start.
			t := m.tracker
			a.deps.Agent.Snap = func(ctx context.Context) (string, error) { return t.Take(ctx, "step") }
			a.deps.Agent.SnapAt = func(ctx context.Context) (string, int64, int64, error) { return t.TakeAt(ctx, "step") }
		}
		if m.err != nil {
			a.filesErr = fmt.Errorf("modified files unavailable: %s", trackerReason(m.err))
		}
		cmds := []tea.Cmd{a.refreshFiles()}
		if m.err != nil {
			cmds = nil
		}
		if a.queued {
			a.queued = false
			a.autoPending = false // the queued turn takes the results
			_, c := a.submit()
			cmds = append(cmds, c)
		}
		if a.autoPending && !a.running {
			a.autoPending = false
			if !a.stopped {
				cmds = append(cmds, a.startTurn(""))
			}
		}
		return a, tea.Batch(cmds...)
	case filesMsg:
		a.filesBusy = false
		if m.err == nil {
			a.files, a.filesErr = m.stats, nil
		} // a failed Stats keeps the last good list
		if a.filesDirty {
			a.filesDirty = false
			return a, a.refreshFiles()
		}
		return a, nil
	case agentMsg:
		return a.onAgent(m.ev)
	case subMsg:
		return a.onSub(m.ev)
	case opDoneMsg:
		return a.onOpDone(m)
	case statsMsg:
		a.onStatsMsg(m)
		return a, nil
	case loadMsg:
		a.queuePerm(&permDialog{load: &m.ask})
		return a, a.waitLoad()
	case mcpMsg:
		return a, a.onMCP(m)
	case updateMsg:
		a.onUpdateMsg(m)
		return a, nil
	case updatedMsg:
		a.onUpdatedMsg(m)
		return a, nil
	case selTickMsg:
		return a, a.onSelTick()
	case copyNoteMsg:
		if m.seq == a.copySeq && a.copyNote != "" {
			a.copyNote = ""
			a.layout()
		}
		return a, nil
	case exitTimeoutMsg:
		if a.exitArmed && m.seq == a.exitSeq {
			a.exitArmed = false
			a.layout()
		}
		return a, nil
	case spinner.TickMsg:
		if !a.running && !a.subsWorking() && !a.jobsRunning() {
			a.spinning = false
			return a, nil
		}
		var cmd tea.Cmd
		a.spin, cmd = a.spin.Update(m)
		a.refreshShells()
		a.refresh()
		return a, cmd
	case list.FilterMatchesMsg:
		if a.dlg != nil {
			var cmd tea.Cmd
			a.dlg.list, cmd = a.dlg.list.Update(m)
			return a, cmd
		}
		return a, nil
	case tea.MouseMsg:
		return a.onMouse(m)
	case tea.KeyMsg:
		return a.onKey(m)
	}
	return a.updateInput(msg)
}

// onMouse scrolls the transcript with the mouse wheel. The viewport handles
// the event itself; follow is dropped when it leaves the bottom so new output
// does not yank the view back down, and restored once it reaches the bottom.
func (a *app) onMouse(m tea.MouseMsg) (tea.Model, tea.Cmd) {
	if a.perm == nil && a.dlg != nil {
		return a, a.onListMouse(m)
	}
	if a.perm != nil || a.dlg != nil || a.mcpv != nil || a.cfgv != nil || a.skv != nil || a.pmv != nil || a.stv != nil || a.menu != nil || a.updv != nil {
		return a, nil // an open box owns the screen; the chat is not visible
	}
	if m.Button == tea.MouseButtonLeft {
		switch m.Action {
		case tea.MouseActionPress:
			a.pressed, a.pressX, a.pressY = true, m.X, m.Y
			a.selPress(m.X, m.Y)
			a.pressInput(m.X, m.Y)
		case tea.MouseActionRelease:
			inputDrag := a.inputDrag
			a.inputDrag = false
			// a click is a release where the press happened
			if a.pressed && m.X == a.pressX && m.Y == a.pressY {
				a.clearSelection()
				a.selDown = false
				a.clickChat(m.X, m.Y)
				a.pressed = false
				return a, nil
			}
			a.pressed = false
			if a.selDown {
				return a, a.selRelease(m.X, m.Y)
			}
			if text := a.inputSelected(); inputDrag && text != "" {
				return a, a.copyText(a.expandPastes(text))
			}
		default:
			if m.X == a.pressX && m.Y == a.pressY && a.pressed {
				return a, nil // still on the press cell
			}
			a.pressed = false // motion: a drag, not a click
			if a.selDown {
				return a, a.selMove(m.X, m.Y)
			}
			if a.inputDrag {
				a.dragInput(m.X, m.Y)
			}
		}
		return a, nil
	}
	a.clearSelection() // scrolling ends the highlight
	var cmd tea.Cmd
	a.view, cmd = a.view.Update(m)
	a.follow = a.view.AtBottom() // same rule as pgup/pgdown
	return a, cmd
}

// clickChat opens or closes the collapsible row under a click at screen
// (x, y). The chat viewport is the top of the left column, so its rows are
// screen rows 0..Height-1 and its columns 0..Width-1. The clicked row's
// header stays on the same screen row, and follow is dropped unless the
// view still ends at the bottom.
func (a *app) clickChat(x, y int) {
	if x < 0 || x >= a.view.Width || y < 0 || y >= a.view.Height {
		return
	}
	line := a.view.YOffset + y
	i := a.chat.itemAt(line)
	if i < 0 {
		return
	}
	row := line - a.chat.spans[i].first // 0 on the header
	headerY := y - row
	if a.chat.ClickLine(line) < 0 {
		return
	}
	a.follow = false
	a.refresh()
	a.view.SetYOffset(max(a.chat.spans[i].first-headerY, 0))
	a.follow = a.view.AtBottom()
}

func (a *app) updateInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	a.input, cmd = updateTextarea(a.input, msg)
	return a, cmd
}

// exitHint is the dim line above the input: after the first idle ctrl+c, a
// copy, or when a newer release exists.
func (a *app) exitHint() string {
	if !a.exitArmed {
		if a.copyNote != "" {
			return styleDim.Render(a.copyNote)
		}
		if a.newVersion != "" {
			return styleDim.Render(truncate(updateHint, a.chatWidth()))
		}
		return ""
	}
	return styleDim.Render("press ctrl+c again to exit")
}

func (a *app) onKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := m.String()
	a.clearSelection()
	if key != "ctrl+c" && a.exitArmed {
		a.exitArmed = false
		a.layout()
	}
	switch {
	case a.perm != nil && a.perm.armed:
		return a.onPermissionKey(m)
	case a.dlg != nil:
		return a.onListKey(m)
	case a.mcpv != nil:
		return a.onMCPViewKey(m)
	case a.cfgv != nil:
		return a.onConfigKey(m)
	case a.skv != nil:
		return a.onSkillsKey(m)
	case a.pmv != nil:
		return a.onPermissionsKey(m)
	case a.stv != nil:
		return a.onStatsKey(m)
	case a.menu != nil:
		return a.onMenuKey(m)
	case a.updv != nil:
		return a.onUpdateKey(m)
	}
	if cmd, handled := a.onInputSelKey(m); handled {
		return a, cmd
	}
	if key == "shift+tab" {
		return a, a.setManual(!a.manual())
	}
	if !a.shellMode && (m.Type == tea.KeyCtrlV || (m.Paste && strings.TrimSpace(string(m.Runes)) == "")) {
		return a, a.clipboardImageCmd(m.Type == tea.KeyCtrlV, string(m.Runes))
	}
	if m.Paste && !a.shellMode && a.insertImagePath(string(m.Runes)) {
		a.lastKey = a.now()
		a.layout()
		return a, nil
	}
	if m.Paste && strings.Count(string(m.Runes), "\n") >= 10 {
		a.insertPaste(string(m.Runes))
		a.lastKey = a.now()
		a.layout()
		return a, nil
	}
	if a.input.Value() == "" {
		a.shellMode = !m.Paste && key == "!"
	}
	if key == "ctrl+q" {
		if a.enqueue(a.input.Value(), true) {
			a.input.Reset()
			a.layout()
		}
		return a, nil
	}
	if cmds, open := a.slashCmds(); open {
		if cmd, handled := a.onSlashKey(m, cmds); handled {
			return a, cmd
		}
	}
	if defs, open := a.atMatches(); open && len(defs) > 0 {
		if cmd, handled := a.onAtKey(m, defs); handled {
			return a, cmd
		}
	}
	switch key {
	case "tab":
		return a, a.toggleMode()
	case "up", "down":
		if a.history.navigate(&a.input, key == "up") {
			a.layout()
			return a, nil
		}
	case "ctrl+p":
		a.menu = &cmdMenu{}
		return a, nil
	case "alt+up", "alt+down":
		dir := -1
		if key == "alt+down" {
			dir = 1
		}
		a.moveCursor(dir)
		return a, nil
	case " ":
		if a.input.Value() == "" && a.chat.ToggleCursor() {
			a.refresh()
			return a, nil
		}
	case "esc":
		if a.restoring {
			// Stopping half way would leave half-restored files.
			a.note("restoring files: wait")
			return a, nil
		}
		if a.shellBusy && a.shellStop != nil {
			a.shellStop()
			return a, nil
		}
		// Esc interrupts the turn: thinking and tool processing stop at once.
		if a.running && !a.cancelled {
			return a, a.cancelTurn()
		}
		// When idle, esc first clears a selected chat row.
		if a.chat.ClearCursor() {
			a.refresh()
			return a, nil
		}
		if a.queued {
			a.queued = false
			a.note("send cancelled")
			return a, nil
		}
		if !a.running && a.cancelModelSubs() {
			return a, nil
		}
	case "ctrl+c":
		if a.shellBusy && a.shellStop != nil {
			a.shellStop()
			return a, nil
		}
		if a.queued {
			a.queued = false
			a.note("send cancelled")
			return a, nil
		}
		if a.running && !a.cancelled {
			return a, a.cancelTurn()
		}
		if !a.running && !a.exitArmed && a.cancelModelSubs() {
			return a, nil
		}
		if a.exitArmed {
			return a, a.quit()
		}
		a.exitArmed = true
		a.exitSeq++
		a.layout()
		seq := a.exitSeq
		return a, tea.Tick(exitWindow, func(time.Time) tea.Msg { return exitTimeoutMsg{seq: seq} })
	case "ctrl+o":
		a.openPicker()
		return a, nil
	case "ctrl+s":
		a.openSessions()
		return a, nil
	case "pgup", "pgdown":
		var cmd tea.Cmd
		a.view, cmd = a.view.Update(m)
		a.follow = a.view.AtBottom()
		return a, cmd
	case "enter":
		return a.submit()
	}
	before := a.input.Value()
	a.lastKey = a.now()
	_, cmd := a.updateInput(m)
	if a.input.Value() != before {
		a.inputChanged()
	}
	return a, cmd
}

// inputChanged resets what depends on the prompt text after the user edits it.
func (a *app) inputChanged() {
	v := a.input.Value()
	a.slashSel, a.atSel = 0, 0
	if v != a.slashOff {
		a.slashOff = ""
	}
	if v != a.atOff {
		a.atOff = ""
	}
	a.layout()
}

func (a *app) submit() (tea.Model, tea.Cmd) {
	if a.shellBusy {
		a.note("waiting for user shell")
		return a, nil
	}
	text := strings.TrimSpace(a.input.Value())
	if text == "" && a.chat.ToggleCursor() {
		a.refresh()
		return a, nil
	}
	if text == "" {
		a.chat.ExpandDiffs()
		a.refresh()
		return a, nil
	}
	// An argument-form slash command ("/statusline show current path") is not
	// in the slash list (the space closed it), so run it here instead of
	// sending it to the agent. Unknown "/..." text falls through as a message.
	if cmd, ok := a.runSlashArgs(text); ok {
		a.input.Reset()
		a.slashOff, a.slashSel = "", 0
		a.layout()
		return a, cmd
	}
	at := a.agentMention(text)
	a.mentionFiles, a.mentionBusy = nil, false
	a.mentionGen++
	if at && a.hasClipImages(a.expandPastes(text)) {
		a.note("@" + "agent prompts can't carry clipboard images; remove the [Image N] marker or send without @agent")
		return a, nil
	}
	if a.restoring {
		a.note("busy: restoring files")
		return a, nil
	}
	if a.shellMode && strings.HasPrefix(a.input.Value(), "!") {
		if a.running || !a.trackerReady {
			a.note("wait before running a shell command")
			return a, nil
		}
		if !a.beforeNewWork(false) {
			return a, nil
		}
		return a, a.userShell(a.expandPastes(a.input.Value()[1:]))
	}
	if a.running && !at {
		if a.enqueue(text, false) {
			a.input.Reset()
			a.layout()
		}
		return a, nil
	}
	if !a.trackerReady {
		// The baseline must be taken before the agent can edit anything.
		if !a.queued {
			a.queued = true
			a.note("waiting for snapshot…")
		}
		return a, nil
	}
	if !a.beforeNewWork(at) {
		return a, nil
	}
	text = a.expandPastes(text)
	images := a.takeClipImages(text)
	a.resetPastes()
	a.rememberPrompt(text)
	if at {
		// The sub-agent's edits need the baseline too, so this waits above.
		a.launchAt(text)
		return a, a.startSpin()
	}
	if a.deps.Agent != nil {
		a.deps.Agent.QueueImages(imagesOf(images))
	}
	a.input.Reset()
	a.slashOff, a.slashSel = "", 0
	a.lastKey, a.stopped = time.Time{}, false // sent: typing is over, auto-turns may run again
	return a, a.startTurn(text)
}

// startTurn runs one main-agent turn. An empty text adds no user message:
// the turn answers the sub-agent results that are waiting (an auto-turn).
func (a *app) startTurn(text string) tea.Cmd {
	modeCmd := a.applyMode()
	if text != "" {
		a.chat.AddUser(text)
	} else {
		a.chat.startWaiting()
	}
	a.speed.begin(a.now())
	a.turnFrom = a.now()
	a.follow = true
	a.running, a.cancelled = true, false

	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.events = make(chan agent.Event)
	run := a.deps.Run
	if run == nil {
		ag := a.deps.Agent
		ag.BeforeRequest = func(ctx context.Context, out chan<- agent.Event) error {
			resolve := func(ctx context.Context, text string, images []provider.Image) (provider.Message, error) {
				return ag.ResolveMentions(ctx, out, text, images)
			}
			return a.waiting.deliver(ctx, resolve, ag.AppendToTurn)
		}
		run = a.deps.Agent.Run
	}
	out := a.events
	go run(ctx, text, out)
	a.layout()
	return tea.Batch(a.wait(out), a.startSpin(), modeCmd)
}

// startSpin starts the spinner's tick chain unless one runs; it ends by
// itself once neither the turn nor a sub-agent is working.
func (a *app) startSpin() tea.Cmd {
	if a.spinning {
		return nil
	}
	a.spinning = true
	return a.spin.Tick
}

// cancelTurn stops the running main-agent turn. A main-agent prompt still
// showing unarmed, or queued behind a sub-agent's, is answered no: its
// answer is what resumes reading the turn's events, so without it the
// turn's end would never be read. Sub-agent and load prompts stay.
func (a *app) cancelTurn() tea.Cmd {
	a.cancelled, a.stopped = true, true
	a.restoreWaiting()
	a.cancel()
	if !a.parentPermPending() {
		return nil // a wait on the turn's events is pending
	}
	a.dropParentPerms()
	return a.wait(a.events)
}

// wait reads one event from the turn's channel.
func (a *app) wait(out <-chan agent.Event) tea.Cmd {
	return func() tea.Msg { return agentMsg{ev: <-out} }
}

func (a *app) onAgent(ev agent.Event) (tea.Model, tea.Cmd) {
	a.syncTitle()
	switch e := ev.(type) {
	case agent.PermissionEvent:
		if a.cancelled {
			// It raced the cancel: nobody will answer it, and a dialog
			// would leave no wait for the turn's end.
			e.Reply <- false // buffered
			return a, a.wait(a.events)
		}
		// The agent is blocked until the dialog is answered, so no wait is
		// pending; answerPermission resumes reading events.
		a.openPermission(e)
		return a, nil
	case agent.QuestionEvent:
		if a.cancelled {
			e.Reply <- agent.QuestionReply{Dismissed: true} // buffered; see PermissionEvent
			return a, a.wait(a.events)
		}
		// Like a permission request: the agent waits for the answer and
		// answerQuestion resumes reading events.
		a.openQuestionDialog(e)
		return a, nil
	case agent.TurnDoneEvent:
		if a.cancelled || e.Interrupted || e.Err != nil || a.afterIdle != "" {
			a.restoreWaiting()
		}
		a.speed.active = false
		a.chat.Apply(e)
		if !a.cancelled && !e.Interrupted && e.Err == nil {
			a.chat.AddFooter(a.modelRef, a.now().Sub(a.turnFrom))
		}
		auto := a.autoPending && !a.cancelled && !a.stopped && e.Err == nil
		later := a.compactLater && !a.cancelled && !e.Interrupted
		a.compactLater = false
		cmds := a.endActivity()
		switch {
		case later:
			// The /compact typed during the turn; an auto-turn follows it.
			a.autoAfterComp = auto
			cmds = append(cmds, a.startCompact())
		case !later && a.waiting.view() != "":
			cmds = append(cmds, a.startQueued())
		case auto:
			// A model-launched sub-agent finished during the turn after
			// its last request: answer it now.
			cmds = append(cmds, a.startTurn(""))
		}
		return a, tea.Batch(cmds...)
	case agent.CompactEvent:
		a.chat.Apply(ev)
		if !e.Running {
			if e.Err == nil {
				a.otherReq += e.Request
				a.usage = a.estimateUsage()
			}
			if !a.compacting {
				a.chat.startWaiting() // the turn goes on with its request
			}
		}
		a.refresh()
		return a, a.wait(a.events)
	case compactDoneEvent:
		return a.onCompactDone(e)
	case agent.ReasoningEvent:
		a.speed.delta(a.now(), len(e.Text), false)
		a.chat.AddReasoning(e.Summary)
		return a, a.wait(a.events) // no re-render: the spinner tick redraws
	case agent.RetryEvent:
		// The request starts over after the wait: its timers too.
		a.speed.begin(a.now().Add(e.Delay))
		a.chat.Apply(ev)
		a.refresh()
		return a, a.wait(a.events)
	case agent.ToolArgsEvent:
		// First tool args count as the first visible output.
		a.chat.clearRetry()
		a.speed.delta(a.now(), e.Bytes, true)
		return a, a.wait(a.events) // no re-render: the spinner tick redraws
	case agent.TextEvent:
		a.speed.delta(a.now(), len(e.Text), true)
		a.chat.Apply(ev)
	case agent.ToolStartEvent:
		a.speed.toolStart(a.now())
		a.chat.Apply(ev)
		if e.Name == "subagent" {
			if a.subCalls == nil {
				a.subCalls = map[string]string{}
			}
			a.subCalls[e.ID] = e.Args
		}
	case agent.UsageEvent:
		a.usage = e.Breakdown
		a.chat.Apply(ev)
		if f := a.speed.end(a.now(), e); f != "" {
			a.chat.AddThink(f)
		}
	case agent.ToolEndEvent:
		a.chat.Apply(ev)
		a.mergeSubagentCall(e)
		if !a.chat.toolRunning() {
			a.speed.begin(a.now())
		}
		a.refresh()
		return a, tea.Batch(a.wait(a.events), a.refreshFiles())
	default:
		a.chat.Apply(ev)
	}
	a.refresh()
	return a, a.wait(a.events)
}
