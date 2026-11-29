// Package config loads opencode-compatible configuration (v1 and v2 shapes)
// from a global file merged with a project file.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/tailscale/hujson"
)

type Config struct {
	Model      string
	Providers  map[string]Provider
	MCP        map[string]MCPServer
	Permission map[string]string
	Keybinds   map[string]string
}

type Provider struct {
	ID, Name, BaseURL, APIKey, Package string
	Supported                          bool
	Models                             map[string]Model
}

// Model is keyed by its config name; Context is 0 when unknown.
type Model struct {
	Name, ModelID string
	Context       int
}

// MCPServer is one configured MCP server: a local command (stdio) or a remote
// url (streamable HTTP). Environment and Headers apply to the spawned process
// and the HTTP requests respectively.
type MCPServer struct {
	Type        string
	Command     []string
	Cwd         string
	URL         string
	Environment map[string]string
	Headers     map[string]string
	Disabled    bool
}

// SyntaxError reports a JSONC syntax problem with its location.
type SyntaxError struct {
	File string
	Line int
	Msg  string
}

func (e *SyntaxError) Error() string { return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg) }

// DefaultGlobalPath returns $OPENCODE_CONFIG if set, else the first existing of
// ~/.config/opencode/opencode.jsonc and opencode.json (jsonc if neither exists).
func DefaultGlobalPath() string {
	if p := os.Getenv("OPENCODE_CONFIG"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(home, ".config", "opencode")
	for _, name := range []string{"opencode.jsonc", "opencode.json"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return filepath.Join(dir, name)
		}
	}
	return filepath.Join(dir, "opencode.jsonc")
}

// Load reads globalPath and the project's opencode.json(c) in projectDir and
// merges them; project values win. Missing files are skipped.
func Load(globalPath, projectDir string) (*Config, error) {
	return loadFiles(opencodeFiles(globalPath, projectDir))
}

func opencodeFiles(global, projectDir string) []string {
	return []string{global,
		filepath.Join(projectDir, "opencode.json"),
		filepath.Join(projectDir, "opencode.jsonc")}
}

// mergeFiles merges the trees of paths in order; missing files are skipped.
func mergeFiles(paths []string) (map[string]any, error) {
	merged := map[string]any{}
	for _, p := range paths {
		if p == "" {
			continue
		}
		tree, err := readTree(p)
		if err != nil {
			return nil, err
		}
		if tree != nil {
			merged = mergeMaps(merged, tree)
		}
	}
	return merged, nil
}

func loadFiles(paths []string) (*Config, error) {
	merged, err := mergeFiles(paths)
	if err != nil {
		return nil, err
	}
	return normalize(merged)
}

var hujsonPos = regexp.MustCompile(`^hujson: line (\d+), column \d+: (.*)$`)

// syntaxError converts a hujson error ("hujson: line N, column M: msg") to a
// SyntaxError; hujson exposes the position only through its message.
func syntaxError(path string, err error) *SyntaxError {
	se := &SyntaxError{File: path, Line: 1, Msg: err.Error()}
	if m := hujsonPos.FindStringSubmatch(err.Error()); m != nil {
		se.Line, _ = strconv.Atoi(m[1])
		se.Msg = m[2]
	}
	return se
}

// readTree parses a JSONC file into a generic tree with {env:VAR} expanded.
// A missing file yields (nil, nil).
func readTree(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	std, err := hujson.Standardize(b)
	if err != nil {
		return nil, syntaxError(path, err)
	}
	var tree map[string]any
	if err := json.Unmarshal(std, &tree); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	tree = expandEnv(tree).(map[string]any)
	resolveMCPPaths(tree, filepath.Dir(path))
	return tree, nil
}

// mcpEntries returns the MCP server objects in tree, from both shapes
// ({"servers": {...}} and flat), as the live maps inside tree.
func mcpEntries(tree map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	mcp, _ := tree["mcp"].(map[string]any)
	for name, v := range mcp {
		if name == "servers" {
			if nested, ok := v.(map[string]any); ok {
				for n, e := range nested {
					if m, ok := e.(map[string]any); ok {
						out[n] = m
					}
				}
				continue
			}
		}
		if m, ok := v.(map[string]any); ok {
			out[name] = m
		}
	}
	return out
}

// resolveMCPPaths fixes the paths of the MCP servers one file defines: a
// leading ~ in cwd or command[0] becomes the home directory, and a relative
// cwd is resolved against dir, the directory of that file.
func resolveMCPPaths(tree map[string]any, dir string) {
	for _, e := range mcpEntries(tree) {
		if cwd, ok := e["cwd"].(string); ok && cwd != "" {
			cwd = expandHome(cwd)
			if !filepath.IsAbs(cwd) {
				cwd = filepath.Join(dir, cwd)
			}
			e["cwd"] = cwd
		}
		if cmd, ok := e["command"].([]any); ok && len(cmd) > 0 {
			if c0, ok := cmd[0].(string); ok {
				cmd[0] = expandHome(c0)
			}
		}
	}
}

// expandHome replaces a leading "~" or "~/" with the home directory.
func expandHome(p string) string {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[1:])
}

var envRef = regexp.MustCompile(`\{env:([^}]*)\}`)

func expandEnv(v any) any {
	switch t := v.(type) {
	case string:
		return envRef.ReplaceAllStringFunc(t, func(s string) string {
			return os.Getenv(envRef.FindStringSubmatch(s)[1])
		})
	case map[string]any:
		for k, x := range t {
			t[k] = expandEnv(x)
		}
	case []any:
		for i, x := range t {
			t[i] = expandEnv(x)
		}
	}
	return v
}

func mergeMaps(base, over map[string]any) map[string]any {
	for k, v := range over {
		if om, ok := v.(map[string]any); ok {
			if bm, ok := base[k].(map[string]any); ok {
				base[k] = mergeMaps(bm, om)
				continue
			}
		}
		base[k] = v
	}
	return base
}

type rawModel struct {
	ID      string `json:"id"`
	ModelID string `json:"modelID"`
	Name    string `json:"name"`
	Limit   struct {
		Context int `json:"context"`
	} `json:"limit"`
}

type rawProvider struct {
	Name     string `json:"name"`
	Package  string `json:"package"`
	NPM      string `json:"npm"`
	Settings struct {
		BaseURL string `json:"baseURL"`
		APIKey  string `json:"apiKey"`
	} `json:"settings"`
	Options struct {
		BaseURL string `json:"baseURL"`
		APIKey  string `json:"apiKey"`
	} `json:"options"`
	Models map[string]rawModel `json:"models"`
}

type rawMCP struct {
	Type        string            `json:"type"`
	Command     []string          `json:"command"`
	Cwd         string            `json:"cwd"`
	URL         string            `json:"url"`
	Environment map[string]string `json:"environment"`
	Headers     map[string]string `json:"headers"`
	Disabled    bool              `json:"disabled"`
	Enabled     *bool             `json:"enabled"`
}

type rawConfig struct {
	Model       string                 `json:"model"`
	ProvidersV2 map[string]rawProvider `json:"providers"`
	ProvidersV1 map[string]rawProvider `json:"provider"`
	// MCP is either {"servers": {name: server}} or flat {name: server}.
	MCP        map[string]json.RawMessage `json:"mcp"`
	Permission json.RawMessage            `json:"permission"`
	Keybinds   map[string]any             `json:"keybinds"`
}

func normalize(tree map[string]any) (*Config, error) {
	b, err := json.Marshal(tree)
	if err != nil {
		return nil, err
	}
	var raw rawConfig
	if err := json.Unmarshal(b, &raw); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	cfg := &Config{
		Model:      raw.Model,
		Providers:  map[string]Provider{},
		MCP:        map[string]MCPServer{},
		Permission: permissions(raw.Permission),
		Keybinds:   stringValues(raw.Keybinds),
	}
	for _, src := range []map[string]rawProvider{raw.ProvidersV1, raw.ProvidersV2} {
		for id, rp := range src {
			cfg.Providers[id] = buildProvider(id, rp)
		}
	}
	servers := map[string]json.RawMessage{}
	for name, msg := range raw.MCP {
		if name == "servers" {
			var nested map[string]json.RawMessage
			if json.Unmarshal(msg, &nested) == nil {
				for n, m := range nested {
					servers[n] = m
				}
				continue
			}
		}
		servers[name] = msg
	}
	for name, msg := range servers {
		var s rawMCP
		if err := json.Unmarshal(msg, &s); err != nil {
			return nil, fmt.Errorf("config: mcp %q: %w", name, err)
		}
		cfg.MCP[name] = MCPServer{Type: s.Type, Command: s.Command, Cwd: s.Cwd, URL: s.URL,
			Environment: s.Environment, Headers: s.Headers,
			Disabled: s.Disabled || (s.Enabled != nil && !*s.Enabled)}
	}
	return cfg, nil
}

// permissions accepts an object (string values kept) or a bare string, which
// applies to edit, bash and write.
func permissions(msg json.RawMessage) map[string]string {
	var s string
	if json.Unmarshal(msg, &s) == nil && s != "" {
		return map[string]string{"edit": s, "bash": s, "write": s}
	}
	var m map[string]any
	_ = json.Unmarshal(msg, &m)
	return stringValues(m)
}

func buildProvider(id string, rp rawProvider) Provider {
	p := Provider{
		ID:      id,
		Name:    rp.Name,
		Package: firstNonEmpty(rp.Package, rp.NPM),
		BaseURL: firstNonEmpty(rp.Settings.BaseURL, rp.Options.BaseURL),
		APIKey:  firstNonEmpty(rp.Settings.APIKey, rp.Options.APIKey),
		Models:  map[string]Model{},
	}
	p.Supported = strings.Contains(p.Package, "openai-compatible") || p.Package == "@ai-sdk/openai"
	for key, rm := range rp.Models {
		p.Models[key] = Model{
			Name:    firstNonEmpty(rm.Name, key),
			ModelID: firstNonEmpty(rm.ModelID, rm.ID, key),
			Context: rm.Limit.Context,
		}
	}
	return p
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

// stringValues keeps only plain string entries (opencode allows nested objects).
func stringValues(m map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

// Resolve splits "provider/model" on the first slash and looks both up.
func (c *Config) Resolve(ref string) (Provider, Model, error) {
	pid, name, ok := strings.Cut(ref, "/")
	if !ok || pid == "" || name == "" {
		return Provider{}, Model{}, fmt.Errorf("invalid model reference %q: want provider/model", ref)
	}
	p, ok := c.Providers[pid]
	if !ok {
		return Provider{}, Model{}, fmt.Errorf("unknown provider %q", pid)
	}
	m, ok := p.Models[name]
	if !ok {
		return Provider{}, Model{}, fmt.Errorf("unknown model %q for provider %q", name, pid)
	}
	return p, m, nil
}
