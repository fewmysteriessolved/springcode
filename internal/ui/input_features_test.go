package ui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fewmysteriessolved/springcode/internal/agent"
	"github.com/fewmysteriessolved/springcode/internal/permission"
	"github.com/fewmysteriessolved/springcode/internal/provider"
)

// userTexts is the content of every user message in one mock-server request.
func userTexts(t *testing.T, body []byte) []string {
	t.Helper()
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range req.Messages {
		if m.Role != "user" {
			continue
		}
		switch c := m.Content.(type) {
		case string:
			out = append(out, c)
		default:
			b, _ := json.Marshal(c)
			out = append(out, string(b))
		}
	}
	return out
}

func lines(tag string, n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "%s-line%d\n", tag, i)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

func pasteKey(a *app, text string) {
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true})
}

// --- long pastes ---

func TestLongPastesCollapseAndAreSentInFull(t *testing.T) {
	e := newSessEnv(t, 1)
	a := e.a
	p1, p2 := lines("first", 12), lines("second", 12)
	typeText(a, "head ")
	pasteKey(a, p1)
	typeText(a, " ")
	pasteKey(a, p2)
	typeText(a, " tail")
	want := "head [Pasted ~12 lines] [Pasted ~12 lines #2] tail"
	if got := a.input.Value(); got != want {
		t.Fatalf("input = %q, want %q", got, want)
	}
	// Edit around the markers: more text in front of them.
	a.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	typeText(a, "NEW ")
	if got := a.input.Value(); got != "NEW "+want {
		t.Fatalf("input after editing = %q", got)
	}
	_, cmd := press(a, "enter")
	e.d.start(cmd)
	e.d.until(t, func() bool { return !a.running && strings.Contains(plain(a.chat.View(120)), "reply 1") })
	full := "NEW head " + p1 + " " + p2 + " tail"
	reqs := e.mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	if got := userTexts(t, reqs[0]); len(got) != 1 || got[0] != full {
		t.Fatalf("the model got %q", got)
	}
	if h := contents(t, a.deps.Agent.Session); len(h) < 1 || h[0] != "user:"+full {
		t.Fatalf("session holds %q", h)
	}
	if a.input.Value() != "" || len(a.pastes) != 0 {
		t.Fatalf("composer not reset: %q %v", a.input.Value(), a.pastes)
	}
}

func TestShortPasteIsNotCollapsed(t *testing.T) {
	a := tidyApp(t)
	pasteKey(a, lines("s", 5))
	if got := a.input.Value(); strings.Contains(got, "[Pasted") || !strings.Contains(got, "s-line5") {
		t.Fatalf("input = %q", got)
	}
}

func TestQueuedMessageExpandsPastes(t *testing.T) {
	env := clipEnv(t, nil)
	a := env.a
	a.running = true
	p := lines("queued", 11)
	pasteKey(a, p)
	if !strings.HasPrefix(a.input.Value(), "[Pasted ~11 lines]") {
		t.Fatalf("input = %q", a.input.Value())
	}
	press(a, "enter")
	if len(a.waiting.items) != 1 || a.waiting.items[0].text != p {
		t.Fatalf("queue = %+v", a.waiting.items)
	}
}

// --- /editor ---

func stubEditor(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// runEditor does what Bubble Tea does with the /editor command: run the
// editor on the draft file, then feed its result message to the app.
func runEditor(t *testing.T, a *app) {
	t.Helper()
	cmd, done := a.prepareEdit()
	if cmd == nil {
		return
	}
	a.Update(done(cmd.Run()))
}

func TestEditorReplacesInputWithEditedText(t *testing.T) {
	ed := stubEditor(t, "ed", `{ printf 'EDITED: '; cat "$1"; } > "$1.new" && mv "$1.new" "$1"`)
	t.Setenv("VISUAL", ed)
	t.Setenv("EDITOR", "/nonexistent/should-not-run")
	a := tidyApp(t)
	pasteKey(a, lines("p", 10)) // a collapsed paste is expanded for the editor
	typeText(a, " end")
	runEditor(t, a)
	want := "EDITED: " + lines("p", 10) + " end"
	if got := a.input.Value(); got != want {
		t.Fatalf("input = %q, want %q", got, want)
	}
	if len(a.pastes) != 0 {
		t.Fatal("stale paste markers kept")
	}
}

func TestEditorFallsBackToEDITORAndEmptyDraft(t *testing.T) {
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", stubEditor(t, "ed", `printf 'typed in editor' > "$1"`))
	a := tidyApp(t)
	typeText(a, "/editor")
	runEditor(t, a) // the typed "/editor" itself is not the draft
	if got := a.input.Value(); got != "typed in editor" {
		t.Fatalf("input = %q", got)
	}
}

func TestEditorFailureRestoresDraft(t *testing.T) {
	t.Setenv("VISUAL", stubEditor(t, "ed", `printf 'half written' > "$1"; exit 3`))
	a := tidyApp(t)
	typeText(a, "my draft")
	runEditor(t, a)
	if got := a.input.Value(); got != "my draft" {
		t.Fatalf("input = %q, want the draft back", got)
	}
	var notes string
	for _, it := range a.chat.items {
		if it.kind == itemNote {
			notes += it.text
		}
	}
	if !strings.Contains(notes, "editor:") {
		t.Fatalf("no editor failure note: %q", notes)
	}
}

func TestEditorNeedsVisualOrEditor(t *testing.T) {
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	a := tidyApp(t)
	typeText(a, "keep me")
	if cmd := a.editDraft(); cmd != nil {
		t.Fatal("ran without an editor")
	}
	if a.input.Value() != "keep me" || !strings.Contains(plain(a.chat.View(80)), "set VISUAL or EDITOR") {
		t.Fatalf("input %q", a.input.Value())
	}
}

// --- !command ---

func TestUserShellCommand(t *testing.T) {
	e := newSessEnv(t, 1)
	a := e.a
	// The user's own command ignores permission rules, even a deny-all.
	a.deps.Agent.Rules = permission.NewRules(new(permission.Mode), permission.Set{Global: []permission.Rule{{Action: "*", Resource: "*", Effect: "deny"}}}, nil)
	if err := os.WriteFile(filepath.Join(e.root, "marker.txt"), []byte("SECRET-BODY-77\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	typeText(a, "!cat marker.txt")
	if !a.shellMode {
		t.Fatal("! on an empty input did not start shell mode")
	}
	_, cmd := press(a, "enter")
	e.d.start(cmd)
	e.d.until(t, func() bool { return !a.shellBusy && strings.Contains(e.notes(), "SECRET-BODY-77") })
	if !strings.Contains(e.notes(), "User shell: !cat marker.txt") {
		t.Fatalf("not shown as the user's command:\n%s", e.notes())
	}
	for _, it := range a.chat.items {
		if it.kind == itemTool {
			t.Fatalf("shown as a model tool call: %+v", it)
		}
	}
	if a.input.Value() != "" || a.shellMode {
		t.Fatalf("input %q shellMode %t", a.input.Value(), a.shellMode)
	}
	if len(e.mock.Requests()) != 0 {
		t.Fatal("running a shell command asked the model")
	}
	// It is in the session, so the next request carries it.
	e.say(t, "what was it?", "reply 1")
	reqs := e.mock.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d", len(reqs))
	}
	got := userTexts(t, reqs[0])
	if len(got) != 2 || got[0] != "User shell: !cat marker.txt\nSECRET-BODY-77\n" || got[1] != "what was it?" {
		t.Fatalf("the model got %q", got)
	}
	// And in the prompt history, reachable with up.
	if h := a.history.entries; len(h) != 2 || h[0] != "!cat marker.txt" || h[1] != "what was it?" {
		t.Fatalf("history = %q", h)
	}
	a.Update(tea.KeyMsg{Type: tea.KeyUp})
	a.Update(tea.KeyMsg{Type: tea.KeyUp})
	if got := a.input.Value(); got != "!cat marker.txt" {
		t.Fatalf("up twice gave %q", got)
	}
}

func TestBangInsideTextIsNotAShellCommand(t *testing.T) {
	a := tidyApp(t)
	typeText(a, "wow!")
	if a.shellMode {
		t.Fatal("! after text started shell mode")
	}
}

// --- messages queued while a turn runs ---

// lastUsers is the last user message of each request the fake provider got.
func lastUsers(env *agentsEnv) []string {
	var out []string
	for _, r := range env.prov.requests() {
		last := ""
		for _, m := range r.Messages {
			if m.Role == provider.User {
				last = m.Content
			}
		}
		out = append(out, last)
	}
	return out
}

func queueKey(env *agentsEnv, text string, k tea.KeyType) {
	env.a.input.SetValue(text)
	env.a.Update(tea.KeyMsg{Type: k})
}

func TestAfterTurnMessagesAreSentOneAtATimeInOrder(t *testing.T) {
	env := clipEnv(t, nil)
	a := env.a
	cmd := a.startTurn("first")
	queueKey(env, "one", tea.KeyCtrlQ)
	queueKey(env, "two", tea.KeyCtrlQ)
	if _, ok := a.runSlashArgs("/queue three"); !ok {
		t.Fatal("/queue not handled")
	}
	if v := a.waiting.view(); !strings.Contains(v, "1 after turn  one") || !strings.Contains(v, "2 after turn  two") || !strings.Contains(v, "3 after turn  three") {
		t.Fatalf("queue view:\n%s", v)
	}
	env.drive(t, func() bool {
		return len(env.prov.requests()) == 4 && !a.running && len(a.waiting.items) == 0
	}, cmd)
	got := lastUsers(env)
	if fmt.Sprint(got) != "[first one two three]" {
		t.Fatalf("last user message per request = %q", got)
	}
	// One at a time: request 2 holds "one" but neither "two" nor "three".
	if body := reqText(env); strings.Count(body, "two") < 1 {
		t.Fatalf("two never sent: %s", body)
	}
	r2 := env.prov.requests()[1]
	for _, m := range r2.Messages {
		if m.Content == "two" || m.Content == "three" {
			t.Fatalf("request 2 already holds %q", m.Content)
		}
	}
}

func TestQueuedEditAndRemove(t *testing.T) {
	env := clipEnv(t, nil)
	a := env.a
	a.running = true
	for _, s := range []string{"one", "two", "three"} {
		if !a.enqueue(s, true) {
			t.Fatal("not queued")
		}
	}
	texts := func() string {
		var out []string
		for _, m := range a.waiting.items {
			out = append(out, m.text)
		}
		return strings.Join(out, ",")
	}
	if _, ok := a.runSlashArgs("/queued edit 2 second, edited"); !ok || texts() != "one,second, edited,three" {
		t.Fatalf("after edit: %s", texts())
	}
	if _, ok := a.runSlashArgs("/queued remove 1"); !ok || texts() != "second, edited,three" {
		t.Fatalf("after remove: %s", texts())
	}
	for _, bad := range []string{"/queued remove 9", "/queued edit 1", "/queued remove x", "/queued"} {
		a.runSlashArgs(bad)
		if texts() != "second, edited,three" {
			t.Fatalf("%q changed the queue: %s", bad, texts())
		}
	}
	if !strings.Contains(plain(a.chat.View(120)), "/queued edit NUMBER TEXT") {
		t.Fatal("no usage note for a bad /queued")
	}
	a.running = false
	cmd := a.startQueued()
	env.drive(t, func() bool { return len(env.prov.requests()) == 2 && !a.running && len(a.waiting.items) == 0 }, cmd)
	if got := lastUsers(env); fmt.Sprint(got) != "[second, edited three]" {
		t.Fatalf("sent %q", got)
	}
}

func TestInterruptPutsWaitingMessagesBackOnce(t *testing.T) {
	env := clipEnv(t, nil)
	a := env.a
	a.running = true
	a.cancel = func() {}
	queueKey(env, "next step msg", tea.KeyEnter)
	queueKey(env, "later msg", tea.KeyCtrlQ)
	a.input.SetValue("draft")
	if len(a.waiting.items) != 2 {
		t.Fatalf("queue = %+v", a.waiting.items)
	}
	a.cancelTurn()
	want := "next step msg\nlater msg\ndraft"
	if got := a.input.Value(); got != want || len(a.waiting.items) != 0 {
		t.Fatalf("input %q, queue %d", got, len(a.waiting.items))
	}
	// The turn then reports it was interrupted: nothing is restored twice.
	a.Update(agentMsg{ev: agent.TurnDoneEvent{Interrupted: true}})
	if got := a.input.Value(); got != want {
		t.Fatalf("input after the turn ended = %q", got)
	}
	if a.running || len(env.prov.requests()) != 0 {
		t.Fatalf("running %t, requests %d: the waiting messages were sent", a.running, len(env.prov.requests()))
	}
}

// --- @ picker ---

func gitRepo(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git unavailable: %v %s", err, out)
	}
}

func TestAtPickerGitignoreFrecencyAgentsOnlyAtStart(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	env := clipEnv(t, nil)
	a, dir := env.a, env.ag.Dir
	gitRepo(t, dir)
	for _, name := range []string{".gitignore", "old.txt", "mid.txt", "new.txt", "ignored.txt", "muse"} {
		path := filepath.Join(dir, name)
		body := "x\n"
		if name == ".gitignore" {
			body = "ignored.txt\n"
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	names := func() []string {
		defs, open := a.atMatches()
		if !open {
			t.Fatal("picker closed")
		}
		var out []string
		for _, d := range defs {
			label := d.Name
			if d.Description != "" {
				label += "(agent)"
			}
			out = append(out, label)
		}
		return out
	}
	// Files the user mentioned come first, by frecency: old.txt twice, then
	// new.txt once; the rest keep their order (not the modification time).
	cfg := filepath.Join(t.TempDir(), "spring.json")
	a.frec = loadFrecency(cfg)
	a.useFile("old.txt")
	a.useFile("old.txt")
	a.useFile("new.txt")
	a.useFile("ignored.txt")
	a.useFile("no-such-file.txt")
	a.useFile(".")
	a.mentionFiles = nil
	typeText(a, "@")
	got := names()
	if len(got) != 3+5 || strings.Join(got[:5], " ") != "mason(agent) muse(agent) slow(agent) old.txt new.txt" {
		t.Fatalf("at the start: %v", got)
	}
	if v := plain(a.atView()); strings.Contains(v, "ignored.txt") {
		t.Fatalf("picker shows an ignored file:\n%s", v)
	}
	// An agent and a file called muse: the agent comes first in the picker...
	typeText(a, "mus")
	if got := names(); fmt.Sprint(got) != "[muse(agent) muse]" {
		t.Fatalf("filtered: %v", got)
	}
	// ...and sending "@muse ..." runs the agent, not the main model.
	typeText(a, "e fix it")
	_, cmd := press(a, "enter")
	if len(env.runs) != 0 {
		t.Fatal("the main model was involved")
	}
	env.drive(t, func() bool { s := subRow(a, "muse"); return s != nil && s.state == agent.StateDone }, cmd, a.waitSub())
	// Later in the input, agents are not listed, only files.
	a.input.Reset()
	a.mentionFiles = nil
	typeText(a, "see @")
	for _, n := range names() {
		if strings.Contains(n, "(agent)") {
			t.Fatalf("agent listed after the start: %v", names())
		}
	}
	if got := names(); len(got) != 5 || got[0] != "old.txt" || got[1] != "new.txt" {
		t.Fatalf("mid-input: %v", got)
	}
}

// --- images ---

func TestLargeClipboardImageIsScaledAndSurvivesReopen(t *testing.T) {
	var b bytes.Buffer
	big := image.NewRGBA(image.Rect(0, 0, 3000, 100))
	draw.Draw(big, big.Bounds(), &image.Uniform{color.RGBA{200, 30, 30, 255}}, image.Point{}, draw.Src)
	if err := png.Encode(&b, big); err != nil {
		t.Fatal(err)
	}
	env := clipEnv(t, func(context.Context) ([]byte, error) { return b.Bytes(), nil })
	ctrlV(env, t)
	_, cmd := env.a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	env.drive(t, func() bool { return !env.a.running }, cmd)
	var seen []provider.Image
	for _, r := range env.prov.requests() {
		for _, m := range r.Messages {
			seen = append(seen, m.Images...)
		}
	}
	if len(seen) == 0 {
		t.Fatal("no image reached the provider")
	}
	for _, im := range seen {
		if im.Width != 2000 || im.Height != 66 {
			t.Fatalf("sent %dx%d, want 2000x66", im.Width, im.Height)
		}
	}
	sess, err := env.store.Open(env.ag.Session.Metadata().ID)
	if err != nil {
		t.Fatal(err)
	}
	var stored int
	for _, m := range sess.View() {
		for _, im := range m.Images {
			stored++
			cfg, _, err := image.DecodeConfig(bytes.NewReader(im.Data))
			if err != nil || cfg.Width != 2000 {
				t.Fatalf("stored image: %v %v", cfg, err)
			}
		}
	}
	if stored != 1 {
		t.Fatalf("reopened session has %d images", stored)
	}
}

func TestFrecencyScoreAndRestart(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "sub", "spring.json")
	dir := t.TempDir()
	day := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	f := loadFrecency(cfg)
	for i := 0; i < 3; i++ {
		if err := f.use(filepath.Join(dir, "often.go"), day.Add(-2*24*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.use(filepath.Join(dir, "fresh.go"), day); err != nil {
		t.Fatal(err)
	}
	// often: 3/(1+2) = 1, fresh: 1/(1+0) = 1; one more use of fresh wins.
	if err := f.use(filepath.Join(dir, "fresh.go"), day); err != nil {
		t.Fatal(err)
	}
	g := loadFrecency(cfg) // after a restart
	if s := g.score(filepath.Join(dir, "often.go"), day); s < 0.99 || s > 1.01 {
		t.Fatalf("score = %v, want 1", s)
	}
	names := []string{"a.go", "often.go", "b.go", "fresh.go"}
	if got := g.rank(dir, names, day); fmt.Sprint(got) != "[fresh.go often.go a.go b.go]" {
		t.Fatalf("rank = %v", got)
	}
	info, err := os.Stat(filepath.Join(filepath.Dir(cfg), "frecency.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("file %v %v", info, err)
	}
}

func TestFrecencyCorruptFileIgnoredAndCapped(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "spring.json")
	path := filepath.Join(filepath.Dir(cfg), "frecency.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := loadFrecency(cfg)
	if len(f.data) != 0 || fmt.Sprint(f.rank("/p", []string{"b", "a"}, time.Now())) != "[b a]" {
		t.Fatal("corrupt file not ignored")
	}
	now := time.Now()
	for i := 0; i < maxFrecency+5; i++ {
		f.data[fmt.Sprintf("/p/%d", i)] = frecencyEntry{fmt.Sprintf("/p/%d", i), 1, now.Add(time.Duration(i) * time.Second).UnixMilli()}
	}
	if err := f.use("/p/new", now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if len(f.data) != maxFrecency || len(loadFrecency(cfg).data) != maxFrecency {
		t.Fatalf("kept %d", len(f.data))
	}
	if _, ok := f.data["/p/0"]; ok {
		t.Fatal("oldest entry kept")
	}
}

func TestSubmittedMentionsAreRecorded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	env := clipEnv(t, nil)
	a := env.a
	a.frec = loadFrecency(filepath.Join(t.TempDir(), "spring.json"))
	for _, n := range []string{"idle.txt", "mid.txt", "queued.txt"} {
		if err := os.WriteFile(filepath.Join(env.ag.Dir, n), []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a.input.SetValue("look at @idle.txt")
	_, cmd := press(a, "enter")
	env.drive(t, func() bool { return !a.running }, cmd)
	a.running = true
	a.input.SetValue("and @mid.txt")
	press(a, "enter") // next step
	a.input.SetValue("then @queued.txt")
	a.Update(tea.KeyMsg{Type: tea.KeyCtrlQ})
	a.running = false
	for _, n := range []string{"idle.txt", "mid.txt", "queued.txt"} {
		if a.frec.data[filepath.Join(env.ag.Dir, n)].Frequency != 1 {
			t.Fatalf("%s not recorded: %+v", n, a.frec.data)
		}
	}
	// Picking a file in the picker counts too.
	a.mentionFiles = nil
	a.input.Reset()
	typeText(a, "x @idle")
	press(a, "tab")
	if got := a.frec.data[filepath.Join(env.ag.Dir, "idle.txt")].Frequency; got != 2 {
		t.Fatalf("pick not recorded: %d", got)
	}
}

// --- !command cancel, timeout, cap ---

func runUserShell(t *testing.T, e *sessEnv, command string) {
	t.Helper()
	typeText(e.a, "!"+command)
	_, cmd := press(e.a, "enter")
	e.d.start(cmd)
}

func TestUserShellCancelWithEsc(t *testing.T) {
	e := newSessEnv(t, 1)
	a := e.a
	runUserShell(t, e, "sleep 30")
	if !a.shellBusy {
		t.Fatal("not busy")
	}
	start := time.Now()
	press(a, "esc")
	e.d.until(t, func() bool { return !a.shellBusy && strings.Contains(e.notes(), "[cancelled]") })
	if time.Since(start) > 5*time.Second {
		t.Fatal("cancel was slow")
	}
	// The composer is usable again.
	typeText(a, "hello")
	if a.input.Value() != "hello" {
		t.Fatalf("input %q", a.input.Value())
	}
}

func TestUserShellTimeout(t *testing.T) {
	e := newSessEnv(t, 1)
	e.a.shellLimit = 200 * time.Millisecond
	runUserShell(t, e, "sleep 30")
	e.d.until(t, func() bool { return !e.a.shellBusy && strings.Contains(e.notes(), "timed out") })
}

func TestUserShellOutputCapped(t *testing.T) {
	e := newSessEnv(t, 1)
	runUserShell(t, e, "yes line | head -n 200000")
	e.d.until(t, func() bool { return !e.a.shellBusy && strings.Contains(e.notes(), "User shell") })
	if n := len(e.notes()); n > 120_000 {
		t.Fatalf("note is %d bytes, uncapped", n)
	}
}

func TestSteeredMessageJoinsTheTurnsStep(t *testing.T) {
	env := clipEnv(t, nil)
	a := env.a
	a.waiting.items = []*pendingMessage{{text: "steer"}}
	cmd := a.startTurn("first")
	env.drive(t, func() bool { return !a.running }, cmd)
	sess := env.ag.Session
	if got := sess.Step(); got != 1 {
		t.Fatalf("steps after a steered turn = %d, want 1 (one undo restores all)", got)
	}
	found := false
	for _, m := range sess.View() {
		if m.Content == "steer" {
			found = true
		}
	}
	if !found {
		t.Fatal("steering message was not delivered")
	}
}

func TestAtPickerFilesLoadInTheBackground(t *testing.T) {
	env := clipEnv(t, nil)
	a := env.a
	if err := os.WriteFile(filepath.Join(env.ag.Dir, "alpha.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	hasAlpha := func() bool {
		defs, _ := a.atMatches()
		for _, d := range defs {
			if d.Name == "alpha.txt" {
				return true
			}
		}
		return false
	}
	a.mentionFiles = nil
	a.input.Reset()
	a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("@")})
	if a.mentionFiles != nil || !a.mentionBusy {
		t.Fatalf("the key press should only start a scan (files %v, busy %t)", a.mentionFiles, a.mentionBusy)
	}
	if hasAlpha() {
		t.Fatal("picker was filled synchronously")
	}
	if a.loadMentionFiles() != nil {
		t.Fatal("a second scan started")
	}
	a.mentionBusy = false
	cmd := a.loadMentionFiles()
	msg, ok := cmd().(mentionFilesMsg)
	if !ok {
		t.Fatal("the scan did not yield a mentionFilesMsg")
	}
	a.Update(msg)
	if !hasAlpha() {
		t.Fatalf("picker did not fill: %v", a.mentionFiles)
	}
	// A scan that started before the input was sent is ignored.
	a.mentionFiles, a.mentionBusy = nil, false
	stale := msg
	a.mentionGen++
	a.Update(stale)
	if a.mentionFiles != nil {
		t.Fatal("a stale scan was applied")
	}
}
