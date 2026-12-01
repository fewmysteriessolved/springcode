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
		SidebarSections: []string{"logo", "session", "model", "context", "files", "agents", "mcp"},
		SidebarLogo:     true,
		SidebarMinWidth: 100,
		StatusbarItems:  []string{"mode", "model", "ctx", "speed", "files", "agents", "mcp"},
		ConfigSource:    SourceBoth,
		Approval:        ApprovalAuto,
		MaxParallel:     3,
		SkillsSource:    SourceBoth,
	}
}

// LoadSpring reads the UI keys from path; a missing file yields defaults.
func LoadSpring(path string) (Spring, error) {
	tree, err := mergeFiles([]string{path})
	if err != nil {
		return defaultSpring(), err
	}
	s, err := springFromTree(tree)
	if err != nil {
		return s, err
	}
	s.Approval, err = loadApproval([]string{path})
	return s, err
}

// LoadOptions selects the files LoadAll reads. Source is empty unless the
// --config-source flag was given.
type LoadOptions struct {
	OpencodeGlobal, SpringGlobal, ProjectDir, Source string
}

// LoadAll loads the opencode keys and the springcode UI keys from the files
// the config source selects. Later files win; maps merge key by key.
//
//	both:       global opencode, global springcode, project opencode, project springcode
//	opencode:   opencode files for the opencode keys; UI keys also from springcode files
//	springcode: springcode files only
func LoadAll(opts LoadOptions) (*Config, Spring, error) {
	src, err := configSource(opts)
	if err != nil {
		return nil, defaultSpring(), err
	}
	oc := opencodeFiles(opts.OpencodeGlobal, opts.ProjectDir)
	sp := []string{opts.SpringGlobal,
		filepath.Join(opts.ProjectDir, "springcode.json"),
		filepath.Join(opts.ProjectDir, "springcode.jsonc")}
	all := []string{oc[0], opts.SpringGlobal, oc[1], oc[2], sp[1], sp[2]}

	var cfgFiles, uiFiles []string
	switch src {
	case SourceSpringcode:
		cfgFiles, uiFiles = sp, sp
	case SourceOpencode:
		cfgFiles, uiFiles = oc, all
	default:
		cfgFiles, uiFiles = all, all
	}
	cfg, err := loadFiles(cfgFiles)
	if err != nil {
		return nil, defaultSpring(), err
	}
	if cfg.Permissions, err = loadRules(cfgFiles, oc, sp); err != nil {
		return nil, defaultSpring(), err
	}
	ocFiles := oc
	if src == SourceSpringcode {
		ocFiles = nil
	}
	if err := markMCP(cfg, cfgFiles, ocFiles); err != nil {
		return nil, defaultSpring(), err
	}
	ui, err := mergeFiles(uiFiles)
	if err != nil {
		return nil, defaultSpring(), err
	}
	spring, err := springFromTree(ui)
	if err != nil {
		return nil, spring, err
	}
	if spring.Approval, err = loadApproval(sp); err != nil {
		return nil, spring, err
	}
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

// loadApproval reads the approval mode of the springcode files paths, the
// last one winning. Any other value than a mode is an error, also where a
// later one replaces it. opencode files have no such key.
func loadApproval(paths []string) (string, error) {
	mode := ApprovalAuto
	for _, p := range paths {
		if p == "" {
			continue
		}
		b, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return mode, err
		}
		v, err := hujson.Parse(b)
		if err != nil {
			return mode, syntaxError(p, err)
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
			s, _ := stringOf(&m.Value)
			if s = ExpandEnv(s); s != ApprovalAuto && s != ApprovalManual {
				return mode, &SyntaxError{File: p, Line: 1 + bytes.Count(b[:m.Value.StartOffset], []byte("\n")),
					Msg: "approval must be auto or manual"}
			}
			mode = s
		}
	}
	return mode, nil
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

func springFromTree(tree map[string]any) (Spring, error) {
	s := defaultSpring()
	b, err := json.Marshal(tree)
	if err != nil {
		return s, err
	}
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
			Paths    []string `json:"paths"`
			Source   *string  `json:"source"`
			Disabled []string `json:"disabled"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return s, fmt.Errorf("config: %s", strings.TrimPrefix(err.Error(), "json: "))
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
	s.SkillPaths = raw.Skills.Paths
	if raw.Skills.Source != nil {
		if !validSource(*raw.Skills.Source) {
			return s, fmt.Errorf("config: skills.source must be both, opencode or springcode")
		}
		s.SkillsSource = *raw.Skills.Source
	}
	s.SkillsDisabled = raw.Skills.Disabled
	s.StatusbarHidden = raw.Statusbar.Hidden
	if raw.Statusbar.Items != nil {
		s.StatusbarItems = raw.Statusbar.Items
	}
	return s, nil
}
