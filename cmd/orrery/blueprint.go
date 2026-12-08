package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/blueprint/outline"
)

// blueprintCheckForm is the form `orrery blueprint` takes, for the usage error of a wrong argument list.
const blueprintCheckForm = "check FILE"

// blueprintCommand runs `orrery blueprint check FILE`. It reads the outline in FILE and parses it with
// outline.Parse. A valid outline exits 0 and prints nothing. An invalid one names each fault on stderr, as
// FILE:LINE: REASON, and exits 1. A wrong argument list is a usage error. The command opens no socket and no store.
func blueprintCommand(args []string, stderr io.Writer) error {
	if len(args) != 2 || args[0] != "check" {
		return usagef("blueprint: want %s", blueprintCheckForm)
	}
	file := args[1]
	data, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		return fmt.Errorf("blueprint check: %w", err)
	}
	if _, err := outline.Parse(string(data)); err != nil {
		var faults outline.ParseError
		if !errors.As(err, &faults) {
			return fmt.Errorf("blueprint check: %w", err)
		}
		for _, f := range faults {
			if _, err := fmt.Fprintf(stderr, "%s:%d: %s\n", file, f.Line, f.Reason); err != nil {
				return fmt.Errorf("blueprint check: %w", err)
			}
		}
		return statusError{code: exitFailure}
	}
	return nil
}
