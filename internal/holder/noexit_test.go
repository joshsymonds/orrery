package holder

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// TestNoExitRecordInterruptsGone has a holder end with no exit record in its directory. Gone.Wait returns a
// NoExitRecordError that names the directory and is not a host's loss.
func TestNoExitRecordInterruptsGone(t *testing.T) {
	t.Parallel()

	dir := goneHolder(t, spoolBytes(0, goneOutLen), "")
	if err := os.Remove(filepath.Join(dir, ExitName)); err != nil {
		t.Fatalf("remove the exit record: %v", err)
	}
	err := openGone(t, dir, 0).Wait()
	var noExit *NoExitRecordError
	if !errors.Is(err, ErrNoExitRecord) || !errors.As(err, &noExit) {
		t.Fatalf("Wait of a holder with no exit record = %v, want a NoExitRecordError matching ErrNoExitRecord", err)
	}
	record := filepath.Join(dir, ExitName)
	if noExit.Where != record || noExit.Host != "" {
		t.Fatalf("NoExitRecordError = %+v, want Where %q with no host", *noExit, record)
	}
}
