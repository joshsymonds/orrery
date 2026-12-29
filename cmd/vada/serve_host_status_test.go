package main

import (
	"errors"
	"io"
	"strings"
	"testing"
)

// TestControllerRunsNodeServeStatusNoFlag gives serve the --host-status-cmd flag that serve took before. serve takes
// no such flag, since the controller's host status is its node's stored health, so the flag is a usage error that
// names it, and serve starts nothing.
func TestControllerRunsNodeServeStatusNoFlag(t *testing.T) {
	t.Parallel()
	err := runServe(t.Context(), globals{}, []string{
		"--listen", "127.0.0.1:0", "--allow-login", serveTestLogin, "--host-status-cmd", "/usr/bin/host-status",
	}, serveNoEnv, io.Discard)
	usage, ok := errors.AsType[usageError](err)
	if !ok {
		t.Fatalf("serve with --host-status-cmd: err = %v, want a usage error", err)
	}
	if !strings.Contains(usage.Error(), "host-status-cmd") {
		t.Errorf("usage error = %q, want it to name --host-status-cmd", usage.Error())
	}
}
