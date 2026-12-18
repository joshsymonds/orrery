package main

import (
	"fmt"
	"io"
	"log/slog"

	"github.com/joshsymonds/orrery/internal/buildinfo"
)

// unknownCommit is what `orrery version` prints when the installed build records no usable commit.
const unknownCommit = "unknown"

// versionCommand runs `orrery version`, which prints the full commit the installed orrery was built from, as nodeBuild
// reads it from the build marker beside the executable, and never contacts the controller or reads the working
// directory. A marker that is missing, unreadable or not one full SHA-1 or SHA-256 commit id prints unknown. Any
// argument is a usage error.
func versionCommand(args []string, stdout io.Writer) error {
	if len(args) > 0 {
		return usagef("version takes no arguments, got %q", args[0])
	}
	commit := nodeBuild(slog.New(slog.DiscardHandler))
	if !buildinfo.IsCommit(commit) {
		commit = unknownCommit
	}
	if _, err := fmt.Fprintln(stdout, commit); err != nil {
		return fmt.Errorf("version: %w", err)
	}
	return nil
}
