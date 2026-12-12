package store

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/releasestep"
)

// buildCheckEpic is the epic the node check build test writes its checks to.
const buildCheckEpic = "orrery-1a2b3c4/epic-build"

// buildCheckTime returns the second offset seconds after the base the node check build test stamps its writes with.
func buildCheckTime(offset int64) time.Time {
	return time.Unix(1700000700+offset, 0)
}

// buildCheck returns a running check with id of buildCheckEpic at path gate-tests under revision rev-1.
func buildCheck(id string) NodeCheck {
	return NodeCheck{
		ID: id, Epic: buildCheckEpic, Path: "gate-tests", Revision: "rev-1",
		Argv: []string{"make", "check"}, Limit: 60,
	}
}

// TestNodeCheckBuildStored checks that a check ended with the build of the orreryd that ended it reads back with that
// build, from NodeCheck and from the checks of its epic, and that a check ended with none reads back with an empty build.
func TestNodeCheckBuildStored(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	const built, unbuilt, build = "check-built", "check-unbuilt", "0123456789abcdef0123456789abcdef01234567"
	for i, id := range []string{built, unbuilt} {
		if err := s.AddNodeCheck(ctx, buildCheck(id), buildCheckTime(int64(i))); err != nil {
			t.Fatalf("AddNodeCheck %s: %v", id, err)
		}
	}
	if err := s.EndNodeCheck(ctx, built, NodeCheckEnd{Build: build}, buildCheckTime(10)); err != nil {
		t.Fatalf("EndNodeCheck %s: %v", built, err)
	}
	if err := s.EndNodeCheck(ctx, unbuilt, NodeCheckEnd{Exit: 1}, buildCheckTime(11)); err != nil {
		t.Fatalf("EndNodeCheck %s: %v", unbuilt, err)
	}

	for _, want := range []struct{ id, build string }{{built, build}, {unbuilt, ""}} {
		got, err := s.NodeCheck(ctx, want.id)
		if err != nil {
			t.Fatalf("NodeCheck %s: %v", want.id, err)
		}
		if got.Build != want.build {
			t.Errorf("NodeCheck %s build = %q, want %q", want.id, got.Build, want.build)
		}
	}

	checks, err := s.NodeChecks(ctx, buildCheckEpic)
	if err != nil {
		t.Fatalf("NodeChecks: %v", err)
	}
	if len(checks) != 2 || checks[0].Build != build || checks[1].Build != "" {
		t.Errorf("NodeChecks builds = %+v, want %q then none", checks, build)
	}
}

// TestReleaseStepRunID checks that the first run of a release step's work is the id ReleaseStepWorkID gives, that its
// reruns have ids of their own, and that a running check under the id of a rerun makes ReleaseProofs give the step as
// running, after the first run's check has ended.
func TestReleaseStepRunID(t *testing.T) {
	t.Parallel()
	node := NodeRun{Path: "release", ID: "id-release-runs", Kind: releaseKind, State: NodeRunning, Attempt: 1}
	const position = 1
	first := ReleaseStepWorkID(node, nil, position)
	if got := ReleaseStepRunID(node, nil, position, 0); got != first {
		t.Errorf("ReleaseStepRunID at 0 = %s, want ReleaseStepWorkID %s", got, first)
	}
	second := ReleaseStepRunID(node, nil, position, 1)
	third := ReleaseStepRunID(node, nil, position, 2)
	if second != NodeWorkID(node.ID, 1, "release 1 rerun") || third != NodeWorkID(node.ID, 1, "release 1 rerun rerun") {
		t.Errorf("ReleaseStepRunID at 1 and 2 = %s and %s, want the ids of release 1 rerun and release 1 rerun rerun",
			second, third)
	}
	if second == third || second == first || third == first {
		t.Errorf("ReleaseStepRunID ids %s, %s and %s are not distinct", first, second, third)
	}

	flow := EpicFlow{
		Epic: ChangeRow{ReleaseSteps: []EpicReleaseStep{{
			Step: "push main", Target: "origin", Undo: "revert", Kind: releasestep.KindPushMain,
			Params: releasestep.Params{Branch: "main"},
		}}},
		Runs: []NodeRun{node},
		// The first run's check has ended, so the walk goes on to the rerun's id, whose check runs.
		Checks: []NodeCheck{{ID: first, State: NodeEnded}, {ID: second, State: NodeRunning}},
	}
	if got := ReleaseProofs(flow); len(got) != 1 || got[0].State != ReleaseRunning {
		t.Errorf("ReleaseProofs with the rerun's check running = %+v, want the step running", got)
	}
	flow.Checks[1].State = NodeEnded
	if got := ReleaseProofs(flow); len(got) != 1 || got[0].State != ReleaseWaiting {
		t.Errorf("ReleaseProofs with the rerun's check ended = %+v, want the step waiting", got)
	}
}
