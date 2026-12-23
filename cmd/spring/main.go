// Command spring is the springcode terminal coding agent.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/agents"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/instructions"
	"github.com/fewmysteriessolved/springcode/internal/lmstudio"
	"github.com/fewmysteriessolved/springcode/internal/lsp"
	"github.com/fewmysteriessolved/springcode/internal/mcp"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/skills"
	"github.com/fewmysteriessolved/springcode/internal/snapshot"
	"github.com/fewmysteriessolved/springcode/internal/tokens"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/internal/ui"
	"github.com/fewmysteriessolved/springcode/internal/update"
	"github.com/fewmysteriessolved/springcode/internal/usage"
)

// Exit codes.
const (
	exitOK      = 0
	exitRuntime = 1
	exitConfig  = 2
)

// version is set at release build time with -ldflags "-X main.version=v1.2.3".
var version = "dev"

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

// dataDir is $XDG_DATA_HOME/springcode, else ~/.local/share/springcode.
func dataDir() string {
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, "springcode")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "springcode")
	}
	return filepath.Join(home, ".local", "share", "springcode")
}

// firstSupported returns the first model (by provider ID, then model key) of
// a provider springcode can talk to.
func firstSupported(cfg *config.Config) string {
	var pids []string
	for id, p := range cfg.Providers {
		if p.Supported {
			pids = append(pids, id)
		}
	}
	sort.Strings(pids)
	for _, id := range pids {
		var keys []string
		for k := range cfg.Providers[id].Models {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) > 0 {
			return id + "/" + keys[0]
		}
	}
	return ""
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("spring", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		modelRef, sessionID, prompt, source string
		cont, showVersion, auto, manual     bool
	)
	fs.StringVar(&modelRef, "m", "", "model as provider/model or provider/model#variant")
	fs.BoolVar(&cont, "c", false, "continue the newest session for this directory")
	fs.BoolVar(&cont, "continue", false, "continue the newest session for this directory")
	fs.StringVar(&sessionID, "s", "", "open session by ID")
	fs.StringVar(&sessionID, "session", "", "open session by ID")
	fs.StringVar(&source, "config-source", "", "config files to use: both, opencode or springcode")
	fs.StringVar(&prompt, "print", "", "run one turn without the TUI and print the answer")
	fs.BoolVar(&auto, "auto", false, "run tools without asking, except what your rules ask for")
	fs.BoolVar(&manual, "manual", false, "ask before edits, commands and MCP tools")
	fs.BoolVar(&showVersion, "version", false, "print the version and exit")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitConfig
	}
	if showVersion {
		fmt.Fprintln(stdout, "spring", version)
		return exitOK
	}
	if auto && manual {
		fmt.Fprintln(stderr, "use --auto or --manual, not both")
		return exitConfig
	}
	printMode := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "print" {
			printMode = true
		}
	})

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRuntime
	}
	cfg, spring, err := config.LoadAll(config.LoadOptions{
		OpencodeGlobal: config.DefaultGlobalPath(),
		SpringGlobal:   config.DefaultSpringPath(),
		ProjectDir:     cwd,
		Source:         source,
		Model:          modelRef,
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitConfig
	}

	// Agents: a bad file or value is skipped with a note, a malformed
	// permission rule stops startup.
	proj := project.Find(cwd)
	projDirs := proj.Up()
	slices.Reverse(projDirs) // farthest first
	defs, errs := agents.Load(agents.LoadOptions{
		OpencodeGlobal: config.DefaultGlobalPath(), SpringGlobal: config.DefaultSpringPath(),
		ProjectDirs: projDirs, ProjectRoot: proj.Root, Source: spring.ConfigSource, Blocks: cfg.AgentBlocks,
	})
	var agentNotes []string
	for _, e := range errs {
		var re *permission.RuleError
		if errors.As(e, &re) {
			fmt.Fprintln(stderr, e)
			return exitConfig
		}
		agentNotes = append(agentNotes, e.Error())
	}
	var buildDef *agents.Def
	for i := range defs {
		if defs[i].Name == "build" {
			buildDef = &defs[i]
		}
	}

	// The model: -m, then the build agent's, then the config's.
	ref, effort := cfg.Model, cfg.Variant
	fromBuild := false
	if buildDef != nil && modelRef == "" && buildDef.Model != "" {
		ref, effort, fromBuild = buildDef.Model, buildDef.Variant, true
	}
	ref = firstNonEmpty(ref, firstSupported(cfg))
	if ref == "" {
		printNotes(stderr, cfg.Notes)
		fmt.Fprintln(stderr, "no model configured")
		return exitConfig
	}
	prov, model, err := cfg.Resolve(ref)
	if err != nil {
		printNotes(stderr, cfg.Notes)
		if fromBuild {
			err = buildDef.ModelError(err)
		}
		fmt.Fprintln(stderr, err)
		return exitConfig
	}
	if !prov.Supported {
		printNotes(stderr, cfg.Notes)
		err := fmt.Errorf("provider %q is not supported yet", prov.ID)
		if fromBuild {
			err = buildDef.ModelError(err)
		} else if w := cfg.ModelWritten(); w != "" && ref == cfg.Model {
			err = fmt.Errorf("the model %s names is not supported yet", w)
		}
		fmt.Fprintln(stderr, err)
		return exitConfig
	}
	cfg.Model = ref // the UI shows the human ref

	data := dataDir()
	ulog := usage.Open(data)
	store := session.Store{Root: filepath.Join(data, "sessions")}
	var sess *session.Session
	switch {
	case sessionID != "":
		sess, err = store.Open(sessionID)
	case cont:
		var metas []session.Meta
		if metas, err = store.List(cwd); err == nil {
			if len(metas) == 0 {
				fmt.Fprintln(stderr, "no session to continue in this directory")
				return exitRuntime
			}
			sess, err = store.Open(metas[0].ID)
		}
	default:
		sess, err = store.New(cwd, ref)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRuntime
	}

	// MCP servers connect in the background: the TUI starts them after its
	// first frame and picks up each server's tools when it is running.
	// Failures do not stop the app; /mcp and the sidebar show why a server
	// is down.
	mgr := mcp.New(cfg.MCP, mcp.Options{LogDir: filepath.Join(data, "mcp")})
	defer mgr.Close()

	// One mode for the main agent and, through With, every sub-agent. The
	// flag beats the config.
	mode := new(permission.Mode)
	mode.SetManual(manual || !auto && spring.Approval == config.ApprovalManual)

	// Trouble with the saved answers never stops the app.
	notes := append(slices.Clone(cfg.Notes), agentNotes...)
	saved, err := permission.OpenSaved(data, proj.Root)
	if err != nil {
		notes = append(notes, err.Error())
	}

	ag := &agent.Agent{
		Model:  model.ModelID,
		Effort: effort,
		Extra:  mgr.Tools,
		Rules:  permission.NewRules(mode, cfg.Permissions, saved),
		// tools: {apply_patch: ...} picks the file tools whatever the model.
		ToolSwitches: cfg.Permissions.ToolSwitches,
		Session:      sess,
		Dir:          cwd,
		Project:      proj,
	}
	// Background shell jobs of the session: stopped (and their logs removed)
	// when the program ends, however it ends; quitting from the UI does the
	// same first.
	ag.Jobs = tool.NewJobs("")
	defer func() { ag.Jobs.StopAll(); ag.Jobs.Cleanup() }()
	// Language servers start on the first edit of a file they take; they
	// are stopped here and on quit, in --print too.
	var lspNotes noteSink
	if !cfg.LSP.Off {
		ag.LSP = lsp.NewManager(proj.Root, lspServers(cfg.LSP), func(n string) { lspNotes.send([]string{n}) })
		defer ag.LSP.Stop()
	}
	kind := "main"
	if printMode {
		kind = "print"
	}
	// --print can't take back text it has already written.
	ag.KeepPartial = printMode
	ag.Interactive = !printMode
	wins := &tokens.Windows{}
	ag.Compaction = cfg.Compaction
	var stallNotes noteSink
	ag.Stall = agent.StallSettings{Enabled: cfg.Stall.Enabled, MaxRetries: cfg.Stall.MaxRetries}
	ag.StallModel = stallModel(cfg, ulog, func(n string) { stallNotes.send([]string{n}) })
	ag.StallNote = func(n string) { stallNotes.send([]string{n}) }
	ag.Window = wins.For(cfg, ref)
	ag.Provider = ulog.Wrap(provider.NewModelClient(prov.BaseURL, prov.APIKey, nil, model.RefusesImages), cfg.BaseRef(ref), ag.UsageMeta(kind))

	// Instructions: read at the start of each turn; their notes come once.
	loader := &instructions.Loader{Global: globalInstructionFiles(spring.ConfigSource), Project: proj, Sources: cfg.Instructions}
	var instrNotes noteSink
	ag.Instructions = func(ctx context.Context) []instructions.File {
		files, notes := loader.Load(ctx)
		instrNotes.send(notes)
		return files
	}

	// Skills: a bad file is skipped with a note, never fatal.
	allSkills, errs := skills.Discover(skills.DiscoverOptions{
		OpencodeGlobal: config.DefaultGlobalPath(), SpringGlobal: config.DefaultSpringPath(),
		ProjectDirs: projDirs, Source: spring.SkillsSource, ExtraPaths: spring.SkillPaths,
	})
	for _, e := range errs {
		notes = append(notes, e.Error())
	}

	asks := make(chan ui.LoadAsk)
	ask := ui.AskLoad(asks)
	if printMode {
		// No one can answer a load prompt: a model that is not loaded
		// stays unloaded.
		ask = func(context.Context, string, string) error { return ui.ErrNotLoaded }
	}
	// tools: {todowrite: true} in the config turns on the tools that are off
	// by default, in every agent that does not say otherwise.
	agent.EnableGlobalDefaultOff(defs, ag.Rules)
	runner := agent.NewRunner(agent.RunnerOptions{
		Defs: defs, Parent: ag, Store: store, MaxParallel: spring.MaxParallel,
		Resolve: resolver(cfg, ulog, ag), Ensure: ensureModel(cfg, ask),
		Window: func(ref string) int { return wins.For(cfg, ref)() },
	})
	var compNotes noteSink
	ag.Summarizer, ag.SummarizerWindow = compactionSummarizer(cfg, ulog, defs, ag, wins, func(n string) { compNotes.send([]string{n}) })
	// The usage of requests still running is written after the sub-agents
	// stopped (defers run last in, first out).
	defer ulog.Flush(ui.UsageFlushWait)
	// Bounded like quitting from the UI: a tool that ignores its
	// cancellation must not keep the process from exiting.
	defer runner.CloseWithin(ui.QuitWait)
	ag.Runner = runner
	ag.Tools = tool.NewRegistry(parentTools(runner, enabledSkills(allSkills, spring.SkillsDisabled))...)
	if buildDef != nil {
		// Sub-agents start from the plain config, not from BUILD's settings.
		runner.SetBase(&agent.Base{Tools: ag.Tools, Extra: ag.Extra, Rules: ag.Rules})
		ui.ApplyDef(ag, *buildDef)
	} else {
		// Without a build agent only the config's tools map applies.
		plain := []agents.Def{{}}
		agent.EnableGlobalDefaultOff(plain, ag.Rules)
		ag.Tools = tool.NewRegistry(agent.FilterTools(ag.Tools.List(), plain[0].Tools)...)
	}

	if printMode {
		printNotes(stderr, notes)
		instrNotes.set(func(n string) { fmt.Fprintln(stderr, oneLine(n)) })
		compNotes.set(func(n string) { fmt.Fprintln(stderr, oneLine(n)) })
		stallNotes.set(func(n string) { fmt.Fprintln(stderr, oneLine(n)) })
		lspNotes.set(func(n string) { fmt.Fprintln(stderr, oneLine(n)) })
		waitWindow(cfg, wins, ref)
		loader.Start(context.Background()) // the URLs load while the servers connect
		ulog.OnError(func(err error) { fmt.Fprintln(stderr, oneLine("usage log: "+err.Error())) })
		// Scripts must see the tools: wait for every server (each bounded
		// by the connect timeout, all in parallel) before the request.
		mgr.StartAll()
		mgr.Wait()
		go drainPrint(runner)
		// A signal ends the turn like esc does and the process exits with
		// 128+signal after the deferred shutdown (sub-agents, usage log). A
		// second signal kills at once.
		ctx, sig := interruptible()
		code := runPrint(ctx, ag, runner, prompt, stdout, stderr)
		if s := sig(); s != 0 {
			return 128 + int(s)
		}
		return code
	}

	// Snapshot and window lookup run inside the UI, after the first frame.
	// A snapshot failure must not stop the app; the sidebar shows why.
	var prog *tea.Program // set below; the tracker's notes go through it
	deps := ui.Deps{
		Agent:      ag,
		Config:     cfg,
		Spring:     spring,
		MCP:        mgr,
		SpringPath: config.DefaultSpringPath(),
		StartTracker: func() (*snapshot.Tracker, error) {
			t, err := snapshot.Start(proj, data)
			if err != nil {
				return nil, err
			}
			t.SetNotify(func(n string) { prog.Send(ui.NoteMsg(oneLine(n))) })
			go t.Prune(time.Now()) // old refs and objects; at most once a day, bounded
			return t, nil
		},
		Store:    store,
		Window:   model.Context,
		Runner:   runner,
		Agents:   defs,
		LoadAsks: asks,
		Skills:   allSkills,
		Saved:    saved,
		Notes:    notes,
		Usage:    ulog,

		StartInstructions: func() { loader.Start(context.Background()) },
		Windows:           wins,
		Version:           version,
		CheckUpdate:       func(ctx context.Context) (string, error) { return update.Check(ctx, version) },
		InstallUpdate:     update.Install,
	}
	// Cell motion is enough: the chat viewport only needs wheel events.
	uiModel := ui.New(deps)
	prog = tea.NewProgram(uiModel, tea.WithAltScreen(), tea.WithMouseCellMotion())
	// Whatever ended the program, a turn still running is cancelled so the
	// deferred shutdown can write its usage.
	defer ui.StopTurn(uiModel)
	ulog.OnError(func(err error) { prog.Send(ui.NoteMsg(oneLine("usage log: " + err.Error()))) })
	instrNotes.set(func(n string) { prog.Send(ui.NoteMsg(oneLine(n))) })
	compNotes.set(func(n string) { prog.Send(ui.NoteMsg(oneLine(n))) })
	stallNotes.set(func(n string) { prog.Send(ui.NoteMsg(oneLine(n))) })
	lspNotes.set(func(n string) { prog.Send(ui.NoteMsg(oneLine(n))) })
	// Model-written titles are for the interactive session only: --print
	// would wait for the request or cut it off.
	ag.Titles = cfg.Titles
	ag.TitleModel = titleModel(cfg, ulog, defs)
	ag.OnTitle = func() { prog.Send(ui.TitleMsg{}) }
	// A closed terminal (SIGHUP) or a SIGTERM must not leave background jobs
	// or language servers behind: ask the program to quit so the deferred
	// shutdown runs, and if that stalls, stop them here and exit.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(hup)
	var hupMu sync.Mutex
	var hupSig syscall.Signal
	go func() {
		s, ok := <-hup
		if !ok {
			return
		}
		hupMu.Lock()
		hupSig, _ = s.(syscall.Signal)
		got := hupSig
		hupMu.Unlock()
		prog.Quit()
		time.Sleep(4 * time.Second)
		ag.Jobs.StopAll()
		ag.Jobs.Cleanup()
		ag.LSP.Stop()
		os.Exit(128 + int(got))
	}()
	_, err = prog.Run()
	hupMu.Lock()
	got := hupSig
	hupMu.Unlock()
	if got != 0 {
		return 128 + int(got)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitRuntime
	}
	return exitOK
}

// globalInstructionFiles are the candidates for the global instruction file,
// best first: AGENTS.md next to the global springcode config file, then next
// to the opencode one (each only when the config source reads that kind of
// file), then ~/.claude/CLAUDE.md, which is always one.
func globalInstructionFiles(source string) []string {
	var out []string
	if p := config.DefaultSpringPath(); p != "" && source != config.SourceOpencode {
		out = append(out, filepath.Join(filepath.Dir(p), "AGENTS.md"))
	}
	if p := config.DefaultGlobalPath(); p != "" && source != config.SourceSpringcode {
		out = append(out, filepath.Join(filepath.Dir(p), "AGENTS.md"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, filepath.Join(home, ".claude", "CLAUDE.md"))
	}
	return out
}

// noteSink passes notes on to whoever shows them, once that is set; until
// then they wait.
type noteSink struct {
	mu      sync.Mutex
	show    func(string)
	waiting []string
}

func (s *noteSink) set(show func(string)) {
	s.mu.Lock()
	s.show = show
	waiting := s.waiting
	s.waiting = nil
	s.mu.Unlock()
	for _, n := range waiting {
		show(n)
	}
}

func (s *noteSink) send(notes []string) {
	s.mu.Lock()
	show := s.show
	if show == nil {
		s.waiting = append(s.waiting, notes...)
	}
	s.mu.Unlock()
	if show == nil {
		return
	}
	for _, n := range notes {
		show(n)
	}
}

// parentTools are the main agent's tools: the builtins, the skill tool when
// a skill is enabled, and the subagent tool when there is a sub-agent.
func parentTools(r *agent.Runner, on []skills.Skill) []tool.Tool {
	ts := append(tool.Builtins(), tool.NewTodo()) // off unless a tools map names it
	ts = append(ts, tool.NewWebFetch())
	ts = append(ts, tool.NewPatch())    // sent instead of edit and write to the models that use it: see agent/policy.go
	ts = append(ts, tool.NewQuestion()) // not sent to runs without a user: see Agent.Interactive
	if len(on) > 0 {
		ts = append(ts, skills.NewTool(on))
	}
	if len(r.SubDefs()) > 0 {
		ts = append(ts, agent.NewSubagentTool(r))
	}
	return ts
}

// enabledSkills drops the skills named in skills.disabled.
func enabledSkills(all []skills.Skill, disabled []string) []skills.Skill {
	off := map[string]bool{}
	for _, n := range disabled {
		off[n] = true
	}
	var on []skills.Skill
	for _, s := range all {
		if !off[s.Name] {
			on = append(on, s)
		}
	}
	return on
}

// resolver turns a sub-agent's provider/model into a provider and model ID.
// Its requests are recorded in ulog as the parent's project and session.
func resolver(cfg *config.Config, ulog *usage.Log, parent *agent.Agent) func(string) (provider.Provider, string, error) {
	return func(ref string) (provider.Provider, string, error) {
		p, m, err := cfg.Resolve(ref)
		if err != nil {
			return nil, "", err
		}
		if !p.Supported {
			return nil, "", fmt.Errorf("provider %q is not supported yet", p.ID)
		}
		return ulog.Wrap(provider.NewModelClient(p.BaseURL, p.APIKey, nil, m.RefusesImages), cfg.BaseRef(ref), parent.UsageMeta("sub")), m.ModelID, nil
	}
}

// ensureModel makes sure a sub-agent's model is loaded. Only LM Studio
// providers are checked; a model that is not loaded is loaded after ask
// says yes. A model is never unloaded. Checks of one model run one at a
// time, so sub-agents starting together on it get one prompt and one
// load: the others wait, then find it loaded (ruling A16).
func ensureModel(cfg *config.Config, ask func(ctx context.Context, model, provider string) error) func(context.Context, string) error {
	var mu sync.Mutex
	locks := map[string]chan struct{}{} // per server and model; a token is the lock
	return func(ctx context.Context, ref string) error {
		p, m, err := cfg.Resolve(ref)
		if err != nil {
			return err
		}
		key := lmstudio.Root(p.BaseURL) + "\x00" + m.ModelID
		mu.Lock()
		lock, ok := locks[key]
		if !ok {
			lock = make(chan struct{}, 1)
			locks[key] = lock
		}
		mu.Unlock()
		select {
		case lock <- struct{}{}:
			defer func() { <-lock }()
		case <-ctx.Done():
			return ctx.Err()
		}
		if !lmstudio.IsLMStudio(ctx, p.BaseURL, p.APIKey) {
			return nil
		}
		loaded, err := lmstudio.Loaded(ctx, p.BaseURL, p.APIKey)
		if err != nil {
			return err
		}
		if loaded[m.ModelID] {
			return nil
		}
		name := firstNonEmpty(p.Name, p.ID)
		if err := ask(ctx, m.ModelID, name); err != nil {
			return err
		}
		return lmstudio.Load(ctx, p.BaseURL, p.APIKey, m.ModelID)
	}
}

// drainPrint reads the sub-agents' events in --print mode, where their
// permission requests are denied like the main agent's.
func drainPrint(r *agent.Runner) {
	for e := range r.Events() {
		if p, ok := e.Ev.(agent.PermissionEvent); ok {
			p.Reply <- false
		}
	}
}

// runPrint runs one turn: answer text to stdout, one line per tool to
// stderr, and every permission request denied. When the turn started
// sub-agents, it waits for them and answers their reports in further
// turns, so the exit follows the last of them.
func runPrint(ctx context.Context, ag *agent.Agent, r *agent.Runner, prompt string, stdout, stderr io.Writer) int {
	for text := prompt; ; text = "" {
		if code := printTurn(ctx, ag, text, stdout, stderr); code != exitOK {
			return code
		}
		if ctx.Err() != nil {
			return exitRuntime
		}
		if r == nil {
			return exitOK
		}
		if err := r.Wait(ctx); err != nil {
			if ctx.Err() == nil {
				fmt.Fprintln(stderr, err)
			}
			return exitRuntime
		}
		if r.Pending() == 0 {
			return exitOK
		}
	}
}

// interruptible returns a context cancelled by the first SIGINT, SIGTERM or SIGHUP
// and a function giving that signal (0 if none came). After the first signal
// the default action is restored, so a second one ends the process.
func interruptible() (context.Context, func() syscall.Signal) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	var mu sync.Mutex
	var got syscall.Signal
	go func() {
		s := <-ch
		signal.Stop(ch)
		mu.Lock()
		got, _ = s.(syscall.Signal)
		mu.Unlock()
		cancel()
	}()
	return ctx, func() syscall.Signal {
		mu.Lock()
		defer mu.Unlock()
		return got
	}
}

func printTurn(ctx context.Context, ag *agent.Agent, prompt string, stdout, stderr io.Writer) int {
	out := make(chan agent.Event)
	go ag.Run(ctx, prompt, out)
	names := map[string]string{}
	for ev := range out {
		switch e := ev.(type) {
		case agent.TextEvent:
			fmt.Fprint(stdout, e.Text)
		case agent.ToolStartEvent:
			names[e.ID] = e.Name
		case agent.ToolEndEvent:
			title := e.Result.Title
			if e.Err != nil {
				title = "error: " + e.Err.Error()
			}
			fmt.Fprintf(stderr, "%s  %s\n", names[e.ID], oneLine(title))
		case agent.PermissionEvent:
			e.Reply <- false
		case agent.RetryEvent:
			n := fmt.Sprint(e.Attempt)
			if e.Max > 0 {
				n += "/" + fmt.Sprint(e.Max)
			}
			fmt.Fprintf(stderr, "retrying in %ds (%s): %s\n", int((e.Delay+time.Second-1)/time.Second), n, oneLine(e.Reason))
		case agent.CompactEvent:
			switch {
			case e.Running || errors.Is(e.Err, context.Canceled):
			case e.Err != nil:
				if !e.Quiet {
					fmt.Fprintln(stderr, oneLine("compaction failed: "+agent.FailReason(e.Err)))
				}
			default:
				fmt.Fprintln(stderr, tokens.CompactLabel(e.Before, e.After, e.Estimated))
			}
		case agent.TurnDoneEvent:
			fmt.Fprintln(stdout)
			if e.Err != nil {
				fmt.Fprintln(stderr, oneLine(e.Err.Error()))
				return exitRuntime
			}
			return exitOK
		}
	}
	return exitRuntime
}

func printNotes(w io.Writer, notes []string) {
	for _, n := range notes {
		fmt.Fprintln(w, oneLine(n))
	}
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(permission.Clean(s)), " ")
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// lspServers is the config's servers as the manager takes them.
func lspServers(c config.LSPSettings) []lsp.ServerConfig {
	out := make([]lsp.ServerConfig, 0, len(c.Servers))
	for _, s := range c.Servers {
		out = append(out, lsp.ServerConfig{Name: s.Name, Command: s.Command, Extensions: s.Extensions, Env: s.Env, Init: s.Init})
	}
	return out
}
