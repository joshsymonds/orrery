package suite

import (
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
)

const (
	beforeCut = "advance-before-crash"
	afterCut  = "advance-after-restart"
)

func TestAdvanceVerdict(t *testing.T) {
	t.Parallel()
	node := func(phase, state, outcome, revision string, attempt int64) journeys.Event {
		data, err := proto.Marshal(&v1.EpicNode{
			Path: "M1/take_main", Kind: "take_main", Attempt: attempt, State: state, Outcome: outcome, Revision: revision,
		})
		if err != nil {
			t.Fatal(err)
		}
		return journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: phase, Data: data}
	}
	events := []journeys.Event{
		wakeFact("advance-from", wakeCandidate),
		wakeFact("advance-to", wakeMerge),
		node(beforeCut, "running", "", wakeMerge, 1),
		{Source: "fixture", Kind: journeys.Process, Name: "daemon", Phase: "exit", Outcome: "killed"},
		{Source: "fixture", Kind: journeys.Process, Name: "daemon", Phase: "ready"},
		node(afterCut, "ended", "passed", wakeMerge, 1),
		wakeFact("advance-once", wakeMerge),
	}
	if !advanceVerified(events) {
		t.Fatal("complete crash and recovery rejected")
	}
	for i := range events {
		if advanceVerified(slices.Delete(slices.Clone(events), i, i+1)) ||
			advanceVerified(slices.Insert(slices.Clone(events), i, events[i])) {
			t.Errorf("missing or duplicate %s/%s credited", events[i].Name, events[i].Phase)
		}
	}
	for _, bad := range []journeys.Event{
		node(afterCut, "ended", "passed", wakeCandidate, 1),
		node(afterCut, "ended", "passed", wakeMerge, 2),
		node(afterCut, "ended", "failed", wakeMerge, 1),
	} {
		trace := slices.Clone(events)
		trace[5] = bad
		if advanceVerified(trace) {
			t.Error("wrong revision, attempt or outcome")
		}
	}
	events[2] = node(beforeCut, "ended", "passed", wakeMerge, 1)
	if advanceVerified(events) {
		t.Error("already settled before interruption")
	}
}

func advanceVerified(events []journeys.Event) bool {
	return movedHead(events, "advance-to") == movedHead(events, "advance-once")
}
