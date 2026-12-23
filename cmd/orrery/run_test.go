package main

import (
	"bytes"
	"io"
	"os"
	"testing"
)

// runResult is what one `orrery` command line returned.
type runResult struct {
	code   int
	stderr string
}

// startOrrery runs `orrery args` on its own goroutine with stdin from /dev/null, its stdout written to stdout, and its
// stderr captured. The result arrives on the returned channel.
func startOrrery(t *testing.T, stdout io.Writer, args ...string) <-chan runResult {
	t.Helper()
	out := make(chan runResult, 1)
	go func() {
		stdin, err := os.Open(os.DevNull)
		if err != nil {
			out <- runResult{code: -1, stderr: err.Error()}
			return
		}
		var stderr bytes.Buffer
		code := run(args, stdin, stdout, &stderr, os.Getenv)
		_ = stdin.Close()
		out <- runResult{code: code, stderr: stderr.String()}
	}()
	return out
}

// awaitOrrery returns the result from ch. It has no deadline of its own: the run starts real processes and talks to a
// real socket at the machine's pace, and the test binary's timeout ends a run that never returns.
func awaitOrrery(t *testing.T, ch <-chan runResult) runResult {
	t.Helper()
	return <-ch
}
