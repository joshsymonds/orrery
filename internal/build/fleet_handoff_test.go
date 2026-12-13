package build

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

type taskFleetRecorder struct {
	attempt fleet.AttemptFence
	sent    []fleet.Handoff
}

func (p *taskFleetRecorder) CurrentAttempt(context.Context, string) (fleet.AttemptFence, error) {
	return p.attempt, nil
}
func (p *taskFleetRecorder) Handoff(_ context.Context, h fleet.Handoff) error {
	p.sent = append(p.sent, h)
	return nil
}
func (*taskFleetRecorder) Raise(context.Context, fleet.Reason) error {
	return fleet.ErrRulingsUnavailable
}

func TestFleetR6_TaskHandoff(t *testing.T) {
	const answer = `{"status":"done","choice":"handoff","reason":"output advancing under congestion","nextCheckSeconds":45}`
	for _, scenario := range []string{"progress", "ended", "replaced"} {
		ended := scenario != "progress"
		fx, records := newRulingRecordFixture(t)
		port := &taskFleetRecorder{
			attempt: fleet.AttemptFence{
				GrantID:   excGrant,
				RequestID: "req",
				AttemptID: "attempt-7",
				LeaseID:   "lease",
				HolderID:  "holder",
				Machine:   &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "boot7"},
			},
		}
		fx.runner.fleet = port
		run := rulingRecordRun()
		run.Newest = "compiled package 34"
		run.Load.LoadPercent = 175
		run.Pulse = &hostexec.Pulse{SampledAt: excNow(), CPUMinuteUsec: 8000000, IOMinuteBytes: 12500}
		result := make(chan error, 1)
		go func() { result <- fx.runner.Exceptional(t.Context(), run) }()
		start := fx.awaitStart(result)
		wake := fx.awaitWake(result)
		if !slices.Contains(excSchemaChoices(t, start.Schema), "handoff") ||
			!strings.Contains(start.Prompt, "attempt-7") ||
			!strings.Contains(start.Prompt, "The work should always go to warden") ||
			!strings.Contains(start.Prompt, "Keeping prompts and context sizes small") {
			t.Fatalf("missing offer or evidence: %s", start.Prompt)
		}
		if faults := start.ReturnCheck(t.Context(), json.RawMessage(answer)); len(faults) != 0 {
			t.Fatal(faults)
		}
		noLook := json.RawMessage(strings.Replace(answer, "45", "0", 1))
		if len(start.ReturnCheck(t.Context(), noLook)) == 0 {
			t.Fatal("accepted handoff without recheck")
		}
		if scenario == "ended" {
			fx.runs.endGrant()
		} else if scenario == "replaced" {
			port.attempt.Machine.Incarnation = "boot8"
		}
		fx.steps.finish(excDone(answer))
		wake()
		if err := <-result; err != nil {
			t.Fatal(err)
		}
		// The step service delivers the same completed step again.
		if _, err := fx.excRule(run, excDone(answer)); err != nil {
			t.Fatal(err)
		}
		if len(records.rulings) != 1 || len(fx.excDecisions()) != 1 || len(fx.runs.stops) != 0 {
			t.Fatalf("duplicate or stop: %+v %+v", records.rulings, fx.calls.log)
		}
		record := records.rulings[0]
		if record.Choice != "handoff" || !strings.Contains(record.Reason, "output advancing") ||
			!strings.Contains(fx.excDecisions()[0].Text, record.Reason) {
			t.Fatalf("history %+v decisions %+v", record, fx.excDecisions())
		}
		if ended {
			if len(port.sent) != 0 || !record.NextLook.IsZero() ||
				!strings.Contains(record.Reason, "completion race") ||
				len(fx.runs.looks) != 0 {
				t.Fatalf("ended: %+v sent %+v", record, port.sent)
			}
		} else {
			if len(port.sent) != 1 || !slices.Equal(fx.runs.looks, []excLook{{excGrant, 45 * time.Second}}) ||
				!fx.runs.Running(excGrant) {
				t.Fatalf("delivery %+v looks %+v", port.sent, fx.runs.looks)
			}
			h := port.sent[0]
			if !reflect.DeepEqual(h.Process.Attempt, port.attempt) || h.RulingID == "" || h.Reason != record.Reason ||
				!h.NextLook.Equal(excNow().Add(45*time.Second)) ||
				h.NextLook != record.NextLook ||
				!strings.Contains(h.Process.Progress, "12500") ||
				!strings.Contains(h.Process.Progress, "175.0%") ||
				!strings.Contains(h.Process.Stall, "marked=false") {
				t.Fatalf("handoff %+v", h)
			}
			t.Logf(
				"task handoff %s grant=%s attempt=%s progress=%s stall=%s",
				h.RulingID,
				h.Process.Attempt.GrantID,
				h.Process.Attempt.AttemptID,
				h.Process.Progress,
				h.Process.Stall,
			)
		}
		t.Logf(
			"task %s after duplicate delivery: running=%t stops=%d handoffs=%d rechecks=%v history=%+v",
			scenario, fx.runs.Running(excGrant),
			len(fx.runs.stops),
			len(port.sent),
			fx.runs.looks,
			record,
		)
	}
}
