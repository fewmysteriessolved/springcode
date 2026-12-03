package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textarea"
)

func TestPromptHistoryRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "spring.json")
	a := app{history: loadPromptHistory(path)}
	for i := 0; i < 50; i++ {
		a.rememberPrompt(fmt.Sprint(i))
	}
	a.rememberPrompt("!pwd")
	h := loadPromptHistory(path)
	if len(h.entries) != 50 || h.entries[0] != "1" || h.entries[49] != "!pwd" {
		t.Fatalf("unexpected saved history: %q", h.entries)
	}
	info, err := os.Stat(h.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("history permissions: %v", info.Mode())
	}
	input := textarea.New()
	input.SetValue("first\nlast")
	if h.navigate(&input, true) {
		t.Fatal("entered history from last line")
	}
	input.CursorUp()
	if !h.navigate(&input, true) || input.Value() != "!pwd" {
		t.Fatal("did not recall last command")
	}
	if !h.navigate(&input, false) || input.Value() != "first\nlast" {
		t.Fatal("lost draft")
	}
}

func TestHistoryEntryIsCappedAndFileOwnerOnly(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "spring.json")
	a := app{history: loadPromptHistory(cfg)}
	big := strings.Repeat("é", 1<<20) // 2 MiB of multi-byte text
	a.rememberPrompt(big)
	a.rememberPrompt("!" + big)
	for _, e := range a.history.entries {
		if len(e) > maxHistoryEntry+32 || !utf8.ValidString(e) || !strings.HasSuffix(e, "[truncated]") {
			t.Fatalf("entry of %d bytes kept", len(e))
		}
	}
	st, err := os.Stat(a.history.path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Size() > 3*(maxHistoryEntry+32) || st.Mode().Perm() != 0o600 {
		t.Fatalf("history file: %d bytes, mode %v", st.Size(), st.Mode().Perm())
	}
}
