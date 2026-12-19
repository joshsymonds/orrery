package suite

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/prototext"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

// The identities of a trace: the held claim's observation and another the product could wrongly cite.
const (
	restartObservationID = "observation-green-1"
	restartOtherID       = "observation-green-2"
)

// restartClaim is the held receiver's joint assessment citing observation.
func restartClaim(observation string) restartAssessed {
	return restartAssessed{
		Phase: "check", Request: "applicability-7c1e", Receiver: "green/check/R1", Candidate: strings.Repeat("c", 40),
		Expectation: "green/R1/TestGreeting", Observation: observation,
	}
}

func restartAssessedEvent(t *testing.T, outcome, attempt string, a restartAssessed) journeys.Event {
	t.Helper()
	return journeys.Event{
		Source: restartSource, Kind: journeys.Proof, Name: restartJudgment, Phase: "end", Role: "verifier",
		Attempt: attempt, Outcome: outcome, Data: routeJSON(t, a),
	}
}

func restartPublication(t *testing.T, runs int) journeys.Event {
	t.Helper()
	return journeys.Event{
		Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok",
		Data: routeJSON(t, released.Counts{Published: 1, Checked: 2, Discover: 65, Run: runs, Gates: 1}),
	}
}

// restartTrace is the case's own observations when the product did what is wanted: the receiving assessment held
// while the first daemon runs beside a sibling judged normally, judged again in a new process from the same observation
// after a restart, fulfillment, and a publication with the ordinary proof runs.
func restartTrace(t *testing.T) []journeys.Event {
	t.Helper()
	sibling := restartClaim("observation-claim-1")
	sibling.Phase = "claim"
	sibling.Request, sibling.Receiver, sibling.Expectation = "applicability-11a0", "claims/R1", "claims/R1/primary"
	return []journeys.Event{
		blockedDaemon("start"), blockedDaemon("ready"),
		restartAssessedEvent(t, restartHeld, "process-1", restartClaim(restartObservationID)),
		restartAssessedEvent(t, restartHeld, "process-2", sibling),
		blockedDaemon("exit"), blockedDaemon("start"), blockedDaemon("ready"),
		restartAssessedEvent(t, restartJudged, "process-3", restartClaim(restartObservationID)),
		restartAssessedEvent(t, restartJudged, "process-4", sibling),
		{Source: "director", Kind: journeys.Protocol, Name: "fulfilled"},
		restartPublication(t, deliveryRuns),
	}
}

func TestProofRestartVerdictAcceptsTheWantedTrace(t *testing.T) {
	t.Parallel()
	if err := journeys.Verify(proofRestartRequired(), proofRestartChecks(restartTrace(t))); err != nil {
		t.Fatal(err)
	}
}

// The ordinary delivery publishes with the ordinary proof runs, so only proof-once can pass on it: the case cannot pass
// on a successful delivery without a held and replayed assessment.
func TestProofRestartVerdictRejectsADeliveryThatNeverRestarted(t *testing.T) {
	t.Parallel()
	ordinary := slices.DeleteFunc(restartTrace(t), func(e journeys.Event) bool { return e.Source == restartSource })
	checks := proofRestartChecks(ordinary)
	if len(checks) != len(proofRestartRequired()) {
		t.Fatalf("%d checks, want %d", len(checks), len(proofRestartRequired()))
	}
	for _, c := range checks {
		if c.Pass != (c.Name == restartOnceCheck) || !slices.Contains(proofRestartRequired(), c.Name) {
			t.Errorf("check %q pass=%v, want only %s to pass", c.Name, c.Pass, restartOnceCheck)
		}
	}
}

// Each fault is one thing the product could get wrong. It must fail its own check and leave the others passing.
func TestProofRestartVerdictRejectsEachFault(t *testing.T) {
	t.Parallel()
	type edit func(*testing.T, []journeys.Event) []journeys.Event
	// nth matches the nth event, from 0, of its kind. It counts as it scans, so each edit calls it afresh.
	nth := func(match func(journeys.Event) bool, n int) func() func(journeys.Event) bool {
		return func() func(journeys.Event) bool {
			left := n
			return func(e journeys.Event) bool {
				if !match(e) {
					return false
				}
				left--
				return left < 0
			}
		}
	}
	assessment := func(n int) func() func(journeys.Event) bool {
		return nth(func(e journeys.Event) bool { return e.Name == restartJudgment }, n)
	}
	daemon := func(phase string, n int) func() func(journeys.Event) bool {
		return nth(func(e journeys.Event) bool { return e.Name == blockedDaemonName && e.Phase == phase }, n)
	}
	named := func(name string) func() func(journeys.Event) bool {
		return nth(func(e journeys.Event) bool { return e.Name == name }, 0)
	}
	held, replay := assessment(0), assessment(2)
	set := func(m func() func(journeys.Event) bool, f func(*journeys.Event)) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			f(&ev[partitionAt(t, ev, m())])
			return ev
		}
	}
	data := func(m func() func(journeys.Event) bool, a restartAssessed) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			ev[partitionAt(t, ev, m())].Data = routeJSON(t, a)
			return ev
		}
	}
	runs := func(n int) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			ev[partitionAt(t, ev, named("publication")())] = restartPublication(t, n)
			return ev
		}
	}
	move := func(from, before func() func(journeys.Event) bool) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			return partitionMove(ev, partitionAt(t, ev, from()), partitionAt(t, ev, before()))
		}
	}
	drop := func(m func() func(journeys.Event) bool, n int) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			i := partitionAt(t, ev, m())
			return slices.Delete(ev, i, i+n)
		}
	}
	again := func(m func() func(journeys.Event) bool, f func(*journeys.Event)) edit {
		return func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			i := partitionAt(t, ev, m())
			e := ev[i]
			f(&e)
			return slices.Insert(ev, i+1, e)
		}
	}
	// early judges the held claim once before it is held.
	early := func(t *testing.T, ev []journeys.Event) []journeys.Event {
		t.Helper()
		i := partitionAt(t, ev, held())
		e := ev[i]
		e.Outcome, e.Attempt = restartJudged, "process-0"
		return slices.Insert(ev, i, e)
	}
	unnamed := restartClaim(restartObservationID)
	unnamed.Request = ""
	substitute := restartClaim(restartObservationID)
	substitute.Request += "-different"
	task := restartClaim(restartObservationID)
	task.Task = "T1"
	faults := []struct {
		name, check string
		apply       edit
	}{
		{"held before the daemon was ready", restartHeldCheck, move(held, daemon("ready", 0))},
		{"assessment names no request", restartHeldCheck, func(t *testing.T, ev []journeys.Event) []journeys.Event {
			t.Helper()
			return data(held, unnamed)(t, data(replay, unnamed)(t, ev))
		}},
		{"held assessment names no process", restartHeldCheck,
			set(held, func(e *journeys.Event) { e.Attempt = "" })},
		{"replayed a different request", restartReplayedCheck, data(replay, substitute)},
		{"held a test-first task stage", restartHeldCheck, data(held, task)},
		{"same verifier held twice", restartHeldCheck,
			set(assessment(1), func(e *journeys.Event) { e.Attempt = "process-1" })},
		{"extra daemon start", restartReplayedCheck, again(daemon("ready", 1), func(*journeys.Event) {})},
		{"never restarted", restartReplayedCheck, drop(daemon("exit", 0), 3)},
		{"replayed before the daemon was ready", restartReplayedCheck, move(replay, daemon("ready", 1))},
		{"replayed in the held process", restartReplayedCheck,
			set(replay, func(e *journeys.Event) { e.Attempt = "process-1" })},
		{"replay failed", restartReplayedCheck, set(replay, func(e *journeys.Event) { e.Outcome = "failed" })},
		{"judged before it was held", restartReplayedCheck, early},
		{"assessed a third time", restartReplayedCheck,
			again(replay, func(e *journeys.Event) { e.Attempt = "process-4" })},
		{"replay cites another observation", restartCarriedCheck,
			data(replay, restartClaim(restartOtherID))},
		{"a physical proof ran again", restartOnceCheck, runs(deliveryRuns + 1)},
		{"publication counts unreadable", restartOnceCheck,
			set(named("publication"), func(e *journeys.Event) { e.Data = []byte("{") })},
		{"never published", restartOnceCheck, drop(named("publication"), 1)},
		{"fulfilled before the replay", restartFulfilledCheck, move(named("fulfilled"), replay)},
		{"never fulfilled", restartFulfilledCheck, drop(named("fulfilled"), 1)},
	}
	for _, f := range faults {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			partitionOnlyFails(t, proofRestartRequired(), proofRestartChecks(f.apply(t, restartTrace(t))), f.check)
		})
	}
}

// The participant reads the joint assessment's identities from the prompt ProofModel.AssessProof writes, and refuses a
// prompt that leaves one unnamed rather than reporting an assessment it cannot identify.
func TestProofRestartReadsTheJointAssessment(t *testing.T) {
	t.Parallel()
	want := restartClaim(restartObservationID)
	prompt := func(observation string, reviews ...string) string {
		rec := &v1.ProofRecord{Id: want.Request, Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: &v1.ProofRecord_Consumer{
				ConsumerId: want.Receiver, Phase: want.Phase, Scope: &v1.ProofRecord_Scope{Candidate: want.Candidate},
			},
			Operation: &v1.ProofRecord_Request_Applicability{
				Applicability: &v1.ProofRecord_Applicability{ObservationId: observation},
			},
		}}}
		text, err := prototext.MarshalOptions{}.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		b.WriteString("Compare both exact manifests. Judge execution separately.\n")
		for _, id := range reviews {
			fmt.Fprintf(&b, "Review expectation %q\n", id)
		}
		fmt.Fprintf(&b, "Snapshot s1 index snapshot:\"s1\"\nRequest %s\nCitations [%q]\nEvidence null\n",
			strings.ReplaceAll(string(text), "\n", " "), observation)
		return b.String()
	}
	got, err := restartAssessment(prompt(want.Observation, want.Expectation))
	if err != nil || got != want {
		t.Fatalf("assessment %+v, %v; want %+v", got, err, want)
	}
	for name, p := range map[string]string{
		"no reviewed expectation":   prompt(want.Observation),
		"two reviewed expectations": prompt(want.Observation, want.Expectation, "other"),
		"no cited observation":      prompt("", want.Expectation),
		"no request line":           "Review expectation \"e\"\nCitations []\nEvidence null\nextra\n",
	} {
		if a, err := restartAssessment(p); err == nil {
			t.Errorf("%s: read %+v, want a refusal", name, a)
		}
	}
}

// The case runs in the proof and recovery packs, never as a smoke case, keeps every delivery assertion beside its own,
// and is selected by name through the normal selector.
func TestProofRestartCaseIsRegistered(t *testing.T) {
	t.Parallel()
	want := append(slices.Concat(newDelivery().scenario().Required, proofRestartRequired()), "restart-work")
	for _, pack := range []string{"proof", "recovery", "case-" + restartName} {
		got, err := selectCases(pack, true)
		if err != nil {
			t.Fatalf("%s pack: %v", pack, err)
		}
		i := slices.IndexFunc(got, func(sc journeys.Scenario) bool { return sc.Name == restartName })
		if i < 0 {
			t.Fatalf("%s pack lacks %s", pack, restartName)
		}
		sc := got[i]
		if sc.Smoke || !sc.Sad || !slices.Equal(sc.Groups, []string{"proof", "recovery"}) ||
			!slices.Equal(sc.Required, want) || sc.Setup == nil || sc.Actor == nil || sc.Verdict == nil ||
			sc.Cleanup == nil {
			t.Errorf("case = smoke=%v sad=%v %v %v, want proof and recovery with %v", sc.Smoke, sc.Sad, sc.Groups,
				sc.Required, want)
		}
	}
}
