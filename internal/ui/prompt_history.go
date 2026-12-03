package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textarea"
)

type promptHistory struct {
	path    string
	entries []string
	back    int
	draft   string
}

func loadPromptHistory(configPath string) (h promptHistory) {
	if configPath == "" {
		return h
	}
	h.path = filepath.Join(filepath.Dir(configPath), "prompt-history.json")
	data, err := os.ReadFile(h.path)
	if err == nil {
		_ = json.Unmarshal(data, &h.entries)
	}
	return h
}

func (a *app) rememberPrompt(text string) {
	h := &a.history
	h.back = 0
	h.entries = append(h.entries, capHistoryEntry(text))
	if !strings.HasPrefix(text, "!") {
		a.useMentions(text)
	}
	if len(h.entries) > 50 {
		h.entries = h.entries[len(h.entries)-50:]
	}
	if h.path != "" {
		if err := h.save(); err != nil {
			a.note("saving prompt history: " + err.Error())
		}
	}
}

// maxHistoryEntry bounds one stored prompt: a huge paste or a line copied from
// a log can hold megabytes, or secrets, and the file lives on disk.
const maxHistoryEntry = 16 << 10

func capHistoryEntry(text string) string {
	if len(text) <= maxHistoryEntry {
		return text
	}
	cut := maxHistoryEntry
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut] + " [truncated]"
}

func (h *promptHistory) save() error { return h.writeJSON(h.entries) }

// writeJSON replaces the file atomically; it is created owner-only.
func (h *promptHistory) writeJSON(v any) error {
	dir := filepath.Dir(h.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".history-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), h.path)
}

func (h *promptHistory) navigate(input *textarea.Model, up bool) bool {
	line := input.LineInfo()
	if up {
		if input.Line() != 0 || line.RowOffset != 0 || h.back == len(h.entries) {
			return false
		}
		if h.back == 0 {
			h.draft = input.Value()
		}
		h.back++
	} else {
		if input.Line() != input.LineCount()-1 || line.RowOffset+1 < line.Height || h.back == 0 {
			return false
		}
		h.back--
	}
	value := h.draft
	if h.back > 0 {
		value = h.entries[len(h.entries)-h.back]
	}
	input.SetValue(value)
	return true
}
