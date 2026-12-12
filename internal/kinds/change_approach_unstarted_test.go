package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

// TestChangeApproachUnstartedBuildWaitsForDependencies checks that the build of a task with no build, whose change of
// approach stored a planner version only, waits for its depends_on and starts none of its units until they integrate,
// as a task that was never changed does.
func TestChangeApproachUnstartedBuildWaitsForDependencies(t *testing.T) {
	t.Parallel()
	changed := store.ChangeTask{
		Seq: 2, Status: taskOpen, DependsOn: []int64{1},
		Versions: []store.TaskVersion{{Version: 2, Source: store.SourcePlanner, State: store.VersionApplied}},
	}
	cases := []decideCase{
		{
			"dependency still pending holds the changed build, which starts no unit",
			rollingNode(2),
			rollingRows([]store.ChangeTask{{Seq: 1, Status: taskOpen}, changed}, nil),
			Action{Kind: ActNone},
		},
		{
			"dependency integrated lets the changed build run under its new version",
			rollingNode(2),
			rollingRows(
				[]store.ChangeTask{{Seq: 1, Status: taskDone, Batch: rollingBatch}, changed},
				[]store.NodeRun{rollingPassedBatch(rollingComposed)},
			),
			Action{Kind: ActRun},
		},
	}
	checkDecisions(t, Build{}, cases)
}
