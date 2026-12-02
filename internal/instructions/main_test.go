package instructions

import (
	"fmt"
	"os"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

// The tests never see the user's own files.
func TestMain(m *testing.M) {
	testutil.CheckTempDir()
	home, err := os.MkdirTemp("", "springcode-instructions")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Setenv("HOME", home)
	os.Setenv("XDG_DATA_HOME", home)
	os.Setenv("OPENCODE_CONFIG", home+"/opencode.jsonc")
	os.Setenv("SPRINGCODE_CONFIG", home+"/springcode.jsonc")
	code := m.Run()
	os.RemoveAll(home)
	os.Exit(code)
}
