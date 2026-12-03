package ui

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

// clipboardTimeout bounds the external clipboard command.
const clipboardTimeout = 2 * time.Second

var errNoClipboardImage = errors.New("no image on the clipboard")

// clipImageMsg is the result of a clipboard read. fallback is set when ctrl+v
// started it: without an image the key then pastes text as before.
type clipImageMsg struct {
	data     []byte
	err      error
	fallback bool
	text     string // whitespace the paste carried, put back when no image came
}

// readClipboardImage returns PNG bytes from the system clipboard.
func readClipboardImage(ctx context.Context) ([]byte, error) {
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.CommandContext(ctx, "osascript", "-e", "the clipboard as «class PNGf»").Output()
		if err != nil {
			return nil, errNoClipboardImage
		}
		return parsePNGf(out)
	default:
		for _, c := range [][]string{
			{"wl-paste", "--type", "image/png"},
			{"xclip", "-selection", "clipboard", "-t", "image/png", "-o"},
		} {
			if _, err := exec.LookPath(c[0]); err != nil {
				continue
			}
			out, err := exec.CommandContext(ctx, c[0], c[1:]...).Output()
			if err == nil && len(out) > 0 {
				return out, nil
			}
		}
		return nil, errNoClipboardImage
	}
}

// parsePNGf decodes osascript's «data PNGf…» hex rendering.
func parsePNGf(out []byte) ([]byte, error) {
	s := strings.TrimSpace(string(out))
	s = strings.TrimSuffix(strings.TrimPrefix(s, "«data PNGf"), "»")
	data, err := hex.DecodeString(s)
	if err != nil || len(data) == 0 {
		return nil, errNoClipboardImage
	}
	return data, nil
}

// clipboardImageCmd reads the clipboard off the UI loop, with a timeout.
func (a *app) clipboardImageCmd(fallback bool, text string) tea.Cmd {
	read := a.deps.ClipboardImage
	if read == nil {
		read = readClipboardImage
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), clipboardTimeout)
		defer cancel()
		data, err := read(ctx)
		return clipImageMsg{data: data, err: err, fallback: fallback, text: text}
	}
}

// modelRefusesImages reports whether config says the active model takes none.
func (a *app) modelRefusesImages() bool {
	if a.deps.Config == nil {
		return false
	}
	_, m, err := a.deps.Config.Resolve(a.modelRef)
	return err == nil && m.RefusesImages
}

const refuseImageNote = "this model does not accept images"

// onClipImage attaches the clipboard image like a pasted image path.
func (a *app) onClipImage(m clipImageMsg) (tea.Model, tea.Cmd) {
	if m.err == nil && len(m.data) > 0 {
		if _, _, err := image.DecodeConfig(bytes.NewReader(m.data)); err != nil {
			m.err = err
		}
	}
	if m.err != nil || len(m.data) == 0 {
		if m.fallback {
			return a.updateInput(tea.KeyMsg{Type: tea.KeyCtrlV})
		}
		if m.text != "" {
			a.input.InsertString(m.text)
			a.layout()
		}
		return a, nil
	}
	if a.modelRefusesImages() {
		a.note(refuseImageNote)
		return a, nil
	}
	img, err := provider.NormalizeImage(m.data) // scales to the media.image limits
	if err != nil {
		a.note("image: " + err.Error())
		return a, nil
	}
	if a.clipImages == nil {
		a.clipImages = make(map[string]provider.Image)
	}
	for n := 1; ; n++ {
		marker := fmt.Sprintf("[Image %d]", n)
		if a.markerFree(marker) {
			a.clipImages[marker] = img
			a.input.InsertString(marker)
			break
		}
	}
	a.lastKey = a.now()
	a.layout()
	return a, nil
}

// clipImage is a clipboard image with the marker that names it in the text.
type clipImage struct {
	marker string
	img    provider.Image
}

// hasClipImages reports whether text still holds a clipboard image marker.
func (a *app) hasClipImages(text string) bool {
	for marker := range a.clipImages {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// takeClipImages returns the clipboard images whose markers remain in text,
// in text order, and forgets all of them.
func (a *app) takeClipImages(text string) []clipImage {
	var out []clipImage
	for marker, img := range a.clipImages {
		if strings.Contains(text, marker) {
			out = append(out, clipImage{marker, img})
		}
	}
	slices.SortFunc(out, func(x, y clipImage) int { return strings.Index(text, x.marker) - strings.Index(text, y.marker) })
	a.clipImages = nil
	return out
}

func imagesOf(clips []clipImage) []provider.Image {
	var out []provider.Image
	for _, c := range clips {
		out = append(out, c.img)
	}
	return out
}

func (a *app) resetPastes() { a.pastes, a.clipImages = nil, nil }
