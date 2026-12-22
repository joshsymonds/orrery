package store

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
)

func TestFailedCandidateRequiresTheSameMeasurement(t *testing.T) {
	t.Parallel()
	second := evidence.Item{Capture: []string{"make", "second"}}
	later := evidence.Item{Capture: []string{"make", "later"}, AfterRelease: true}
	task := ChangeTask{
		Seq: 1, Generation: 1, Evidence: evidence.Item{Capture: ordinaryCapture(), Limit: 60},
		AdditionalEvidence: []evidence.Item{second, later},
	}
	at := func(id string, pos int64, alter func(*NodeCheck)) NodeCheck {
		item := task.ordinaryItem(evidence.PhaseGreen, pos)
		check := NodeCheck{
			ID: id, Path: OrdinaryReceiptPath(1, 1, evidence.PhaseGreen, pos), Revision: ordinaryCandidate,
			Argv: item.Capture, Limit: item.Limit, State: NodeEnded, Exit: 1,
		}
		if alter != nil {
			alter(&check)
		}
		return check
	}
	passed := func(c *NodeCheck) { c.Exit = 0 }
	for name, tc := range map[string]struct {
		checks []NodeCheck
		want   string
		pos    int64
	}{
		"no receipt":      {},
		"failed":          {checks: []NodeCheck{at("red", 0, nil)}, want: "red"},
		"timed out":       {checks: []NodeCheck{at("slow", 0, func(c *NodeCheck) { c.Exit, c.TimedOut = 0, true })}, want: "slow"},
		"second proof":    {checks: []NodeCheck{at("pass", 0, passed), at("red", 1, nil)}, want: "red", pos: 1},
		"later pass":      {checks: []NodeCheck{at("red", 0, nil), at("pass", 0, passed)}},
		"later failure":   {checks: []NodeCheck{at("pass", 0, passed), at("red", 0, nil)}, want: "red"},
		"another commit":  {checks: []NodeCheck{at("red", 0, func(c *NodeCheck) { c.Revision = buildBase })}},
		"another command": {checks: []NodeCheck{at("red", 0, func(c *NodeCheck) { c.Argv = []string{"make"} })}},
		"another limit":   {checks: []NodeCheck{at("red", 0, func(c *NodeCheck) { c.Limit++ })}},
		"before reopening": {checks: []NodeCheck{at("red", 0, func(c *NodeCheck) {
			c.Path = OrdinaryReceiptPath(1, 0, evidence.PhaseGreen, 0)
		})}},
		"did not run":    {checks: []NodeCheck{at("lost", 0, func(c *NodeCheck) { c.NotRun = LostAtRestart })}},
		"environment":    {checks: []NodeCheck{at("env", 0, func(c *NodeCheck) { c.Exit = EnvironmentExit })}},
		"stopped":        {checks: []NodeCheck{at("stop", 0, func(c *NodeCheck) { c.Stopped = "cancelled" })}},
		"still running":  {checks: []NodeCheck{at("run", 0, func(c *NodeCheck) { c.State = NodeRunning })}},
		"due after ship": {checks: []NodeCheck{at("later", 2, nil)}},
	} {
		check, pos, failed := FailedCandidate(tc.checks, task, ordinaryCandidate)
		if check.ID != tc.want || pos != tc.pos || failed != (tc.want != "") {
			t.Errorf("%s: got %q at %d (%t), want %q at %d", name, check.ID, pos, failed, tc.want, tc.pos)
		}
	}
	if _, _, failed := FailedCandidate([]NodeCheck{at("red", 0, nil)}, task, ""); failed {
		t.Error("found a failure without a commit")
	}
}
