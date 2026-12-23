package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tailscale/hujson"

	"github.com/fewmysteriessolved/springcode/internal/permission"
)

// Config sources: which files supply the opencode keys.
const (
	SourceBoth       = "both"
	SourceOpencode   = "opencode"
	SourceSpringcode = "springcode"
)

// Approval modes: the permission defaults.
const (
	ApprovalAuto   = "auto"
	ApprovalManual = "manual"
)

// Spring holds springcode-only settings.
type Spring struct {
	SidebarSections []string
	SidebarLogo     bool // sidebar.logo; false skips the logo section
	SidebarMinWidth int
	StatusbarHidden bool
	StatusbarItems  []string // statusbar.items: which items show, left to right
	ConfigSource    string
	Approval        string   // approval: auto or manual
	MaxParallel     int      // subagents.maxParallel: sub-agents running at once
	SkillPaths      []string // skills.paths: extra skill folders
	SkillsSource    string   // skills.source: both, opencode or springcode
	SkillsDisabled  []string // skills.disabled: names of skills turned off
	ToolOutput      string   // tui.tool_output: collapsed, expanded or errors
	ToolOutputLines int      // tui.tool_output_lines: lines an open tool row shows
	TUINotes        []string // what /config says about bad tui values
	Theme           string   // theme: lower-cased name from springcode files, "" if unset
	UpdateCheck     bool     // updateCheck: look for a newer release at start
}

// DefaultSpringPath is $SPRINGCODE_CONFIG if set, else
// ~/.config/springcode/springcode.jsonc.
func DefaultSpringPath() string {
	if p := os.Getenv("SPRINGCODE_CONFIG"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "springcode", "springcode.jsonc")
}

func defaultSpring() Spring {
	return Spring{
		SidebarSections: []string{"logo", "session", "model", "context", "files", "todo", "agents", "mcp"},
		SidebarLogo:     true,
		SidebarMinWidth: 100,
		StatusbarItems:  []string{"mode", "model", "ctx", "speed", "files", "agents", "mcp"},
		ConfigSource:    SourceBoth,
		Approval:        ApprovalAuto,
		MaxParallel:     3,
		SkillsSource:    SourceBoth,
		ToolOutput:      ToolOutputCollapsed,
		ToolOutputLines: DefaultToolOutputLines,
		UpdateCheck:     true,
	}
}

// LoadSpring reads the UI keys from path; a missing file yields defaults.
func LoadSpring(path string) (Spring, error) {
	docs, err := readGlobal(nil, &doc{path: path, global: true, spring: true, uiOnly: true})
	if err != nil {
		return defaultSpring(), err
	}
	for _, d := range docs {
		if err := d.parse(); err != nil {
			return defaultSpring(), err
		}
	}
	s := springFrom(docs)
	s.Approval, _, err = loadApproval(docs)
	return s, err
}

// LoadOptions selects the files LoadAll reads. Source is empty unless the
// --config-source flag was given, and Model unless -m was.
type LoadOptions struct {
	OpencodeGlobal, SpringGlobal, ProjectDir, Source, Model string
}

// LoadAll loads the opencode keys and the springcode UI keys from the files
// the config source selects. Later files win; maps merge key by key. From
// lowest to highest priority they are: the global opencode and springcode
// files, then opencode.json(c), .opencode/opencode.json(c) and
// springcode.json(c), each of the folders above ProjectDir before its own.
//
//	both:       all of them
//	opencode:   opencode files for the opencode keys; UI keys also from springcode files
//	springcode: springcode files only
func LoadAll(opts LoadOptions) (*Config, Spring, error) {
	src, err := configSource(opts)
	if err != nil {
		return nil, defaultSpring(), err
	}
	docs, notes, err := discover(opts, src)
	if err != nil {
		return nil, defaultSpring(), err
	}
	var full []*doc // those whose opencode keys count
	for _, d := range docs {
		if err := d.parse(); err != nil {
			return nil, defaultSpring(), err
		}
		notes = append(notes, d.notes...)
		if !d.uiOnly {
			full = append(full, d)
		}
	}
	cfg := buildConfig(full)
	cfg.Notes = notes
	if opts.Model != "" {
		cfg.Model, cfg.Variant, cfg.modelWritten = opts.Model, "", ""
	}
	cfg.splitVariant()
	if cfg.Permissions, err = loadRules(full); err != nil {
		return nil, defaultSpring(), err
	}
	spring := springFrom(docs)
	var more []string
	if spring.Approval, more, err = loadApproval(docs); err != nil {
		return nil, spring, err
	}
	cfg.Notes = append(cfg.Notes, more...)
	spring.ConfigSource = src
	return cfg, spring, nil
}

func validSource(s string) bool {
	return s == SourceBoth || s == SourceOpencode || s == SourceSpringcode
}

// configSource resolves the source: the flag wins, else the global
// springcode file's configSource, else both.
func configSource(opts LoadOptions) (string, error) {
	if opts.Source != "" {
		if !validSource(opts.Source) {
			return "", fmt.Errorf("--config-source must be both, opencode or springcode")
		}
		return opts.Source, nil
	}
	if opts.SpringGlobal == "" {
		return SourceBoth, nil
	}
	b, err := os.ReadFile(opts.SpringGlobal)
	if errors.Is(err, fs.ErrNotExist) {
		return SourceBoth, nil
	}
	if err != nil {
		return "", err
	}
	std, err := hujson.Standardize(b)
	if err != nil {
		return "", syntaxError(opts.SpringGlobal, err)
	}
	val, line, found := topLevelString(std, "configSource")
	if !found {
		return SourceBoth, nil
	}
	if !validSource(val) {
		return "", &SyntaxError{File: opts.SpringGlobal, Line: line,
			Msg: "configSource must be both, opencode or springcode"}
	}
	return val, nil
}

// loadApproval reads the approval mode of the springcode files of docs, the
// last one winning, except that a project file can only tighten: its "auto"
// does not replace a "manual" (a note says so). Any other value than a mode is
// an error, also where a later one replaces it. opencode files have no such
// key.
func loadApproval(docs []*doc) (string, []string, error) {
	var notes []string
	mode := ApprovalAuto
	for _, d := range docs {
		if !d.spring {
			continue
		}
		v, err := hujson.Parse(d.data)
		if err != nil {
			return mode, notes, syntaxError(d.path, err)
		}
		top, ok := v.Value.(*hujson.Object)
		if !ok {
			continue // null: an empty file
		}
		for i := range top.Members {
			m := &top.Members[i]
			if s, _ := stringOf(&m.Name); s != "approval" {
				continue
			}
			line := 1 + bytes.Count(d.data[:m.Value.StartOffset], []byte("\n"))
			s, _ := stringOf(&m.Value)
			e := expand(d.path, s)
			if msg := e.problem(); msg != "" {
				return mode, notes, &permission.RuleError{File: d.path, Line: line, Key: "approval", Msg: msg}
			}
			if e.text != ApprovalAuto && e.text != ApprovalManual {
				return mode, notes, &SyntaxError{File: d.path, Line: line, Msg: "approval must be auto or manual"}
			}
			if !d.global && mode == ApprovalManual && e.text == ApprovalAuto {
				notes = append(notes, cleanText(fmt.Sprintf("%s: approval %q ignored; a project file can only set %q", d.path, e.text, ApprovalManual)))
				continue
			}
			mode = e.text
		}
	}
	return mode, notes, nil
}

// topLevelString finds a top-level key in standardized JSON and returns its
// value as a string ("" if not a string) and the line the value ends on.
// Standardize keeps comment bytes as spaces, so offsets match the source.
func topLevelString(std []byte, key string) (val string, line int, found bool) {
	dec := json.NewDecoder(bytes.NewReader(std))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return "", 0, false
	}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return "", 0, false
		}
		var v any
		if err := dec.Decode(&v); err != nil && err != io.EOF {
			return "", 0, false
		}
		if kt == key {
			s, _ := v.(string)
			return s, 1 + bytes.Count(std[:dec.InputOffset()], []byte("\n")), true
		}
	}
	return "", 0, false
}

// springFrom reads the UI keys of docs, whose values were checked.
func springFrom(docs []*doc) Spring {
	s := defaultSpring()
	var raw struct {
		Sidebar struct {
			Sections []string `json:"sections"`
			Logo     *bool    `json:"logo"`
			MinWidth *int     `json:"minWidth"`
		} `json:"sidebar"`
		Statusbar struct {
			Hidden bool     `json:"hidden"`
			Items  []string `json:"items"`
		} `json:"statusbar"`
		Subagents struct {
			MaxParallel *int `json:"maxParallel"`
		} `json:"subagents"`
		Skills struct {
			Source   *string  `json:"source"`
			Disabled []string `json:"disabled"`
		} `json:"skills"`
		UpdateCheck *bool `json:"updateCheck"`
	}
	tree := mergeDocs(docs)
	for _, key := range uiKeys {
		_ = decode(map[string]any{key: tree[key]}, &raw)
	}
	if raw.Sidebar.Sections != nil {
		s.SidebarSections = raw.Sidebar.Sections
	}
	if raw.Sidebar.Logo != nil {
		s.SidebarLogo = *raw.Sidebar.Logo
	}
	if raw.Sidebar.MinWidth != nil {
		s.SidebarMinWidth = *raw.Sidebar.MinWidth
	}
	if p := raw.Subagents.MaxParallel; p != nil && *p > 0 {
		s.MaxParallel = *p
	}
	for _, d := range docs {
		s.SkillPaths = append(s.SkillPaths, d.skills...)
	}
	if raw.Skills.Source != nil {
		s.SkillsSource = *raw.Skills.Source
	}
	s.SkillsDisabled = raw.Skills.Disabled
	s.ToolOutput, s.ToolOutputLines = tuiSettings(tree)
	for _, d := range docs {
		s.TUINotes = append(s.TUINotes, d.tuiNotes...)
	}
	for _, d := range docs {
		if !d.spring {
			continue // opencode has its own theme key, with other names
		}
		if v, ok := d.raw["theme"].(string); ok {
			s.Theme = strings.ToLower(strings.TrimSpace(v))
		}
	}
	if raw.UpdateCheck != nil {
		s.UpdateCheck = *raw.UpdateCheck
	}
	s.StatusbarHidden = raw.Statusbar.Hidden
	if raw.Statusbar.Items != nil {
		s.StatusbarItems = raw.Statusbar.Items
	}
	return s
}
