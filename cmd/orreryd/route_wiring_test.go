package main

import (
	"fmt"
	"os"
	"testing"

	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/tmuxtest"
)

// Every test server starts with -f /dev/null so the user's tmux config never applies.
const (
	noConfig = "/dev/null"
	// testCommand keeps each test pane alive until its server is killed.
	testCommand = "sleep 300"
)

// startServer returns a private tmux server named for role, killed at cleanup, and a client for it.
func startServer(t *testing.T, role string) (tmuxctl.Server, *tmuxctl.Client) {
	t.Helper()
	server := tmuxctl.Server{Name: fmt.Sprintf("orrery-route-wiring-%s-%d", role, os.Getpid())}
	client, err := tmuxctl.New(server)
	if err != nil {
		t.Fatalf("New(%+v): %v", server, err)
	}
	t.Cleanup(func() {
		if err := tmuxtest.Stop(t, server); err != nil {
			t.Errorf("kill-server: %v", err)
		}
	})
	return server, client
}
