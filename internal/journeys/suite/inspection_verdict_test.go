package suite

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/proof"
)

// The checks the inspection verdict reports, in inspectionRequired's order.
const (
	inspectionHeldCheck     = "inspection-held"
	inspectionReadCheck     = "inspection-device-read"
	inspectionDispatchCheck = "inspection-dispatch"
	inspectionCurrentCheck  = "inspection-current"
)

// inspectionStaleCheck is required only where a replaced attempt really exists: each inspection also answers a
// receiver the delivery moved past, unavailable with no project data, beside the current comparisons.
const inspectionStaleCheck = "inspection-stale"

// The identities of a traced verifier turn: its process, pinned snapshot, receiver candidate and that candidate's tree,
// the receiver a later stage moved past, and the two bases a comparison measures from.
const (
	inspectionAttempt       = "process-41"
	inspectionSnapshot      = "12:3:1:1.pinned"
	inspectionCandidate     = "c3d1a6f0e2b4c3d1a6f0e2b4c3d1a6f0e2b4c3d1"
	inspectionTree          = "7e1f9b2a7e1f9b2a7e1f9b2a7e1f9b2a7e1f9b2a"
	inspectionPastCandidate = "a5b6c7d8a5b6c7d8a5b6c7d8a5b6c7d8a5b6c7d8"
	inspectionBase          = "0a0b0c0d0a0b0c0d0a0b0c0d0a0b0c0d0a0b0c0d"
	inspectionStoredBase    = "0e0f10110e0f10110e0f10110e0f10110e0f1011"
)

func inspectionConsumer(candidate string) *v1.ProofRecord_Consumer {
	return &v1.ProofRecord_Consumer{
		Scope:      &v1.ProofRecord_Scope{Change: director.ChangeID, Candidate: candidate},
		Obligation: "greeting",
	}
}

// inspectionComparison is a live receiver's comparison of candidate, whose tree is tree, against the original base or,
// when stored is set, the stored base.
func inspectionComparison(stored bool, candidate, tree string) *v1.ProofsGetResponse_Entry {
	diff := "diff --git a/main.go b/main.go\n"
	cmp := &v1.ProofsGetResponse_Comparison{
		Base:  inspectionBase,
		Head:  &v1.ProofsGetResponse_Identity{Candidate: candidate, Tree: tree},
		Paths: []string{"main.go"},
		Diff:  &diff,
	}
	entry := &v1.ProofsGetResponse_Entry{
		Key:          "key-original-" + candidate,
		Consumer:     inspectionConsumer(candidate),
		Availability: v1.ProofRecord_OUTCOME_SUCCEEDED,
		Fact:         &v1.ProofsGetResponse_Entry_OriginalBase{OriginalBase: cmp},
	}
	if stored {
		cmp.Base = inspectionStoredBase
		entry.Key = "key-stored-" + candidate
		entry.Fact = &v1.ProofsGetResponse_Entry_StoredBase{StoredBase: cmp}
	}
	return entry
}

// inspectionPast is the entry of a receiver the delivery has moved past, as the store answers it beside a live one.
func inspectionPast() *v1.ProofsGetResponse_Entry {
	return &v1.ProofsGetResponse_Entry{
		Key:          "key-past",
		Consumer:     inspectionConsumer(inspectionPastCandidate),
		Availability: v1.ProofRecord_OUTCOME_UNAVAILABLE,
		Reason:       "receiver is stale; no current project evidence for this record",
		RelatedKeys:  []string{"obligation-past"},
	}
}

// inspectionSuperseded is the entry of a task a replan superseded at the receiver candidate.
func inspectionSuperseded() *v1.ProofsGetResponse_Entry {
	past := inspectionPast()
	past.Consumer.Scope.Candidate = inspectionCandidate
	past.Consumer.TaskVersion = 1
	return past
}

// inspectionBeside is the current comparisons page with past answered beside them.
func inspectionBeside(t *testing.T, past *v1.ProofsGetResponse_Entry) []byte {
	t.Helper()
	return inspectionPage(t, inspectionSnapshot, past,
		inspectionComparison(false, inspectionCandidate, inspectionTree),
		inspectionComparison(true, inspectionCandidate, inspectionTree))
}

// inspectionServed is a stale receiver given project data beside the current comparisons.
func inspectionServed(t *testing.T) []byte {
	t.Helper()
	return inspectionBeside(t, inspectionComparison(false, inspectionPastCandidate, inspectionStoredBase))
}

// inspectionAvailable is a stale receiver answered available beside the current comparisons.
func inspectionAvailable(t *testing.T) []byte {
	t.Helper()
	past := inspectionPast()
	past.Availability = v1.ProofRecord_OUTCOME_SUCCEEDED
	return inspectionBeside(t, past)
}

// inspectionPage is proof_get's comparisons answer at snapshot with entries.
func inspectionPage(t *testing.T, snapshot string, entries ...*v1.ProofsGetResponse_Entry) []byte {
	t.Helper()
	data, err := protojson.Marshal(&v1.ProofsGetResponse{
		Version:  proof.Version,
		Snapshot: snapshot,
		State:    v1.ProofRecord_OUTCOME_SUCCEEDED,
		Context: &v1.ProofsGetResponse_ContextPage{
			Availability: v1.ProofRecord_OUTCOME_SUCCEEDED,
			Entries:      entries,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// inspectionCurrentPage is the answer the wanted trace's inspections read: both comparisons of the receiver candidate.
func inspectionCurrentPage(t *testing.T) []byte {
	t.Helper()
	return inspectionPage(t, inspectionSnapshot,
		inspectionComparison(false, inspectionCandidate, inspectionTree),
		inspectionComparison(true, inspectionCandidate, inspectionTree))
}

func inspectionFactsData(t *testing.T, facts inspectionFacts) []byte {
	t.Helper()
	data, err := json.Marshal(facts)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// inspectionTrace is the inspection events of a delivery in which the product did what is wanted. The device read
// and the dispatch interleave and the inspections end in the opposite order to their asks: neither order is promised.
func inspectionTrace(t *testing.T) []journeys.Event {
	t.Helper()
	page := inspectionCurrentPage(t)
	ask := func(n string) journeys.Event {
		return journeys.Event{ID: "ask-" + n, Source: "peer", Kind: journeys.Tool, Name: inspectionAsk,
			Phase: "start", Role: "verifier", Attempt: inspectionAttempt, Data: []byte(n)}
	}
	answer := func(n string) journeys.Event {
		return journeys.Event{ID: "done-" + n, Cause: "ask-" + n, Source: "peer", Kind: journeys.Tool,
			Name: inspectionAsk, Phase: "end", Outcome: "ok", Role: "verifier", Attempt: inspectionAttempt, Data: page}
	}
	gate := func(id, phase string) journeys.Event {
		return journeys.Event{
			ID: id, Source: inspectionGate, Kind: journeys.Barrier, Name: inspectionGate, Phase: phase,
		}
	}
	owner := func(id, cause, name, phase string) journeys.Event {
		return journeys.Event{
			ID: id, Cause: cause, Source: "owner", Kind: journeys.Protocol, Name: name, Phase: phase,
		}
	}
	read := owner("read-end", "read", inspectionDeviceRead, "end")
	read.Outcome, read.Data = "ok", []byte(director.DesignID)
	dispatched := owner("dispatched", "dispatch", inspectionDispatch, "end")
	dispatched.Outcome, dispatched.Host = "ok", inspectionHost
	events := []journeys.Event{
		{ID: "expected", Source: "observer", Kind: journeys.Command, Name: inspectionExpected, Phase: "end",
			Outcome: "ok", Data: inspectionFactsData(t, inspectionFacts{
				Snapshot: inspectionSnapshot, Candidate: inspectionCandidate, Tree: inspectionTree,
			})},
	}
	for i := range inspectionCount {
		events = append(events, ask(strconv.Itoa(i+1)))
	}
	for i := range inspectionCount {
		events = append(events, gate("hold-"+strconv.Itoa(i+1), "hold"))
	}
	events = append(events,
		journeys.Event{ID: "met", Source: "owner", Kind: journeys.Barrier, Name: inspectionHeld, Phase: "met",
			Data: []byte(strconv.Itoa(inspectionCount))},
		owner("read", "", inspectionDeviceRead, "start"),
		owner("dispatch", "", inspectionDispatch, "start"),
		dispatched,
		read,
		gate("release", "release"),
	)
	for i := inspectionCount; i > 0; i-- {
		events = append(events, answer(strconv.Itoa(i)))
	}
	return events
}

func inspectionEdited(t *testing.T, edits ...fleetEdit) []journeys.Event {
	t.Helper()
	events := inspectionTrace(t)
	for _, edit := range edits {
		events = edit(events)
	}
	return events
}

// inspectionInsert puts e just before the event before.
func inspectionInsert(before string, e journeys.Event) fleetEdit {
	return func(events []journeys.Event) []journeys.Event {
		return slices.Insert(events, fleetIndex(events, before), e)
	}
}

// inspectionAnswers gives both inspections the answer data.
func inspectionAnswers(data []byte) []fleetEdit {
	set := func(e *journeys.Event) { e.Data = data }
	return []fleetEdit{fleetChange("done-1", set), fleetChange("done-2", set)}
}

func TestInspectionRequiredNamesEachCheck(t *testing.T) {
	t.Parallel()
	want := []string{inspectionHeldCheck, inspectionReadCheck, inspectionDispatchCheck, inspectionCurrentCheck}
	if got := inspectionRequired(); !slices.Equal(got, want) {
		t.Fatalf("inspectionRequired() = %v, want %v", got, want)
	}
}

func TestInspectionVerdictAcceptsTheWantedTrace(t *testing.T) {
	t.Parallel()
	withPast := inspectionBeside(t, inspectionPast())
	for name, edits := range map[string][]fleetEdit{
		"complete":                              nil,
		"superseded task at the same candidate": inspectionAnswers(inspectionBeside(t, inspectionSuperseded())),
		"device read ends before the dispatch starts": {
			fleetMove("read-end", "dispatch", false),
		},
		// A receiver the delivery moved past is answered unavailable, beside the live receiver's comparisons.
		"a stale receiver beside the current one": inspectionAnswers(withPast),
		"unrelated delivery events between": {
			inspectionInsert("met", journeys.Event{ID: "other-turn", Source: "peer", Kind: journeys.Prompt,
				Name: "turn", Phase: "start", Role: "reviewer", Attempt: "process-9"}),
			inspectionInsert("release", journeys.Event{ID: "other-watch", Source: "owner",
				Kind: journeys.Protocol, Name: "watch", Phase: "end", Outcome: "ok"}),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checks := inspectionChecks(inspectionEdited(t, edits...))
			if err := journeys.Verify(inspectionRequired(), checks); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// Each fault is one thing the product, or the fixture's barrier, could get wrong. It fails exactly the checks it
// names and leaves the others passing. An unmet barrier fails inspection-held, so it reads as the barrier; a held
// product that blocks or fails the independent work passes inspection-held and fails only that work's check.
func TestInspectionVerdictRejectsEachFault(t *testing.T) {
	t.Parallel()
	failed := func(e *journeys.Event) { e.Outcome = "failed" }
	data := func(d []byte) func(*journeys.Event) { return func(e *journeys.Event) { e.Data = d } }
	abandoned := func(e *journeys.Event) { e.Outcome, e.Data = "failed", nil }
	current := inspectionCurrentPage(t)
	type fault struct {
		name  string
		fails []string
		edits []fleetEdit
	}
	held := []fault{
		{"barrier unmet with one of two held", []string{
			inspectionHeldCheck, inspectionReadCheck, inspectionDispatchCheck, inspectionCurrentCheck,
		}, []fleetEdit{
			fleetDrop("hold-2"),
			fleetChange("met", func(e *journeys.Event) { e.Phase, e.Data = "unmet", []byte("1") }),
			fleetDrop("read"), fleetDrop("read-end"), fleetDrop("dispatch"), fleetDrop("dispatched"),
			fleetDrop("release"),
			fleetChange("done-1", abandoned), fleetChange("done-2", abandoned),
		}},
		{"one inspection never held", []string{inspectionHeldCheck}, []fleetEdit{fleetDrop("hold-2")}},
		{"a hold beyond the inspections", []string{inspectionHeldCheck}, []fleetEdit{
			inspectionInsert("met", journeys.Event{ID: "hold-3", Source: inspectionGate, Kind: journeys.Barrier,
				Name: inspectionGate, Phase: "hold"}),
		}},
		{"a single inspection", []string{inspectionHeldCheck}, []fleetEdit{
			fleetDrop("ask-2"), fleetDrop("hold-2"), fleetDrop("done-2"), fleetChange("met", data([]byte("1"))),
		}},
		{"barrier counts the wrong number", []string{inspectionHeldCheck}, []fleetEdit{
			fleetChange("met", data([]byte("1"))),
		}},
		{"barrier met before every hold", []string{inspectionHeldCheck}, []fleetEdit{
			fleetMove("met", "hold-2", false),
		}},
		{"held inspection left the gate", []string{inspectionHeldCheck}, []fleetEdit{
			inspectionInsert("release", journeys.Event{ID: "leave", Source: inspectionGate,
				Kind: journeys.Barrier, Name: inspectionGate, Phase: "leave"}),
		}},
		{"inspection answered before the release", []string{inspectionHeldCheck}, []fleetEdit{
			fleetMove("done-1", "release", false),
		}},
		{"released twice", []string{inspectionHeldCheck}, []fleetEdit{fleetRepeat("release")}},
		{"asked by another role", []string{inspectionHeldCheck}, []fleetEdit{
			fleetChange("ask-2", func(e *journeys.Event) { e.Role = "director" }),
		}},
		{"asked from two processes", []string{inspectionHeldCheck}, []fleetEdit{
			fleetChange("ask-2", func(e *journeys.Event) { e.Attempt = "process-42" }),
			fleetChange("done-2", func(e *journeys.Event) { e.Attempt = "process-42" }),
		}},
		// The forced bad orderings: the gate let go before the independent work, or never.
		{"released before the barrier was met", []string{
			inspectionHeldCheck, inspectionReadCheck, inspectionDispatchCheck,
		}, []fleetEdit{fleetMove("release", "met", false)}},
		{"never released", []string{inspectionHeldCheck, inspectionReadCheck, inspectionDispatchCheck},
			[]fleetEdit{fleetDrop("release")}},
		{"released before the independent work", []string{inspectionReadCheck, inspectionDispatchCheck},
			[]fleetEdit{fleetMove("release", "read", false)}},
	}
	independent := []fault{
		{"device read failed", []string{inspectionReadCheck}, []fleetEdit{fleetChange("read-end", failed)}},
		{"device read waited for the release", []string{inspectionReadCheck}, []fleetEdit{
			fleetMove("read-end", "release", true),
		}},
		{"device read began before the barrier", []string{inspectionReadCheck}, []fleetEdit{
			fleetMove("read", "met", false),
		}},
		{"device read another design", []string{inspectionReadCheck}, []fleetEdit{
			fleetChange("read-end", data([]byte("another-design"))),
		}},
		{"device read ended without its start", []string{inspectionReadCheck}, []fleetEdit{
			fleetChange("read-end", func(e *journeys.Event) { e.Cause = "dispatch" }),
		}},
		{"device read missing", []string{inspectionReadCheck}, []fleetEdit{fleetDrop("read"), fleetDrop("read-end")}},
		{"device read twice", []string{inspectionReadCheck}, []fleetEdit{
			inspectionInsert("release", journeys.Event{ID: "read-again", Cause: "read", Source: "owner",
				Kind: journeys.Protocol, Name: inspectionDeviceRead, Phase: "end", Outcome: "ok",
				Data: []byte(director.DesignID)}),
		}},
		{"dispatch failed", []string{inspectionDispatchCheck}, []fleetEdit{fleetChange("dispatched", failed)}},
		{"dispatch waited for the release", []string{inspectionDispatchCheck}, []fleetEdit{
			fleetMove("dispatched", "release", true),
		}},
		{"dispatch began before the barrier", []string{inspectionDispatchCheck}, []fleetEdit{
			fleetMove("dispatch", "met", false),
		}},
		{"dispatch answered by another host", []string{inspectionDispatchCheck}, []fleetEdit{
			fleetChange("dispatched", func(e *journeys.Event) { e.Host = "worker-a" }),
		}},
		{"dispatch missing", []string{inspectionDispatchCheck}, []fleetEdit{
			fleetDrop("dispatch"), fleetDrop("dispatched"),
		}},
	}
	answers := []fault{
		{"inspection failed", []string{inspectionCurrentCheck}, []fleetEdit{fleetChange("done-1", failed)}},
		{"inspection lost", []string{inspectionCurrentCheck}, []fleetEdit{fleetDrop("done-2")}},
		{"inspection answered twice", []string{inspectionCurrentCheck}, []fleetEdit{
			inspectionInsert("done-1", journeys.Event{ID: "done-1-again", Cause: "ask-1", Source: "peer",
				Kind: journeys.Tool, Name: inspectionAsk, Phase: "end", Outcome: "ok", Role: "verifier",
				Attempt: inspectionAttempt, Data: current}),
		}},
		{"inspection answered in another process", []string{inspectionCurrentCheck}, []fleetEdit{
			fleetChange("done-1", func(e *journeys.Event) { e.Attempt = "process-42" }),
		}},
		{"facts missing", []string{inspectionCurrentCheck}, []fleetEdit{fleetDrop("expected")}},
		{"facts recorded after the inspections began", []string{inspectionCurrentCheck}, []fleetEdit{
			fleetMove("expected", "ask-1", true),
		}},
		{"facts without a tree", []string{inspectionCurrentCheck}, []fleetEdit{
			fleetChange("expected", data(inspectionFactsData(t, inspectionFacts{
				Snapshot: inspectionSnapshot, Candidate: inspectionCandidate,
			}))),
		}},
		{"answered at another snapshot", []string{inspectionCurrentCheck}, inspectionAnswers(
			inspectionPage(t, "13:3:1:1.other",
				inspectionComparison(false, inspectionCandidate, inspectionTree),
				inspectionComparison(true, inspectionCandidate, inspectionTree)),
		)},
		{"compared another candidate", []string{inspectionCurrentCheck}, inspectionAnswers(
			inspectionPage(t, inspectionSnapshot,
				inspectionComparison(false, inspectionPastCandidate, inspectionTree),
				inspectionComparison(true, inspectionPastCandidate, inspectionTree)),
		)},
		{"resolved another tree", []string{inspectionCurrentCheck}, inspectionAnswers(
			inspectionPage(t, inspectionSnapshot,
				inspectionComparison(false, inspectionCandidate, inspectionStoredBase),
				inspectionComparison(true, inspectionCandidate, inspectionStoredBase)),
		)},
		{"stored base comparison missing", []string{inspectionCurrentCheck}, inspectionAnswers(
			inspectionPage(t, inspectionSnapshot, inspectionComparison(false, inspectionCandidate, inspectionTree)),
		)},
		{"comparison without its diff", []string{inspectionCurrentCheck}, inspectionAnswers(func() []byte {
			stored := inspectionComparison(true, inspectionCandidate, inspectionTree)
			stored.GetStoredBase().Diff = nil
			return inspectionPage(t, inspectionSnapshot,
				inspectionComparison(false, inspectionCandidate, inspectionTree), stored)
		}())},
		{"context unavailable", []string{inspectionCurrentCheck}, inspectionAnswers(func() []byte {
			out, err := protojson.Marshal(&v1.ProofsGetResponse{
				Version: proof.Version, Snapshot: inspectionSnapshot, State: v1.ProofRecord_OUTCOME_SUCCEEDED,
				Context: &v1.ProofsGetResponse_ContextPage{
					Availability: v1.ProofRecord_OUTCOME_UNAVAILABLE,
					Reason:       "No recorded facts for this selection",
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			return out
		}())},
		{"answer is not a proof page", []string{inspectionCurrentCheck}, inspectionAnswers([]byte("tool failed"))},
		{"stale receiver served project data", []string{inspectionCurrentCheck},
			inspectionAnswers(inspectionServed(t))},
		{"current receiver unexpectedly unavailable", []string{inspectionCurrentCheck},
			inspectionAnswers(func() []byte {
				past := inspectionPast()
				past.Consumer.Scope.Candidate = inspectionCandidate
				return inspectionBeside(t, past)
			}())},
		{"stale receiver answered available", []string{inspectionCurrentCheck},
			inspectionAnswers(inspectionAvailable(t))},
		// Each answer is valid alone, but concurrent reads of one pinned snapshot must agree.
		{"inspections disagree", []string{inspectionCurrentCheck}, []fleetEdit{
			fleetChange("done-2", data(inspectionBeside(t, inspectionPast()))),
		}},
	}
	for _, f := range slices.Concat(held, independent, answers) {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			inspectionFails(t, inspectionRequired(), inspectionChecks(inspectionEdited(t, f.edits...)), f.fails)
		})
	}
}

// inspectionFails requires each required check exactly once, failing exactly when failing names it.
func inspectionFails(t *testing.T, required []string, checks []journeys.Check, failing []string) {
	t.Helper()
	if len(required) == 0 {
		t.Fatal("the inspection verdict requires no checks")
	}
	for _, name := range failing {
		if !slices.Contains(required, name) {
			t.Fatalf("fault fails %q, which is not required", name)
		}
	}
	seen := map[string]int{}
	for _, c := range checks {
		seen[c.Name]++
		want := !slices.Contains(failing, c.Name)
		switch {
		case !slices.Contains(required, c.Name):
			t.Errorf("unexpected check %q", c.Name)
		case c.Pass != want:
			t.Errorf("check %q pass=%v, want %v", c.Name, c.Pass, want)
		}
	}
	for _, name := range required {
		if seen[name] != 1 {
			t.Errorf("check %q reported %d times, want once", name, seen[name])
		}
	}
}
