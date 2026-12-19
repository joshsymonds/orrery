package suite

import (
	"slices"
	"testing"

	fleetpb "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
)

func TestRemoteCaseRegistration(t *testing.T) {
	t.Parallel()
	sc := remoteCase()
	if sc.Name != remoteName || sc.Smoke || !sc.Sad || !slices.Equal(sc.Groups, []string{"fleet"}) ||
		!slices.Equal(sc.Required, remoteRequired()) {
		t.Fatalf("unexpected registration %s %v %v", sc.Name, sc.Groups, sc.Required)
	}
	if sc.Setup == nil || sc.Actor == nil || sc.Verdict == nil || sc.Cleanup == nil {
		t.Fatal("incomplete scenario")
	}
}

// remoteTrace is one run in which the product did what is wanted.
func remoteTrace() []journeys.Event {
	fleet := func(id, name, phase string) journeys.Event {
		return journeys.Event{
			ID: id, Source: partitionSource, Kind: journeys.Recovery, Name: name, Phase: phase, Host: remoteWorker,
		}
	}
	peer := func(id, name, role, attempt, outcome, data string) journeys.Event {
		return journeys.Event{
			ID: id, Source: "peer", Kind: journeys.Tool, Name: name, Phase: "end", Role: role, Attempt: attempt,
			Outcome: outcome, Data: []byte(data),
		}
	}
	observed := func(id, name, data string) journeys.Event {
		return journeys.Event{ID: id, Source: "observer", Kind: journeys.Command, Name: name, Phase: "end",
			Data: []byte(data)}
	}
	submit := peer("submit", remoteSubmit, remoteStepRole, "process-step", "ok", "c1")
	submit.Host = remoteOrigin
	attempt := peer("attempt", remoteAttempt, remoteStepRole, "process-step",
		fleetpb.FleetOutcome_FLEET_OUTCOME_SUCCEEDED.String(), "attempt-1")
	attempt.Cause, attempt.Host = "wait", remoteWorker
	return []journeys.Event{
		fleet("cut-start", remoteCut, "start"),
		fleet("cut-end", remoteCut, "end"),
		firstReplyRow(remoteDirector, remoteDesignTitle, remoteProposal),
		submit,
		peer("board", remoteBoard, remoteWardenRole, "process-warden", string(grants.WaitCapacity), "c1"),
		observed("away", remoteAway, ""),
		fleet("mend-start", remoteMend, "start"),
		fleet("mend-end", remoteMend, "end"),
		peer("wait", remoteWait, remoteStepRole, "process-step", remoteDone, "c1"),
		attempt,
		observed("effects", remoteEffects, remoteWorker+"\n"),
	}
}

func remoteEdited(edits ...fleetEdit) []journeys.Event {
	events := remoteTrace()
	for _, edit := range edits {
		events = edit(events)
	}
	return events
}

func TestRemoteVerdictAccepts(t *testing.T) {
	t.Parallel()
	for name, events := range map[string][]journeys.Event{
		"complete": remoteEdited(),
		// The observer and the Warden read independently while worker-a is away.
		"effects read before the board": remoteEdited(fleetMove("away", "board", false)),
	} {
		if err := journeys.Verify(remoteRequired(), remoteChecks(events)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRemoteVerdictRejects(t *testing.T) {
	t.Parallel()
	host := func(h string) func(*journeys.Event) { return func(e *journeys.Event) { e.Host = h } }
	attempt := func(a string) func(*journeys.Event) { return func(e *journeys.Event) { e.Attempt = a } }
	data := func(d string) func(*journeys.Event) { return func(e *journeys.Event) { e.Data = []byte(d) } }
	outcome := func(o string) func(*journeys.Event) { return func(e *journeys.Event) { e.Outcome = o } }
	cause := func(c string) func(*journeys.Event) { return func(e *journeys.Event) { e.Cause = c } }
	for _, tc := range []struct {
		name, fails string
		edits       []fleetEdit
	}{
		{"prompt instead of design title", metadataCheck, []fleetEdit{func(events []journeys.Event) []journeys.Event {
			for i, event := range events {
				if event.Name == metadataCheck {
					events[i] = firstReplyRow(remoteDirector, director.Prompt, remoteProposal)
				}
			}
			return events
		}}},
		{"contract sent to closure judge", "contract-closure", []fleetEdit{func(events []journeys.Event) []journeys.Event {
			return append(events, partitionModel("closure", "unexpected"))
		}}},
		{"cut another worker", "capacity-withdrawn", []fleetEdit{fleetChange("cut-start", host("worker-b"))}},
		{"restored twice", "capacity-withdrawn", []fleetEdit{fleetRepeat("mend-end")}},
		{"submitted from a worker", "submitted", []fleetEdit{fleetChange("submit", host(remoteWorker))}},
		{"submitted before the cut", "submitted", []fleetEdit{fleetMove("submit", "cut-end", false)}},
		{"refused submission", "submitted", []fleetEdit{fleetChange("submit", outcome("failed"))}},
		{"no wait reason", "waited-for-capacity", []fleetEdit{fleetChange("board", outcome(""))}},
		{"board lists another command", "waited-for-capacity", []fleetEdit{fleetChange("board", data("c2"))}},
		{"board read after restore", "waited-for-capacity", []fleetEdit{fleetMove("board", "mend-start", true)}},
		{"board read by the step", "waited-for-capacity", []fleetEdit{fleetChange("board", attempt("process-step"))}},
		{"effect while away", "no-local-fallback", []fleetEdit{fleetChange("away", data(remoteOrigin+"\n"))}},
		{"never looked while away", "no-local-fallback", []fleetEdit{fleetDrop("away")}},
		{"attempt on the controller", "no-local-fallback", []fleetEdit{fleetChange("attempt", host(remoteOrigin))}},
		{"ended before restore", "held-until-restored", []fleetEdit{fleetMove("wait", "mend-start", false)}},
		{"failed command", "completed-once", []fleetEdit{fleetChange("wait", outcome("exited:1"))}},
		{"waited on another command", "completed-once", []fleetEdit{fleetChange("wait", data("c2"))}},
		{"waited twice", "completed-once", []fleetEdit{fleetRepeat("wait")}},
		{"effect duplicated", "effect-once", []fleetEdit{
			fleetChange("effects", data(remoteWorker+"\n"+remoteWorker+"\n")),
		}},
		{"effect read before the end", "effect-once", []fleetEdit{fleetMove("effects", "wait", false)}},
		{"effects never read", "effect-once", []fleetEdit{fleetDrop("effects")}},
		{"two attempts", "grant-accounted", []fleetEdit{fleetRepeat("attempt")}},
		{"attempt lost", "grant-accounted", []fleetEdit{
			fleetChange("attempt", outcome(fleetpb.FleetOutcome_FLEET_OUTCOME_LOST.String())),
		}},
		{"unlinked attempt", "grant-accounted", []fleetEdit{fleetChange("attempt", cause(""))}},
		{"no attempt", "grant-accounted", []fleetEdit{fleetDrop("attempt")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			partitionOnlyFails(t, remoteRequired(), remoteChecks(remoteEdited(tc.edits...)), tc.fails)
		})
	}
}
