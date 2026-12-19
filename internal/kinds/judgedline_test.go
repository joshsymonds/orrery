package kinds

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestNotYetGreenNamesTheJudgesReason(t *testing.T) {
	t.Parallel()
	rows := Rows{
		Epic: integrateEpic(), Checks: gatesPassed(),
		Evidence: []store.EvidenceRun{judgedFailing(workID("capture R1")), greenCapture("capture R2", true)},
	}
	lines := requirementLines(
		checkedMerge().Run,
		rows,
		map[string]store.EvidenceRun{"R1": rows.Evidence[0], "R2": rows.Evidence[1]},
	)
	if lines[0] != "R1 not yet green: its capture exited 0 and was judged fails: the output shows TestX failing" {
		t.Fatal(lines)
	}
}
