package exectest_test

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/joshsymonds/orrery/internal/exectest"
)

// TestStaleSocketRefusesADial: StaleSocket leaves a socket file, and a dial of it is refused.
func TestStaleSocketRefusesADial(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "stale.sock")
	exectest.StaleSocket(t, path)

	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if info.Mode().Type() != fs.ModeSocket {
		t.Fatalf("%s has mode %v; want a socket", path, info.Mode())
	}

	conn, err := net.Dial("unix", path)
	if err == nil {
		_ = conn.Close()
		t.Fatalf("dial %s connected; want it refused", path)
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Errorf("dial %s = %v; want ECONNREFUSED", path, err)
	}
}
