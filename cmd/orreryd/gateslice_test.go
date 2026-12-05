package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestGateSliceWeightIsNotSetByTheController checks that a controller's start sets no gate slice weight: the node on the
// controller's machine sets it at its own start, so orreryd runs no systemctl. A fake systemctl on PATH records each run,
// and the start is over once the session socket listens, so a run that was made before it would be recorded by then.
func TestGateSliceWeightIsNotSetByTheController(t *testing.T) {
	bin := t.TempDir()
	record := filepath.Join(t.TempDir(), "systemctl.log")
	script := "#!/bin/sh\necho \"$@\" >> '" + record + "'\n"
	if err := os.WriteFile(filepath.Join(bin, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatalf("write the fake systemctl: %v", err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	cutoverServe(t, t.TempDir())
	if _, err := os.Stat(record); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf(
			"systemctl ran as the controller started: stat %s = %v, want no run: the node sets the gate slice's weight",
			record,
			err,
		)
	}
}
