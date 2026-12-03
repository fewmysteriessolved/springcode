package ui

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func clipPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 3, 3))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func clipEnv(t *testing.T, reader func(context.Context) ([]byte, error)) *agentsEnv {
	t.Helper()
	env := newAgentsApp(t, nil)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env.ag.Dir = dir
	env.ag.Project = project.Find(dir)
	env.a.deps.Run = nil
	env.a.deps.ClipboardImage = reader
	return env
}

func ctrlV(env *agentsEnv, t *testing.T) {
	t.Helper()
	_, cmd := env.a.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	if cmd == nil {
		t.Fatal("ctrl+v returned no command")
	}
	env.drive(t, func() bool { return strings.Contains(env.a.input.Value(), "[Image") }, cmd)
}

func TestCtrlVAttachesClipboardImage(t *testing.T) {
	want := clipPNG(t)
	env := clipEnv(t, func(context.Context) ([]byte, error) { return want, nil })
	ctrlV(env, t)
	if got := env.a.input.Value(); got != "[Image 1]" {
		t.Fatalf("input = %q", got)
	}
	_, cmd := env.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	env.drive(t, func() bool { return !env.a.running }, cmd)
	found := false
	for _, req := range env.prov.requests() {
		for _, msg := range req.Messages {
			if msg.Role == "user" && len(msg.Images) == 1 && bytes.Equal(msg.Images[0].Data, want) {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("clipboard image did not reach the provider")
	}
	// Stored beside the session: it survives reopening.
	reopened, err := env.store.Open(env.ag.Session.Meta.ID)
	if err != nil {
		t.Fatal(err)
	}
	ok := false
	for _, m := range reopened.Messages {
		for _, im := range m.Images {
			ok = ok || bytes.Equal(im.Data, want)
		}
	}
	if !ok {
		t.Fatal("image missing after reopening the session")
	}
}

func TestEmptyPasteTriesClipboardImage(t *testing.T) {
	var calls atomic.Int32
	want := clipPNG(t)
	env := clipEnv(t, func(context.Context) ([]byte, error) { calls.Add(1); return want, nil })
	_, cmd := env.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Paste: true})
	if cmd == nil {
		t.Fatal("empty paste returned no command")
	}
	env.drive(t, func() bool { return strings.Contains(env.a.input.Value(), "[Image 1]") }, cmd)
	if calls.Load() != 1 {
		t.Fatalf("reader calls = %d", calls.Load())
	}
}

func TestCtrlVWithoutImageFallsBackToText(t *testing.T) {
	env := clipEnv(t, func(context.Context) ([]byte, error) { return nil, errors.New("no image") })
	_, cmd := env.a.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	msg := cmd()
	_, _ = env.a.Update(msg) // must not panic and must add no marker
	if strings.Contains(env.a.input.Value(), "[Image") {
		t.Fatalf("marker added without an image: %q", env.a.input.Value())
	}
}

func TestCtrlVRefusedWhenModelTakesNoImages(t *testing.T) {
	var calls atomic.Int32
	env := clipEnv(t, func(context.Context) ([]byte, error) { calls.Add(1); return clipPNG(t), nil })
	prov := env.a.deps.Config.Providers["lmonster"]
	m := prov.Models["other"]
	m.RefusesImages = true
	prov.Models["other"] = m
	_, cmd := env.a.Update(tea.KeyMsg{Type: tea.KeyCtrlV})
	env.drive(t, func() bool {
		n := len(env.a.chat.items)
		return n > 0 && env.a.chat.items[n-1].kind == itemNote
	}, cmd)
	last := env.a.chat.items[len(env.a.chat.items)-1]
	if last.text != "this model does not accept images" {
		t.Fatalf("note = %q", last.text)
	}
	if env.a.input.Value() != "" {
		t.Fatalf("input = %q", env.a.input.Value())
	}
	typed := typeText(env.a, "hello")
	_, cmd = press(typed, "enter")
	env.drive(t, func() bool { return !env.a.running }, cmd)
	for _, req := range env.prov.requests() {
		for _, msg := range req.Messages {
			if len(msg.Images) > 0 {
				t.Fatal("an image reached the provider")
			}
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("reader calls = %d", calls.Load())
	}
}

func TestParsePNGf(t *testing.T) {
	got, err := parsePNGf([]byte("«data PNGf89504E47»\n"))
	if err != nil || !bytes.Equal(got, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("got %x, %v", got, err)
	}
	if _, err := parsePNGf([]byte("garbage")); err == nil {
		t.Fatal("garbage parsed")
	}
}

func countImages(env *agentsEnv, want []byte) int {
	n := 0
	for _, req := range env.prov.requests() {
		for _, msg := range req.Messages {
			for _, im := range msg.Images {
				if bytes.Equal(im.Data, want) {
					n++
				}
			}
		}
	}
	return n
}

// queueImage pastes the clipboard image into the composer of a running app
// and returns its bytes.
func queueImage(t *testing.T, env *agentsEnv) []byte {
	t.Helper()
	want := clipPNG(t)
	env.a.deps.ClipboardImage = func(context.Context) ([]byte, error) { return want, nil }
	env.a.running = true
	ctrlV(env, t)
	return want
}

func TestQueuedNextStepMessageKeepsImage(t *testing.T) {
	env := clipEnv(t, nil)
	want := queueImage(t, env)
	_, _ = env.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if env.a.input.Value() != "" || len(env.a.waiting.items) != 1 || len(env.a.waiting.items[0].images) != 1 {
		t.Fatalf("queue = %+v, input %q", env.a.waiting.items, env.a.input.Value())
	}
	if len(env.a.clipImages) != 0 {
		t.Fatal("clipImages went stale after queueing")
	}
	var got []provider.Message
	if err := env.a.waiting.deliver(context.Background(), nil, func(m provider.Message) error { got = append(got, m); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Images) != 1 || !bytes.Equal(got[0].Images[0].Data, want) {
		t.Fatalf("delivered %+v", got)
	}
}

func TestQueuedAfterTurnMessageKeepsImage(t *testing.T) {
	env := clipEnv(t, nil)
	want := queueImage(t, env)
	_, _ = env.a.Update(tea.KeyMsg{Type: tea.KeyCtrlQ})
	if len(env.a.waiting.items) != 1 || !env.a.waiting.items[0].after {
		t.Fatalf("queue = %+v", env.a.waiting.items)
	}
	env.a.running = false
	cmd := env.a.startQueued()
	env.drive(t, func() bool { return !env.a.running }, cmd)
	if n := countImages(env, want); n != 1 {
		t.Fatalf("image reached the provider %d times", n)
	}
}

func TestInterruptRestoreKeepsImageOnce(t *testing.T) {
	env := clipEnv(t, nil)
	want := queueImage(t, env)
	_, _ = env.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	env.a.restoreWaiting()
	if got := env.a.input.Value(); got != "[Image 1]" {
		t.Fatalf("input = %q", got)
	}
	if len(env.a.clipImages) != 1 || len(env.a.waiting.items) != 0 {
		t.Fatalf("clipImages %d, queue %d", len(env.a.clipImages), len(env.a.waiting.items))
	}
	env.a.running = false
	_, cmd := env.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	env.drive(t, func() bool { return !env.a.running }, cmd)
	if n := countImages(env, want); n != 1 {
		t.Fatalf("image reached the provider %d times", n)
	}
}

func TestInterruptRestoreRenumbersTwoImages(t *testing.T) {
	env := clipEnv(t, nil)
	queueImage(t, env)
	_, _ = env.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	env.a.deps.ClipboardImage = func(context.Context) ([]byte, error) { return clipPNG(t), nil }
	ctrlV(env, t)
	env.a.restoreWaiting()
	if got := env.a.input.Value(); got != "[Image 1]\n[Image 2]" || len(env.a.clipImages) != 2 {
		t.Fatalf("input %q, images %d", got, len(env.a.clipImages))
	}
}

func TestAtAgentRefusesClipboardImage(t *testing.T) {
	env := clipEnv(t, nil)
	env.a.deps.ClipboardImage = func(context.Context) ([]byte, error) { return clipPNG(t), nil }
	m := typeText(env.a, "@mason build ")
	_ = m
	ctrlV(env, t)
	_, _ = env.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	last := env.a.chat.items[len(env.a.chat.items)-1]
	if last.kind != itemNote || !strings.Contains(last.text, "can't carry clipboard images") {
		t.Fatalf("note = %+v", last)
	}
	if !strings.Contains(env.a.input.Value(), "[Image 1]") || len(env.a.clipImages) != 1 {
		t.Fatalf("draft not kept: %q", env.a.input.Value())
	}
	if len(env.a.subOrder) != 0 {
		t.Fatal("a sub-agent started")
	}
}

func TestWhitespacePasteWithoutImageIsKept(t *testing.T) {
	env := clipEnv(t, func(context.Context) ([]byte, error) { return nil, errors.New("no image") })
	_, cmd := env.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("  "), Paste: true})
	_, _ = env.a.Update(cmd())
	if got := env.a.input.Value(); got != "  " {
		t.Fatalf("input = %q", got)
	}
}

// queuePath pastes an image path into a running app's composer and queues it.
func queuePath(t *testing.T, env *agentsEnv, path string) {
	t.Helper()
	env.a.running = true
	_, _ = env.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(path), Paste: true})
	if env.a.input.Value() != "[Image 1]" {
		t.Fatalf("input = %q", env.a.input.Value())
	}
	_, _ = env.a.Update(tea.KeyMsg{Type: tea.KeyCtrlQ})
	if len(env.a.waiting.items) != 1 || len(env.a.waiting.items[0].images) != 0 ||
		!strings.Contains(env.a.waiting.items[0].text, "@"+path) {
		t.Fatalf("queued entry = %+v", env.a.waiting.items)
	}
	env.a.running = false
}

func TestQueuedPathImageIsRefusedByDenyRule(t *testing.T) {
	env := clipEnv(t, nil)
	path := filepath.Join(env.ag.Dir, "pic.png")
	if err := os.WriteFile(path, clipPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	queuePath(t, env, path)
	// The rule arrives after queueing (a pasted denied path never gets here).
	env.ag.Rules = manualRules(map[string]string{"read": "deny"})
	cmd := env.a.startQueued()
	env.drive(t, func() bool { return !env.a.running }, cmd)
	if n := countImages(env, clipPNG(t)); n != 0 {
		t.Fatalf("a denied image reached the provider %d times", n)
	}
}

func TestDeniedImagePathStaysPlainText(t *testing.T) {
	env := clipEnv(t, nil)
	env.ag.Rules = manualRules(map[string]string{"read": "deny"})
	path := filepath.Join(env.ag.Dir, "pic.png")
	if err := os.WriteFile(path, clipPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if env.a.insertImagePath(path) {
		t.Fatal("a denied path became an image marker")
	}
	// An allowed one still does.
	env.ag.Rules = manualRules(map[string]string{"read": "allow"})
	if !env.a.insertImagePath(path) {
		t.Fatal("an allowed image path was not recognised")
	}
}

func TestQueuedPathOutsideProjectAsksPermission(t *testing.T) {
	env := clipEnv(t, nil)
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(other, "pic.png")
	if err := os.WriteFile(path, clipPNG(t), 0o600); err != nil {
		t.Fatal(err)
	}
	queuePath(t, env, path)
	cmd := env.a.startQueued()
	env.drive(t, func() bool { return env.a.perm != nil }, cmd)
	if !strings.Contains(plain(env.a.View()), "external_directory") {
		t.Fatal("no external_directory prompt for a queued outside path")
	}
	env.a.perm.armed = true
	_, cmd = press(env.a, "n")
	env.drive(t, func() bool { return !env.a.running }, cmd)
	if n := countImages(env, clipPNG(t)); n != 0 {
		t.Fatalf("a refused image reached the provider %d times", n)
	}
}

func TestQueuedEditKeepsEntryImages(t *testing.T) {
	env := clipEnv(t, nil)
	want := queueImage(t, env)
	_, _ = env.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	env.a.manageQueue("edit 1 look at [Image 1] closely")
	items := env.a.waiting.items
	if len(items) != 1 || items[0].text != "look at [Image 1] closely" || len(items[0].images) != 1 ||
		!bytes.Equal(items[0].images[0].img.Data, want) {
		t.Fatalf("entry = %+v", items)
	}
	env.a.manageQueue("edit 1 no image now")
	if len(env.a.waiting.items[0].images) != 0 {
		t.Fatal("image kept without its marker")
	}
}

func TestQueuedEditMarkerCollisionKeepsBothImages(t *testing.T) {
	env := clipEnv(t, nil)
	first := queueImage(t, env)
	_, _ = env.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 5, 5))); err != nil {
		t.Fatal(err)
	}
	second := b.Bytes()
	env.a.deps.ClipboardImage = func(context.Context) ([]byte, error) { return second, nil }
	ctrlV(env, t) // composer now holds a new [Image 1]
	env.a.manageQueue("edit 1 [Image 1] versus [Image 1]")
	items := env.a.waiting.items
	if len(items) != 1 || len(items[0].images) != 2 {
		t.Fatalf("entry = %+v", items)
	}
	byMarker := map[string][]byte{}
	for _, c := range items[0].images {
		byMarker[c.marker] = c.img.Data
		if !strings.Contains(items[0].text, c.marker) {
			t.Fatalf("marker %s missing from %q", c.marker, items[0].text)
		}
	}
	if !bytes.Equal(byMarker["[Image 1]"], second) || !bytes.Equal(byMarker["[Image 2]"], first) {
		t.Fatalf("markers = %v", byMarker)
	}
}
