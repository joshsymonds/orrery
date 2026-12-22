package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/store"
)

// A commit whose capture already failed is handed back without a gate. No gate check is stored in its place, and any
// other answer runs the gate.
func TestUnchangedHandoffRunsNoGate(t *testing.T) {
	t.Parallel()
	const receipt = "10c861ad0a7c366ea593b185de5b75e6"
	for name, tc := range map[string]struct {
		receipt string
		err     error
		gates   int
	}{
		"failed before": {receipt: receipt},
		"no failure":    {gates: 1},
		"unreadable":    {err: errors.New("store closed"), gates: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, base := stepDoneRepo(t)
			commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "retained"})
			pools := &fakeGatePools{}
			gate := stepDoneScript(t, "exit 0")
			var asked []string
			f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
				stepDoneWriting(dir, base, []string{gate}, time.Minute, pools)(cfg)
				cfg.unjudged, cfg.role, cfg.task = true, "implementer", "T1"
				cfg.returnCheck = func(context.Context, json.RawMessage) []string { return nil }
				cfg.unchanged = func(_ context.Context, _, task, step, commit string) (string, error) {
					asked = append(asked, task+" "+step+" "+commit)
					return tc.receipt, tc.err
				}
			})
			_, done := f.start(t)
			f.run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(`{"status":"DONE"}`)})
			waitRunEnd(t, done)
			row := f.row(t)
			if row.End != stepLoopEndDone || row.CheckedHead() != commit || len(pools.requested()) != tc.gates {
				t.Fatalf("end %q, gates %d, checks %+v", row.End, len(pools.requested()), row.Checks)
			}
			if len(asked) != 1 || asked[0] != "T1 "+stepLoopID+" "+commit {
				t.Errorf("asked about %q", asked)
			}
			names := " " + strings.Join(stepDoneNames(row.Checks), " ") + " "
			if tc.gates == 1 {
				if !strings.Contains(names, " gate ") || strings.Contains(names, " unchanged ") {
					t.Errorf("checks %s, want the gate alone", names)
				}
				return
			}
			check := stepDoneCheck(t, row.Checks, stepLoopUnchangedName)
			if strings.Contains(names, " gate ") || check.Revision != commit ||
				!strings.Contains(check.Detail, receipt) {
				t.Errorf("checks %s, want no gate credit and the receipt: %+v", names, check)
			}
		})
	}
}

// A restart after the return is stored keeps the settled handoff. It has no reviewed gate to restore.
func TestUnchangedHandoffSurvivesRestart(t *testing.T) {
	t.Parallel()
	dir, base := stepDoneRepo(t)
	commit := stepGitTestCommit(t, dir, map[string]string{stepDoneOwned: "retained"})
	pools := &fakeGatePools{}
	f := newStepDoneFixture(t, func(cfg *stepRunConfig) {
		stepDoneWriting(dir, base, nil, time.Minute, pools)(cfg)
		cfg.unjudged, cfg.role, cfg.gateSource = true, "implementer", taskGateSource+"{}"
	})
	row := f.commit(t,
		store.StepReturn{ID: stepLoopID, Result: `{"status":"DONE"}`, Checks: []store.StepCheck{
			{Round: 1, Name: stepLoopReturnName, OK: true},
			{Round: 1, Name: stepGitHeadName, OK: true, Revision: commit},
			{Round: 1, Name: stepLoopUnchangedName, OK: true, Revision: commit},
		}},
		store.StepLoop{ID: stepLoopID, Round: 1},
	)
	f.resumeFrom(stepRestore{Row: row, Turn: store.StepTurnEnd{Seq: 4, Returned: true}, Found: true})
	_, done := f.start(t)
	waitRunEnd(t, done)
	if row := f.row(t); row.End != stepLoopEndDone || len(pools.requested()) != 0 {
		t.Fatalf("end %q (%s), gates %d", row.End, row.Reason, len(pools.requested()))
	}
}
