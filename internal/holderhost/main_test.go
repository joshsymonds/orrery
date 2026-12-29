package holderhost

import (
	"os"
	"testing"

	"github.com/joshsymonds/vada/internal/holdertest"
)

// TestMain builds cmd/vada and puts it first on PATH for sessions that run under vada holder (see holdertest.Main).
func TestMain(m *testing.M) {
	os.Exit(holdertest.Main(m))
}
