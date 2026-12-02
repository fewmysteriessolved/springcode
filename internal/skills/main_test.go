package skills

import (
	"os"
	"testing"

	"github.com/fewmysteriessolved/springcode/internal/testutil"
)

func TestMain(m *testing.M) {
	testutil.CheckTempDir()
	os.Exit(m.Run())
}
