package node

import (
	"os"
	"testing"

	"github.com/joshsymonds/vada/internal/holdertest"
)

// TestMain builds Vada and puts it first on PATH, since a session runs under Vada's holder (see holdertest.Main).
func TestMain(m *testing.M) {
	os.Exit(holdertest.Main(m))
}
