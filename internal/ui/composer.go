package ui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// insertImagePath keeps pasted paths editable as compact attachment markers.
func (a *app) insertImagePath(text string) bool {
	path := strings.TrimSpace(text)
	if len(path) > 1 && (path[0] == '"' || path[0] == 39) && path[len(path)-1] == path[0] {
		path = path[1 : len(path)-1]
	}
	if path == "" || strings.ContainsAny(path, "\r\n") {
		return false
	}
	full := path
	if !filepath.IsAbs(full) && a.deps.Agent != nil {
		full = filepath.Join(a.deps.Agent.Dir, path)
	}
	if a.deps.Agent != nil && a.deps.Agent.ReadDenied(path) {
		return false // a denied path stays plain text, unopened
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(full)
	if err != nil {
		return false
	}
	defer f.Close()
	if _, _, err = image.DecodeConfig(f); err != nil {
		return false
	}
	return a.addImageMarker(path)
}

// addImageMarker inserts the next free [Image N] for path; it expands to an
// @path mention on submit. A model that takes no images gets a note instead.
func (a *app) addImageMarker(path string) bool {
	if a.modelRefusesImages() {
		a.note(refuseImageNote)
		return true
	}
	if a.pastes == nil {
		a.pastes = make(map[string]string)
	}
	for n := 1; ; n++ {
		marker := fmt.Sprintf("[Image %d]", n)
		if a.markerFree(marker) {
			a.pastes[marker] = project.FormatMention(path)
			a.input.InsertString(marker)
			return true
		}
	}
}

func (a *app) markerFree(marker string) bool {
	_, clip := a.clipImages[marker]
	return a.pastes[marker] == "" && !clip && !strings.Contains(a.input.Value(), marker)
}

func (a *app) insertPaste(text string) {
	if a.pastes == nil {
		a.pastes = make(map[string]string)
	}
	label := fmt.Sprintf("[Pasted ~%d lines]", strings.Count(text, "\n")+1)
	marker := label
	for n := 2; a.pastes[marker] != "" || strings.Contains(a.input.Value(), marker); n++ {
		marker = fmt.Sprintf("%s #%d]", strings.TrimSuffix(label, "]"), n)
	}
	a.pastes[marker] = text
	a.input.InsertString(marker)
}

func (a *app) expandPastes(text string) string {
	var pairs []string
	for marker, content := range a.pastes {
		pairs = append(pairs, marker, content)
	}
	return strings.NewReplacer(pairs...).Replace(text)
}

type editorResult struct {
	text string
	err  error
}

func (a *app) editDraft() tea.Cmd {
	cmd, done := a.prepareEdit()
	if cmd == nil {
		return nil
	}
	return tea.ExecProcess(cmd, done)
}

// prepareEdit writes the draft to a temp file and returns the editor command
// to run on it and the function that turns its exit into the editorResult
// message. A nil command means a note was shown instead.
func (a *app) prepareEdit() (*exec.Cmd, func(error) tea.Msg) {
	draft := a.expandPastes(a.input.Value())
	if draft == "/editor" {
		draft = ""
	}
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		a.note("set VISUAL or EDITOR to edit the draft")
		return nil, nil
	}
	f, err := os.CreateTemp("", "springcode-draft-*")
	if err != nil {
		a.note(err.Error())
		return nil, nil
	}
	path := f.Name()
	_, err = f.WriteString(draft)
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(path)
		a.note(err.Error())
		return nil, nil
	}
	cmd := exec.Command("sh", "-c", "exec "+editor+` "$1"`, "editor", path)
	return cmd, func(err error) tea.Msg {
		defer os.Remove(path)
		if err != nil {
			return editorResult{draft, err}
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return editorResult{draft, err}
		}
		return editorResult{string(data), nil}
	}
}
