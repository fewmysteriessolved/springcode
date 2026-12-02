package config

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

// The tests never see the user's own files.
func TestMain(m *testing.M) {
	testutil.CheckTempDir()
	home, err := os.MkdirTemp("", "springcode-config")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	os.Setenv("OPENCODE_CONFIG", filepath.Join(home, "opencode.jsonc"))
	os.Setenv("SPRINGCODE_CONFIG", filepath.Join(home, "springcode.jsonc"))
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
