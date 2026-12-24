package integration_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The repository has a working installation, but the controller runs each
// mandatory check in a new worktree. Provision the retained Candidate there
// and retry the failed check without replacing the Candidate or its Review.
func TestDeliveryCheckSetup(t *testing.T) {
	p := newDeliveryProject(t)
	stepReadoptWrite(t, filepath.Join(p.repo, ".gitignore"), "deps/\n")
	stepReadoptWrite(t, filepath.Join(p.repo, "check"), fmt.Sprintf(`#!%s
test -f deps/revision || { echo 'missing dependencies'; exit 127; }
test "$(cat deps/revision)" = "$(git rev-parse HEAD)" || exit 2
test "$(./list)" = '[]'
`, p.shell))
	p.git(t, "add", ".gitignore", "check")
	p.git(t, "commit", "-qm", "Check with ignored dependencies")
	p.base = p.git(t, "rev-parse", "HEAD")
	deps := filepath.Join(p.repo, "deps")
	stepReadoptWrite(t, filepath.Join(deps, "revision"), p.base)
	daemon := p.startOrreryd(t, true)
	defer func() { wantExit(t, daemon.stop(t), 0) }()
	revision := p.repair(t)
	p.accept(t)
	e := p.next(t, "Engineer", "mandatory check failed")
	s := p.until(t, func(s *v1.Design) bool { return s.Reviews[0].Conclusion != 0 })
	id := s.Candidates[0].Checks[0]
	if got := observed(t, s, id); got.GetExitCode() != 127 {
		t.Fatal(got)
	}
	p.git(t, "config", "--local", "orrery.checkSetup", "mkdir deps && git rev-parse HEAD > deps/revision")
	p.control(t, "rebind", "environment", fields{"activate": "host"})
	e.act(t, "repeat", "retryCheck", id)
	s = p.until(t, func(s *v1.Design) bool { return s.Candidates[0].Checks[0] != id })
	retry := observed(t, s, s.Candidates[0].Checks[0])
	if retry.ExitCode == nil || *retry.ExitCode != 0 || retry.Revision != revision {
		t.Fatalf("check in fresh worktree after setup: %v", retry)
	}
	if len(retry.Evidence.Observations) != 1 {
		t.Fatal("missing setup evidence", retry)
	}
	setup := observed(t, s, retry.Evidence.Observations[0])
	if setup.ExitCode == nil || *setup.ExitCode != 0 || setup.Revision != revision || setup.Actor != "controller" {
		t.Fatal(setup)
	}
	if len(s.Reviews) != 1 || observed(t, s, id).GetExitCode() != 127 || checkStarts(s) != 2 {
		t.Fatal("lost Review or check history")
	}
	if b, err := os.ReadFile(filepath.Join(deps, "revision")); err != nil || strings.TrimSpace(string(b)) != p.base {
		t.Fatal("setup touched the source checkout")
	}
	p.next(t, "Shipper", "accepted")
}
