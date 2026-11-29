// Command spring is the springcode terminal coding agent.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/config"
	"github.com/fewmysteriessolved/springcode/internal/mcp"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
	"github.com/fewmysteriessolved/springcode/internal/session"
	"github.com/fewmysteriessolved/springcode/internal/snapshot"
	"github.com/fewmysteriessolved/springcode/internal/tool"
	"github.com/fewmysteriessolved/springcode/internal/ui"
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
		cont, showVersion                   bool
	)
	fs.StringVar(&modelRef, "m", "", "model as provider/model")
	fs.BoolVar(&cont, "c", false, "continue the newest session for this directory")
	fs.BoolVar(&cont, "continue", false, "continue the newest session for this directory")
	fs.StringVar(&sessionID, "s", "", "open session by ID")
	fs.StringVar(&sessionID, "session", "", "open session by ID")
	fs.StringVar(&source, "config-source", "", "config files to use: both, opencode or springcode")
	fs.StringVar(&prompt, "print", "", "run one turn without the TUI and print the answer")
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
	})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitConfig
	}

	ref := firstNonEmpty(modelRef, cfg.Model, firstSupported(cfg))
	if ref == "" {
		fmt.Fprintln(stderr, "no model configured")
		return exitConfig
	}
	prov, model, err := cfg.Resolve(ref)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return exitConfig
	}
	if !prov.Supported {
		fmt.Fprintf(stderr, "provider %q (%s) is not supported yet\n", prov.ID, prov.Package)
		return exitConfig
	}
	cfg.Model = ref // the UI shows the human ref

	data := dataDir()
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

	ag := &agent.Agent{
		Provider: provider.NewOpenAI(prov.BaseURL, prov.APIKey, nil),
		Model:    model.ModelID,
		Tools:    tool.NewRegistry(tool.Builtins()...),
		Extra:    mgr.Tools,
		Rules:    permission.NewRules(cfg.Permission),
		Session:  sess,
		Dir:      cwd,
	}

	if printMode {
		// Scripts must see the tools: wait for every server (each bounded
		// by the connect timeout, all in parallel) before the request.
		mgr.StartAll()
		mgr.Wait()
		return runPrint(ag, prompt, stdout, stderr)
	}

	// Snapshot and window lookup run inside the UI, after the first frame.
	// A snapshot failure must not stop the app; the sidebar shows why.
	deps := ui.Deps{
		Agent:        ag,
		Config:       cfg,
		Spring:       spring,
		MCP:          mgr,
		SpringPath:   config.DefaultSpringPath(),
		StartTracker: func() (*snapshot.Tracker, error) { return snapshot.Start(cwd, data) },
		Store:        store,
		Window:       model.Context,
	}
	// Cell motion is enough: the chat viewport only needs wheel events.
	if _, err := tea.NewProgram(ui.New(deps), tea.WithAltScreen(), tea.WithMouseCellMotion()).Run(); err != nil {
		fmt.Fprintln(stderr, err)
		return exitRuntime
	}
	return exitOK
}

// runPrint runs one turn: answer text to stdout, one line per tool to
// stderr, and every permission request denied.
func runPrint(ag *agent.Agent, prompt string, stdout, stderr io.Writer) int {
	out := make(chan agent.Event)
	go ag.Run(context.Background(), prompt, out)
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

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
