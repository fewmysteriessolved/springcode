package lsp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type rig struct {
	t     *testing.T
	root  string
	log   string
	m     *Manager
	mu    sync.Mutex
	notes []string
}

func fakeCfg(log, mode string, exts ...string) ServerConfig {
	if len(exts) == 0 {
		exts = []string{".go"}
	}
	return ServerConfig{
		Name: "fake", Command: []string{os.Args[0]}, Extensions: exts,
		Env:  map[string]string{"FAKE_LSP": "1", "FAKE_LSP_MODE": mode, "FAKE_LSP_LOG": log},
		Init: map[string]any{"hint": "x"},
	}
}

func newRig(t *testing.T, mode string, mods ...func(*ServerConfig)) *rig {
	t.Helper()
	r := &rig{t: t, root: t.TempDir()}
	r.log = filepath.Join(t.TempDir(), "server.log")
	cfg := fakeCfg(r.log, mode)
	for _, f := range mods {
		f(&cfg)
	}
	r.m = NewManager(r.root, []ServerConfig{cfg}, func(n string) {
		r.mu.Lock()
		r.notes = append(r.notes, n)
		r.mu.Unlock()
	})
	t.Cleanup(r.m.Stop)
	return r
}

func (r *rig) edit(name, text string) string {
	r.t.Helper()
	p := filepath.Join(r.root, name)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		r.t.Fatal(err)
	}
	return r.m.Hook(context.Background(), p, name)
}

func (r *rig) logText() string {
	b, _ := os.ReadFile(r.log)
	return string(b)
}

func TestHandshake(t *testing.T) {
	r := newRig(t, "")
	r.edit("a.go", "package a\n")
	time.Sleep(100 * time.Millisecond)
	log := r.logText()
	for _, want := range []string{"initialize", "initialized", "textDocument/didOpen", "root file://" + r.root, `init {"hint":"x"}`} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
	if n := strings.Count(log, "response"); n != 2 {
		t.Errorf("server requests answered: %d, want 2\n%s", n, log)
	}
}

func TestNewErrorIsReported(t *testing.T) {
	r := newRig(t, "")
	if got := r.edit("a.go", "package a\n"); got != "" {
		t.Fatalf("clean file: %q", got)
	}
	got := r.edit("a.go", "package a\nvar x = ERROR undefined\n")
	want := "LSP errors in a.go:\n2:9 problem:undefined"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if !strings.Contains(r.logText(), "textDocument/didChange") {
		t.Errorf("second edit should be a didChange:\n%s", r.logText())
	}
}

func TestSameErrorNotReportedTwiceAndFixedNotReported(t *testing.T) {
	r := newRig(t, "")
	if got := r.edit("a.go", "ERROR one\n"); !strings.Contains(got, "problem:one") {
		t.Fatalf("first: %q", got)
	}
	if got := r.edit("a.go", "// comment\nERROR one\n"); got != "" {
		t.Fatalf("same error again (line moved): %q", got)
	}
	if got := r.edit("a.go", "fixed\n"); got != "" {
		t.Fatalf("fixed: %q", got)
	}
	if got := r.edit("a.go", "ERROR one\n"); !strings.Contains(got, "problem:one") {
		t.Fatalf("error came back after a fix, should be reported again: %q", got)
	}
	got := r.edit("a.go", "ERROR one\nERROR two\n")
	if strings.Contains(got, "one") || !strings.Contains(got, "problem:two") {
		t.Fatalf("only the new error: %q", got)
	}
}

func TestWarningsIgnored(t *testing.T) {
	r := newRig(t, "")
	if got := r.edit("a.go", "WARN careful\n"); got != "" {
		t.Fatalf("warning reported: %q", got)
	}
}

// Ten errors and a line saying how many more there were.
func TestTruncatedToTen(t *testing.T) {
	r := newRig(t, "")
	var b strings.Builder
	for i := 0; i < 14; i++ {
		b.WriteString("ERROR e")
		b.WriteString(strings.Repeat("x", i+1))
		b.WriteString("\n")
	}
	got := r.edit("a.go", b.String())
	lines := strings.Split(got, "\n")
	if len(lines) != 12 || lines[0] != "LSP errors in a.go:" || lines[11] != "+4 more errors" {
		t.Fatalf("got %d lines:\n%s", len(lines), got)
	}
}

func TestSettlesAfterEarlyEmptyPublish(t *testing.T) {
	r := newRig(t, "early")
	got := r.edit("a.go", "ERROR late\n")
	if !strings.Contains(got, "problem:late") {
		t.Fatalf("the settle wait should see the second publish: %q", got)
	}
}

func TestSilentServerLeavesResultAlone(t *testing.T) {
	r := newRig(t, "silent")
	if got := r.edit("warm.go", "ERROR w\n"); !strings.Contains(got, "problem:w") {
		t.Fatalf("warm-up: %q", got)
	}
	start := time.Now()
	if got := r.edit("quiet.go", "ERROR x\n"); got != "" {
		t.Fatalf("got %q", got)
	}
	if d := time.Since(start); d > 3500*time.Millisecond {
		t.Fatalf("blocked for %v", d)
	}
	if len(r.m.Status()) != 1 || r.m.Status()[0].State != "running" {
		t.Fatalf("a quiet server is not broken: %+v", r.m.Status())
	}
}

func TestCrashMarksBrokenWithOneNote(t *testing.T) {
	r := newRig(t, "crash")
	if got := r.edit("a.go", "ERROR x\n"); got != "" {
		t.Fatalf("got %q", got)
	}
	if got := r.edit("a.go", "ERROR y\n"); got != "" {
		t.Fatalf("got %q", got)
	}
	if st := r.m.Status()[0].State; st != "broken" {
		t.Fatalf("state %q", st)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.notes) != 1 || !strings.Contains(r.notes[0], "fake") {
		t.Fatalf("notes %q", r.notes)
	}
}

func TestOtherExtensionNeverStartsServer(t *testing.T) {
	r := newRig(t, "")
	if got := r.edit("notes.txt", "ERROR x\n"); got != "" {
		t.Fatalf("got %q", got)
	}
	if _, err := os.Stat(r.log); err == nil {
		t.Fatal("a server was started for a .txt file")
	}
	if st := r.m.Status()[0].State; st != "idle" {
		t.Fatalf("state %q", st)
	}
}

func TestNilAndEmptyManagerStartNothing(t *testing.T) {
	var m *Manager
	if got := m.Hook(context.Background(), "/x/a.go", "a.go"); got != "" {
		t.Fatal(got)
	}
	m.Stop()
	if m.Status() != nil {
		t.Fatal("status of nil manager")
	}
	e := NewManager(t.TempDir(), nil, nil)
	if got := e.Hook(context.Background(), "/x/a.go", "a.go"); got != "" {
		t.Fatal(got)
	}
	e.Stop()
}

func TestNotFoundServer(t *testing.T) {
	r := newRig(t, "", func(c *ServerConfig) { c.Command = []string{"definitely-not-a-language-server"} })
	if st := r.m.Status()[0].State; st != "not found" {
		t.Fatalf("state %q", st)
	}
	if got := r.edit("a.go", "ERROR x\n"); got != "" {
		t.Fatalf("got %q", got)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.notes) != 0 {
		t.Fatalf("notes %q", r.notes)
	}
}

func TestGoplsFoundOnPath(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	m := NewManager(t.TempDir(), []ServerConfig{{Name: "gopls", Command: []string{"gopls"}, Extensions: []string{".go"}}}, nil)
	t.Cleanup(m.Stop)
	if st := m.Status()[0].State; st != "not found" {
		t.Fatalf("empty PATH: %q", st)
	}
	if err := os.WriteFile(filepath.Join(bin, "gopls"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if st := m.Status()[0].State; st != "idle" {
		t.Fatalf("gopls on PATH: %q", st)
	}
}

func TestStopShutsDownAndLeavesNoProcess(t *testing.T) {
	r := newRig(t, "")
	r.edit("a.go", "package a\n")
	var pid int
	for _, l := range strings.Split(r.logText(), "\n") {
		if strings.HasPrefix(l, "pid ") {
			pid = atoi(strings.TrimPrefix(l, "pid "))
		}
	}
	if pid == 0 {
		t.Fatal("no pid logged")
	}
	r.m.Stop()
	log := r.logText()
	if !strings.Contains(log, "shutdown") || !strings.Contains(log, "exit") {
		t.Fatalf("log:\n%s", log)
	}
	deadline := time.Now().Add(3 * time.Second)
	for syscall.Kill(pid, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatalf("process %d still alive", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := r.m.Status()[0].State; st != "idle" {
		t.Fatalf("after stop: %q", st)
	}
	if got := r.edit("a.go", "ERROR x\n"); got != "" {
		t.Fatalf("a stopped manager reported %q", got)
	}
}

func TestStopKillsServerThatIgnoresShutdown(t *testing.T) {
	r := newRig(t, "silent", func(c *ServerConfig) { c.Env["FAKE_LSP_MODE"] = "deaf" })
	r.edit("a.go", "x\n")
	start := time.Now()
	r.m.Stop()
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Fatalf("stop took %v, want one 2 s budget", d)
	}
}

func TestConcurrentUse(t *testing.T) {
	r := newRig(t, "")
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := string(rune('a'+i)) + ".go"
			for j := 0; j < 3; j++ {
				p := filepath.Join(r.root, name)
				_ = os.WriteFile(p, []byte("ERROR e"+strings.Repeat("z", j)+"\n"), 0o644)
				r.m.Hook(context.Background(), p, name)
				r.m.Status()
			}
		}(i)
	}
	wg.Wait()
}

func atoi(s string) int {
	n := 0
	for _, c := range strings.TrimSpace(s) {
		n = n*10 + int(c-'0')
	}
	return n
}

func TestEmojiBeforeErrorCountsRunes(t *testing.T) {
	r := newRig(t, "")
	got := r.edit("a.go", "😀 ERROR boom\n")
	if got != "LSP errors in a.go:\n1:3 problem:boom" {
		t.Fatalf("got %q", got)
	}
}

func TestStaleVersionPublishIgnored(t *testing.T) {
	r := newRig(t, "stale")
	r.edit("a.go", "ERROR a\n")
	got := r.edit("a.go", "ERROR a\nERROR b\n")
	if got != "LSP errors in a.go:\n2:1 problem:b" {
		t.Fatalf("got %q", got)
	}
}

func TestServerThatStopsReadingDoesNotBlock(t *testing.T) {
	r := newRig(t, "stuck")
	big := strings.Repeat("x := 1\n", 200_000) // far past any pipe buffer
	start := time.Now()
	if got := r.edit("big.go", big); got != "" {
		t.Fatalf("got %q", got[:min(len(got), 100)])
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("edit blocked for %v", d)
	}
	if st := r.m.Status()[0].State; st != "broken" {
		t.Fatalf("state %q", st)
	}
	r.mu.Lock()
	n := len(r.notes)
	r.mu.Unlock()
	if n != 1 {
		t.Fatalf("notes %d", n)
	}
	stop := time.Now()
	r.m.Stop()
	if d := time.Since(stop); d > time.Second {
		t.Fatalf("quit delayed by %v", d)
	}
}
