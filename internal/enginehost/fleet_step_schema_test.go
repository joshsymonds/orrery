package enginehost

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
)

// fleetSchemaSessions accepts the step loop's send-backs; the test supplies each corrected turn.
type fleetSchemaSessions struct{ *stepStartSessions }

func (fleetSchemaSessions) Continue(context.Context, string, StepPrompt) error { return nil }
func (fleetSchemaSessions) Release(context.Context, string) error              { return nil }

func TestFleetStepSchema_RealStartAndReturn(t *testing.T) {
	f := newGuidanceFixture(t)
	f.steps.sessions = fleetSchemaSessions{f.sessions}
	id := startGuidanceFleet(t, f, stepGitTestRepo(t), nil)
	run, ok := f.started(t, id).Observer.(*stepRun)
	if !ok {
		t.Fatal("expected a real step run")
	}
	t.Logf("real Steps.Start succeeded: %s", id)
	refusals := []struct{ name, value, check, detail string }{
		{"missing status", `{"choice":"wait","reason":"moving","nextLook":1}`, stepLoopSchemaName, "status"},
		{"zero look", `{"status":"done","choice":"wait","reason":"moving","nextLook":0}`,
			stepLoopReturnName, ErrFleetNextLook.Error()},
		{"negative look", `{"status":"done","choice":"wait","reason":"moving","nextLook":-1}`,
			stepLoopReturnName, ErrFleetNextLook.Error()},
	}
	for _, tc := range refusals {
		run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(tc.value)})
	}
	good := `{"status":"done","choice":"wait","reason":"moving","nextLook":1}`
	run.Return(session.TurnEnded{StructuredOutput: json.RawMessage(good)})
	<-run.ended
	row := f.row(t, id)
	for i, tc := range refusals {
		check := stepDoneCheck(t, stepDoneRoundChecks(row.Checks, i+1), tc.check)
		if check.OK || !strings.Contains(check.Detail, tc.detail) {
			t.Fatalf("%s: expected refusal mentioning %q, got %+v", tc.name, tc.detail, check)
		}
		t.Logf("%s refused by %s: %s", tc.name, check.Name, check.Detail)
	}
	want := FleetWardenReturn{Status: "done", Choice: FleetWait, Reason: "moving", NextLook: 1}
	if got, err := fleetReturnOf(row); err != nil || got != want {
		t.Fatalf("fleet return = %+v, %v; want %+v", got, err, want)
	}
	t.Logf("good return accepted: %s", row.Result)
}
