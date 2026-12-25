package integration_test

import (
	"os"
	"path/filepath"
	"testing"
)

// An old checkout hook cannot implicitly run a suite in a new workspace.
func TestDeliveryCheckSetup(t *testing.T) {
	p := boundedProject(t)
	marker := filepath.Join(p.root, "unexpected-setup")
	p.git(t, "config", "--local", "orrery.checkSetup", "touch "+marker)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	peers := wave(t, p, p.repair(t))
	for _, r := range peers {
		r.finish(t, "done", "source checked")
	}
	p.next(t, "Reviewer", "decision").finish(t, "accepted", "No blockers")
	s := p.fulfill(t, p.ship(t))
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("implicit setup ran")
	}
	for _, i := range s.Invocations {
		if i.Role == "Reviewer" && i.EnvironmentVersion != "" {
			t.Fatal("prepared static reviewer", i.Id)
		}
	}
}
