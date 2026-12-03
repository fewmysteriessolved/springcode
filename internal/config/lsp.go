package config

import (
	"slices"
	"strings"
)

// LSPServer is one language server of the `lsp` block.
type LSPServer struct {
	Name       string
	Command    []string
	Extensions []string // with the dot
	Env        map[string]string
	Init       map[string]any // initialization: sent as initializationOptions
}

// LSPSettings is the `lsp` block. Off is `lsp: false`. Servers is every
// enabled server by name: gopls is there unless the block turns it off or
// replaces it, whether or not it is installed (the manager reports "not
// found").
type LSPSettings struct {
	Off     bool
	Servers []LSPServer
}

// takeLSP checks the `lsp` block. A bad value is left out with a note (also
// kept for /config) and the default stays.
func (d *doc) takeLSP() {
	v, present := d.tree["lsp"]
	if !present {
		return
	}
	switch v := v.(type) {
	case bool:
		return
	case map[string]any:
		for name, e := range v {
			entry, ok := e.(map[string]any)
			if !ok {
				d.tuiNote("skipped lsp.%s: %s; expected an object", name, notAn("an object", e))
				delete(v, name)
				continue
			}
			if dis, has := entry["disabled"]; has {
				if b, isBool := dis.(bool); !isBool {
					d.tuiNote("skipped lsp.%s.disabled: %s", name, notAn("true or false", dis))
					delete(entry, "disabled")
				} else if b {
					v[name] = map[string]any{"disabled": true}
					continue
				}
			}
			if !d.checkLSPServer(name, entry) {
				delete(v, name)
			}
		}
	default:
		d.tuiNote("skipped lsp: %s; using the default language servers", notAn("true, false or an object", v))
		delete(d.tree, "lsp")
	}
}

// checkLSPServer reports whether the entry can stand as a server; a bad env
// or initialization is only dropped. A server already known (gopls) may
// leave out what it has.
func (d *doc) checkLSPServer(name string, e map[string]any) bool {
	if cmd, ok := stringList(e["command"]); !ok || len(cmd) == 0 {
		d.tuiNote("skipped lsp.%s: command must be a non-empty list of strings", name)
		return false
	}
	exts, ok := stringList(e["extensions"])
	if _, has := e["extensions"]; has && !ok {
		d.tuiNote("skipped lsp.%s: extensions must be a list of strings", name)
		return false
	}
	if len(exts) == 0 && name != "gopls" {
		d.tuiNote("skipped lsp.%s: extensions must name the file types it takes", name)
		return false
	}
	if env, has := e["env"]; has {
		m, isMap := env.(map[string]any)
		good := isMap
		for _, x := range m {
			if _, isStr := x.(string); !isStr {
				good = false
			}
		}
		if !good {
			d.tuiNote("skipped lsp.%s.env: must map names to strings", name)
			delete(e, "env")
		}
	}
	if in, has := e["initialization"]; has {
		if _, isMap := in.(map[string]any); !isMap {
			d.tuiNote("skipped lsp.%s.initialization: %s", name, notAn("an object", in))
			delete(e, "initialization")
		}
	}
	return true
}

func stringList(v any) ([]string, bool) {
	l, ok := v.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(l))
	for _, x := range l {
		s, isStr := x.(string)
		if !isStr {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// lspSettings reads the merged tree, whose entries were checked.
func lspSettings(tree map[string]any) LSPSettings {
	v := tree["lsp"]
	if b, ok := v.(bool); ok && !b {
		return LSPSettings{Off: true}
	}
	entries, _ := v.(map[string]any)
	byName := map[string]LSPServer{"gopls": {Name: "gopls", Command: []string{"gopls"}, Extensions: []string{".go"}}}
	for name, e := range entries {
		m, _ := e.(map[string]any)
		if dis, _ := m["disabled"].(bool); dis {
			delete(byName, name)
			continue
		}
		s := byName[name]
		s.Name = name
		if cmd, ok := stringList(m["command"]); ok && len(cmd) > 0 {
			s.Command = cmd
		}
		if exts, ok := stringList(m["extensions"]); ok && len(exts) > 0 {
			s.Extensions = nil
			for _, x := range exts {
				if !strings.HasPrefix(x, ".") {
					x = "." + x
				}
				s.Extensions = append(s.Extensions, x)
			}
		}
		if env, ok := m["env"].(map[string]any); ok {
			s.Env = map[string]string{}
			for k, x := range env {
				s.Env[k], _ = x.(string)
			}
		}
		if in, ok := m["initialization"].(map[string]any); ok {
			s.Init = in
		}
		if len(s.Command) == 0 || len(s.Extensions) == 0 {
			delete(byName, name)
			continue
		}
		byName[name] = s
	}
	out := LSPSettings{}
	for _, s := range byName {
		out.Servers = append(out.Servers, s)
	}
	slices.SortFunc(out.Servers, func(a, b LSPServer) int { return strings.Compare(a.Name, b.Name) })
	return out
}
