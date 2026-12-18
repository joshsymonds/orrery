package main

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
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
	if !isCommitID(commit) {
		commit = unknownCommit
	}
	if _, err := fmt.Fprintln(stdout, commit); err != nil {
		return fmt.Errorf("version: %w", err)
	}
	return nil
}

// isCommitID reports whether text is a full commit id: 40 or 64 lowercase hexadecimal digits and nothing else.
func isCommitID(text string) bool {
	if len(text) != 40 && len(text) != 64 {
		return false
	}
	return !strings.ContainsFunc(text, func(r rune) bool {
		return (r < '0' || r > '9') && (r < 'a' || r > 'f')
	})
}
