package releasestep

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readyWriter is a command's stdout that closes ready once the command has written ready.
type readyWriter struct {
	ready chan struct{}
	seen  strings.Builder
}

// Write records data and closes ready the first time the output holds ready.
func (w *readyWriter) Write(data []byte) (int, error) {
	before := strings.Contains(w.seen.String(), "ready")
	w.seen.Write(data)
	if !before && strings.Contains(w.seen.String(), "ready") {
		close(w.ready)
	}
	return len(data), nil
}

// TestMachineRunGivesACommandItsSIGTERMTrap: a command that traps SIGTERM is sent SIGTERM when the step's context ends,
// not killed at once, so its trap runs and records that it did.
func TestMachineRunGivesACommandItsSIGTERMTrap(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	trapped := filepath.Join(dir, "trapped")
	// The child waits on a background sleep that its trap kills, so the trap is what ends it; the sleep is a hang
	// guard no passing run reaches.
	script := `trap 'echo trapped > "$1"; kill $!; exit 0' TERM; sleep 600 & echo ready; wait`
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stdout := &readyWriter{ready: make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- osMachine{}.Run(ctx, dir, []string{"sh", "-c", script, "sh", trapped}, stdout, io.Discard)
	}()
	<-stdout.ready
	cancel()
	// The trap exits 0, so Run's own result says nothing here; the file the trap wrote does.
	<-done
	got, readErr := os.ReadFile(trapped)
	if readErr != nil || strings.TrimSpace(string(got)) != "trapped" {
		t.Errorf("the command's SIGTERM trap wrote %q (%v), want trapped: it was killed before its trap ran", got,
			readErr)
	}
}
