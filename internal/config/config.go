// Package config loads opencode-compatible configuration (v1 and v2 shapes)
// from the global files and those of the project and the folders above it.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/compact"
	"github.com/fewmysteriessolved/springcode/internal/instructions"
	"github.com/fewmysteriessolved/springcode/internal/permission"
)

type Config struct {
	Model       string
	Variant     string // of Model; not sent to the provider yet
	Providers   map[string]Provider
	MCP         map[string]MCPServer
	Permissions permission.Set
	Keybinds    map[string]string
	// AgentBlocks holds the `agent` and `agents` blocks of the config files
	// in file order, the older `agent` block before `agents` within a file.
	// internal/agents reads them.
	AgentBlocks []AgentBlock
	// Instructions are the entries of the `instructions` lists of the files,
	// lowest priority first; a pattern given twice is kept once.
	Instructions []instructions.Source
	// Compaction is the `compaction` block: automatic summaries of long
	// conversations.
	Compaction compact.Settings
	// Titles is false when the config says `"titles": false`: sessions keep
	// their first-message title. SmallModel is `small_model` (provider/model
	// without a variant), "" when not set.
	Titles     bool
	SmallModel string
	// Stall is `stall_check`.
	Stall StallCheck
	// LSP is `lsp`.
	LSP LSPSettings
	// Notes say what was skipped or is not applied.
	Notes []string
	// modelWritten is Model as written when a {file:} or {env:} reference made it.
	modelWritten string
}

type Provider struct {
	ID, Name, BaseURL, APIKey, Package string
	Supported                          bool
	Models                             map[string]Model
}

// Model is keyed by its config name; Context is 0 when unknown.
type Model struct {
	RefusesImages bool
	Name, ModelID string
	Context       int
	// Cost is the price per million tokens; nil when the config has none.
	Cost *Cost
}

// Cost is what a model charges per million tokens, in any one currency.
type Cost struct {
	Input, Output, CacheRead float64
	// HasCacheRead is false when no cache price was given: cached tokens
	// then cost Input.
	HasCacheRead bool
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
	// FromOpencode is set when an opencode config file defines the server;
	// springcode then only overrides it and never removes it.
	FromOpencode bool
	// AuthRef is the Authorization header as written, before expansion.
	AuthRef string
}

// SyntaxError reports a JSONC syntax problem with its location.
type SyntaxError struct {
	File string
	Line int
	Msg  string
}

func (e *SyntaxError) Error() string {
	return permission.Clean(fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Msg))
}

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

// Load reads globalPath and the project's opencode files.
func Load(globalPath, projectDir string) (*Config, error) {
	cfg, _, err := LoadAll(LoadOptions{OpencodeGlobal: globalPath, ProjectDir: projectDir, Source: SourceOpencode})
	return cfg, err
}

// mergeDocs merges the trees of docs in order.
func mergeDocs(docs []*doc) map[string]any {
	merged := map[string]any{}
	for _, d := range docs {
		mergeMaps(merged, d.tree)
	}
	return merged
}

// buildConfig is the opencode keys of docs.
func buildConfig(docs []*doc) *Config {
	cfg := normalize(mergeDocs(docs))
	for _, d := range docs {
		if d.model != nil {
			cfg.Model, cfg.Variant, cfg.modelWritten = d.model.ref, d.model.variant, d.model.written
		}
		// internal/agents merges the definitions of one agent in file order, so
		// the files are kept apart here.
		cfg.AgentBlocks = append(cfg.AgentBlocks, d.agentBlocks()...)
		for _, src := range d.instructions {
			if !slices.ContainsFunc(cfg.Instructions, func(o instructions.Source) bool { return o.Pattern == src.Pattern }) {
				cfg.Instructions = append(cfg.Instructions, src)
			}
		}
	}
	markMCP(cfg, docs)
	return cfg
}

// splitVariant moves the variant from Model to Variant and notes it.
func (c *Config) splitVariant() {
	if c.Variant == "" {
		c.Model, c.Variant = c.splitRef(c.Model)
	}
	switch {
	case c.Variant == "":
	case c.modelWritten != "":
		c.Notes = append(c.Notes, "the model variant is not applied yet")
	default:
		c.Notes = append(c.Notes, fmt.Sprintf("model variant %q is not applied yet", c.Variant))
	}
}

// ParseModelRef splits the variant off a model reference: "a/b#high" is
// "a/b" and "high".
func ParseModelRef(s string) (ref, variant string) {
	slash, hash := strings.Index(s, "/"), strings.LastIndex(s, "#")
	if slash < 0 || hash < slash+2 || hash == len(s)-1 {
		return s, ""
	}
	return s[:hash], s[hash+1:]
}

// splitRef is ParseModelRef, except for a model whose key has a # in it.
func (c *Config) splitRef(s string) (ref, variant string) {
	pid, name, _ := strings.Cut(s, "/")
	if _, ok := c.Providers[pid].Models[name]; ok {
		return s, ""
	}
	return ParseModelRef(s)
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

// flattenMCP rewrites one file's MCP servers to the flat shape: entries of
// {"servers": {...}} move up to mcp.<name>, with flat entries of the same
// name in that file merged over them. Done per file before merging, it
// leaves only file order to decide which file wins.
func flattenMCP(tree map[string]any) {
	mcp, ok := tree["mcp"].(map[string]any)
	if !ok {
		return
	}
	nested, ok := mcp["servers"].(map[string]any)
	if !ok {
		return
	}
	delete(mcp, "servers")
	for n, e := range nested {
		m, ok := e.(map[string]any)
		if !ok {
			continue
		}
		if flat, ok := mcp[n].(map[string]any); ok {
			m = mergeMaps(m, flat)
		}
		mcp[n] = m
	}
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

// mcpServers returns the server entries of a tree whose files were
// flattened (flattenMCP), as fresh maps.
func mcpServers(tree map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	mcp, _ := tree["mcp"].(map[string]any)
	for n, e := range mcp {
		if m, ok := e.(map[string]any); ok {
			out[n] = mergeMaps(map[string]any{}, m)
		}
	}
	return out
}

// markMCP sets FromOpencode for servers that an opencode file defines and
// AuthRef from the Authorization headers as written.
func markMCP(cfg *Config, docs []*doc) {
	raw := map[string]any{}
	for _, d := range docs {
		mergeMaps(raw, d.raw)
		if d.spring {
			continue
		}
		for name := range mcpServers(d.raw) {
			if s, ok := cfg.MCP[name]; ok {
				s.FromOpencode = true
				cfg.MCP[name] = s
			}
		}
	}
	for name, e := range mcpServers(raw) {
		h, _ := e["headers"].(map[string]any)
		if ref, ok := h["Authorization"].(string); ok {
			if s, ok := cfg.MCP[name]; ok {
				s.AuthRef = ref
				cfg.MCP[name] = s
			}
		}
	}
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

// mergeMaps merges over into base, which then shares no maps with it.
func mergeMaps(base, over map[string]any) map[string]any {
	for k, v := range over {
		if om, ok := v.(map[string]any); ok {
			bm, ok := base[k].(map[string]any)
			if !ok {
				bm = map[string]any{}
			}
			base[k] = mergeMaps(bm, om)
			continue
		}
		base[k] = v
	}
	return base
}

type rawModel struct {
	Modalities struct {
		Input []string `json:"input"`
	} `json:"modalities"`
	ID      string `json:"id"`
	ModelID string `json:"modelID"`
	Name    string `json:"name"`
	Limit   struct {
		Context int `json:"context"`
	} `json:"limit"`
	Cost any `json:"cost"` // checked and cleaned by checkCost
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

// normalize reads the merged tree, whose entries were checked in each file.
func normalize(tree map[string]any) *Config {
	keybinds, _ := tree["keybinds"].(map[string]any)
	cfg := &Config{
		Providers:  map[string]Provider{},
		MCP:        map[string]MCPServer{},
		Keybinds:   stringValues(keybinds),
		Compaction: compactionSettings(tree),
	}
	cfg.Titles, cfg.SmallModel = titleSettings(tree)
	cfg.Stall = stallSettings(tree)
	cfg.LSP = lspSettings(tree)
	for _, key := range []string{"provider", "providers"} {
		all, _ := tree[key].(map[string]any)
		for id, v := range all {
			var rp rawProvider
			if decode(v, &rp) == nil {
				cfg.Providers[id] = buildProvider(id, rp)
			}
		}
	}
	for name, entry := range mcpServers(tree) {
		var s rawMCP
		if decode(entry, &s) != nil {
			continue
		}
		if s.Type == "" && len(s.Command) == 0 && s.URL == "" {
			continue // an override (say {"enabled": false}) of nothing
		}
		disabled := s.Disabled
		if s.Enabled != nil {
			disabled = !*s.Enabled // enabled, as springcode writes it, wins
		}
		cfg.MCP[name] = MCPServer{Type: s.Type, Command: s.Command, Cwd: s.Cwd, URL: s.URL,
			Environment: s.Environment, Headers: s.Headers, Disabled: disabled}
	}
	return cfg
}

// AgentBlock is one `agent`, `mode` or `agents` block of a config file, kept as
// written: nothing in it is expanded, so that internal/agents expands the
// rules of an agent once, as one object.
type AgentBlock struct {
	File   string // the config file
	Key    string // "agent", "mode" or "agents"
	Agents []AgentEntry
}

// AgentEntry is one agent of a block.
type AgentEntry struct {
	Name string
	// Raw is the agent's value as plain JSON, as written otherwise: the
	// order of its keys is the file's.
	Raw []byte
	// Line is the line of the file Raw starts at.
	Line int
}

// agentBlocks returns the `agent`, `mode` and `agents` blocks of d in that
// order, as opencode merges them: the older `agent` first, `mode` over it,
// `agents` over both. A key given twice counts twice, and one whose value is
// not an object (check notes it) leaves the others alone.
func (d *doc) agentBlocks() []AgentBlock {
	var out []AgentBlock
	for _, key := range []string{"agent", "mode", "agents"} {
		for _, raw := range membersOf(d.std, key) {
			if b := d.agentBlock(key, raw); len(b.Agents) > 0 {
				out = append(out, b)
			}
		}
	}
	return out
}

func (d *doc) agentBlock(key string, block member) AgentBlock {
	b := AgentBlock{File: d.path, Key: key}
	if !bytes.HasPrefix(block.value, []byte("{")) {
		return b
	}
	for _, m := range membersOf(block.value, "") {
		line := 1 + bytes.Count(d.std[:block.at+m.at], []byte("\n"))
		b.Agents = append(b.Agents, AgentEntry{Name: m.name, Raw: m.value, Line: line})
	}
	return b
}

// member is one entry of a JSON object: its key, its value, and the offset
// of the value.
type member struct {
	name  string
	value []byte
	at    int
}

// membersOf is the entries of the JSON object std, in order; with a key, only
// those with it.
func membersOf(std []byte, key string) []member {
	dec := json.NewDecoder(bytes.NewReader(std))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var out []member
	for dec.More() {
		t, err := dec.Token()
		name, ok := t.(string)
		if err != nil || !ok {
			return out
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return out
		}
		if key == "" || name == key {
			out = append(out, member{name, raw, int(dec.InputOffset()) - len(raw)})
		}
	}
	return out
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
		refusesImages := rm.Modalities.Input != nil
		for _, input := range rm.Modalities.Input {
			if input == "image" {
				refusesImages = false
				break
			}
		}
		p.Models[key] = Model{
			RefusesImages: refusesImages,
			Name:          firstNonEmpty(rm.Name, key),
			ModelID:       firstNonEmpty(rm.ModelID, rm.ID, key),
			Context:       rm.Limit.Context,
			Cost:          buildCost(rm.Cost),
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

// ModelWritten is the model as written in the file when a {file:} or {env:}
// reference made it, which messages name instead of the value; "" when it was
// written out or the -m flag gave it.
func (c *Config) ModelWritten() string { return c.modelWritten }

// BaseRef is ref without its variant: the provider/model key.
func (c *Config) BaseRef(ref string) string {
	ref, _ = c.splitRef(ref)
	return ref
}

// Resolve splits "provider/model" on the first slash and looks both up. A
// variant is left out.
func (c *Config) Resolve(ref string) (Provider, Model, error) {
	p, m, err := c.resolve(ref)
	if err != nil && c.modelWritten != "" && ref == c.Model {
		err = fmt.Errorf("the model %s names is not configured", permission.Clean(c.modelWritten))
	}
	return p, m, err
}

func (c *Config) resolve(ref string) (Provider, Model, error) {
	ref, _ = c.splitRef(ref)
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
