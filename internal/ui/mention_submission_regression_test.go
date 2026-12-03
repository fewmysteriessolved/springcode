package ui

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/project"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

func TestMentionImageSubmissionRegression(t *testing.T) {
	env := newAgentsApp(t, nil)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env.ag.Dir = dir
	env.ag.Project = project.Find(dir)
	env.a.deps.Run = nil
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.png"), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	const prompt = "describe @sample.png"
	m := typeText(env.a, prompt)
	m, _ = press(m, "tab")
	_, cmd := press(m, "enter")
	env.drive(t, func() bool { return !env.a.running }, cmd)
	for _, req := range env.prov.requests() {
		for _, msg := range req.Messages {
			if msg.Role == "user" && strings.Contains(msg.Content, prompt) && len(msg.Images) == 1 {
				im := msg.Images[0]
				if im.MIME == "image/png" && bytes.Equal(im.Data, data.Bytes()) {
					return
				}
			}
		}
	}
	t.Fatal("submitted prompt did not deliver its PNG on the user message")
}

func TestMentionSpaceSubmissionRegression(t *testing.T) {
	env := newAgentsApp(t, nil)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env.ag.Dir = dir
	env.ag.Project = project.Find(dir)
	env.a.deps.Run = nil
	const body = "space-path-content-3a847"
	if err := os.WriteFile(filepath.Join(env.ag.Dir, "meeting notes.txt"), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	m := typeText(env.a, "summarize @meet")
	m, _ = press(m, "tab")
	if got := env.a.input.Value(); !strings.Contains(got, "notes.txt") {
		t.Fatalf("Tab did not complete the filename: %q", got)
	}
	_, cmd := press(m, "enter")
	env.drive(t, func() bool { return !env.a.running }, cmd)
	for _, req := range env.prov.requests() {
		for _, msg := range req.Messages {
			if msg.Role == "user" && strings.Contains(msg.Content, body) {
				return
			}
		}
	}
	t.Fatal("submitted completion did not deliver the spaced file's contents to the provider")
}

// reqText is every message content the fake provider received.
func reqText(env *agentsEnv) string {
	var b strings.Builder
	for _, req := range env.prov.requests() {
		for _, msg := range req.Messages {
			b.WriteString(msg.Content + "\n")
		}
	}
	return b.String()
}

func queueMention(t *testing.T, after bool, deny bool) (*agentsEnv, string) {
	t.Helper()
	env := clipEnv(t, nil)
	if deny {
		env.ag.Rules = permission.NewRules(new(permission.Mode), permission.Set{Global: []permission.Rule{{Action: "read", Resource: "*", Effect: "deny"}}}, nil)
	}
	if err := os.WriteFile(filepath.Join(env.ag.Dir, "note.txt"), []byte("queued-note-body-31\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env.a.running = true
	if !env.a.enqueue("look at @note.txt", after) {
		t.Fatal("not queued")
	}
	env.a.running = false
	return env, env.ag.Dir
}

func TestNextStepQueuedMentionResolved(t *testing.T) {
	env, _ := queueMention(t, false, false)
	cmd := env.a.startTurn("first")
	env.drive(t, func() bool { return !env.a.running }, cmd)
	if got := reqText(env); !strings.Contains(got, "queued-note-body-31") {
		t.Fatalf("next-step @note.txt not delivered: %s", got)
	}
}

func TestAfterTurnQueuedMentionResolved(t *testing.T) {
	env, _ := queueMention(t, true, false)
	cmd := env.a.startQueued()
	env.drive(t, func() bool { return !env.a.running }, cmd)
	if got := reqText(env); !strings.Contains(got, "queued-note-body-31") {
		t.Fatalf("after-turn @note.txt not delivered: %s", got)
	}
}

func TestNextStepQueuedMentionDenied(t *testing.T) {
	env, _ := queueMention(t, false, true)
	cmd := env.a.startTurn("first")
	env.drive(t, func() bool { return !env.a.running }, cmd)
	got := reqText(env)
	if strings.Contains(got, "queued-note-body-31") {
		t.Fatalf("denied content leaked: %s", got)
	}
	if !strings.Contains(got, "look at @note.txt") {
		t.Fatalf("message text lost: %s", got)
	}
	// The denial note shows as the read's result in the chat, as when idle.
	var note bool
	for _, it := range env.a.chat.items {
		if it.kind == itemTool && it.name == "read" && strings.Contains(it.output, "denied by config") {
			note = true
		}
	}
	if !note {
		t.Fatal("no denial note for the mid-turn read in the chat")
	}
}

func TestInterruptDuringMidTurnMentionPromptRestoresMessage(t *testing.T) {
	env, dir := queueMention(t, false, false)
	rules := permission.NewRules(new(permission.Mode), permission.Set{Global: []permission.Rule{{Action: "read", Resource: "*", Effect: "ask"}}}, nil)
	rules.Mode().SetManual(true)
	env.ag.Rules = rules
	_ = dir
	cmd := env.a.startTurn("first")
	env.a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ca")}) // typing: the prompt comes unarmed
	env.drive(t, func() bool { return env.a.perm != nil }, cmd)
	_, cmd = press(env.a, "esc")
	env.drive(t, func() bool { return !env.a.running }, cmd)
	if got := env.a.input.Value(); strings.Count(got, "look at @note.txt") != 1 {
		t.Fatalf("input = %q, want the message back exactly once", got)
	}
	if len(env.a.waiting.items) != 0 {
		t.Fatalf("queue still holds %d", len(env.a.waiting.items))
	}
	for _, m := range env.ag.Session.View() {
		if strings.Contains(m.Content, "look at @note.txt") {
			t.Fatalf("interrupted message reached the history: %q", m.Content)
		}
	}
}

// A resolve that finishes without error after the turn was cancelled (an
// interrupt answers a pending prompt "no") must not deliver: the message
// goes back to the queue, with the ones behind it.
func TestDeliverCancelledAfterResolveRequeues(t *testing.T) {
	var q messageQueue
	q.items = []*pendingMessage{{text: "one @a"}, {text: "two"}}
	ctx, cancel := context.WithCancel(context.Background())
	resolve := func(_ context.Context, text string, _ []provider.Image) (provider.Message, error) {
		cancel()
		return userMessage(text + "\n\nuser denied permission"), nil
	}
	var got []provider.Message
	err := q.deliver(ctx, resolve, func(m provider.Message) error { got = append(got, m); return nil })
	if err == nil || len(got) != 0 {
		t.Fatalf("err = %v, delivered %d", err, len(got))
	}
	if len(q.items) != 2 || q.items[0].text != "one @a" || q.items[1].text != "two" {
		t.Fatalf("queue = %+v", q.items)
	}
}
