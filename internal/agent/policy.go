package agent

import (
	"strings"

	"github.com/fewmysteriessolved/springcode/internal/tool"
)

// usesPatch reports whether the model edits with apply_patch rather than
// edit and write: the GPT-5 family and later, as opencode decides it. ref is
// the model id, with or without its provider ("openai/gpt-5.1"); the
// open-weight gpt-oss models and gpt-4 use edit and write.
func usesPatch(ref string) bool {
	id := strings.ToLower(ref)
	return strings.Contains(id, "gpt-") && !strings.Contains(id, "oss") && !strings.Contains(id, "gpt-4")
}

// withFileTools picks, among the built-in file tools of ts, the set the
// current model is offered: apply_patch instead of edit and write for the
// models that use it, edit and write without it for the rest. The config's
// tools map decides otherwise: apply_patch true gives patch and takes edit
// and write away (an edit or write that is true as well stays), apply_patch
// false gives edit and write. Tools that do not come built in are never
// touched. The result shares ts when nothing is dropped.
func (a *Agent) withFileTools(r *tool.Registry) *tool.Registry {
	patch := usesPatch(a.Model)
	if on, ok := a.ToolSwitches["apply_patch"]; ok {
		patch = on
	}
	var keep []tool.Tool
	dropped := false
	for _, t := range r.List() {
		drop := false
		if r.Source(t.Name()) == "builtin" {
			switch t.Name() {
			case "apply_patch":
				drop = !patch
			case "edit", "write":
				drop = patch && !a.ToolSwitches[t.Name()]
			}
		}
		if drop {
			dropped = true
			continue
		}
		keep = append(keep, t)
	}
	if !dropped {
		return r
	}
	return tool.NewRegistry(keep...)
}
