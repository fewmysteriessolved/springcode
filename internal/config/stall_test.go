package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func loadStall(t *testing.T, body string) (StallCheck, []string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	writeFile(t, filepath.Join(dir, "springcode.jsonc"), body)
	cfg, s, err := LoadAll(LoadOptions{OpencodeGlobal: filepath.Join(dir, "none.json"), SpringGlobal: filepath.Join(dir, "springcode.jsonc"), ProjectDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Stall, s.TUINotes
}

func TestStallDefaultsOff(t *testing.T) {
	st, notes := loadStall(t, `{}`)
	if st.Enabled || st.Model != "" || st.MaxRetries != 1 || len(notes) != 0 {
		t.Fatalf("got %+v %v", st, notes)
	}
}

func TestStallValues(t *testing.T) {
	st, notes := loadStall(t, `{"stall_check": {"enabled": true, "model": "lms/small", "max_retries": 3}}`)
	if !st.Enabled || st.Model != "lms/small" || st.MaxRetries != 3 || len(notes) != 0 {
		t.Fatalf("got %+v %v", st, notes)
	}
	st, _ = loadStall(t, `{"stall_check": {"enabled": true, "max_retries": 0}}`)
	if !st.Enabled || st.MaxRetries != 0 {
		t.Fatalf("got %+v", st)
	}
}

func TestStallBadValuesFallBackWithNote(t *testing.T) {
	for body, want := range map[string]StallCheck{
		`{"stall_check": "on"}`:                                  {MaxRetries: 1},
		`{"stall_check": {"enabled": "yes"}}`:                    {MaxRetries: 1},
		`{"stall_check": {"enabled": true, "model": 4}}`:         {Enabled: true, MaxRetries: 1},
		`{"stall_check": {"enabled": true, "model": "nope"}}`:    {Enabled: true, MaxRetries: 1},
		`{"stall_check": {"enabled": true, "max_retries": 4}}`:   {Enabled: true, MaxRetries: 1},
		`{"stall_check": {"enabled": true, "max_retries": -1}}`:  {Enabled: true, MaxRetries: 1},
		`{"stall_check": {"enabled": true, "max_retries": 1.5}}`: {Enabled: true, MaxRetries: 1},
		`{"stall_check": {"enabled": true, "max_retries": "2"}}`: {Enabled: true, MaxRetries: 1},
	} {
		st, notes := loadStall(t, body)
		if st != want {
			t.Errorf("%s: got %+v, want %+v", body, st, want)
		}
		if len(notes) != 1 || !strings.Contains(notes[0], "stall_check") {
			t.Errorf("%s: notes %v", body, notes)
		}
	}
}
