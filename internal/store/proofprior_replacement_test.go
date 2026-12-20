package store

import (
	"errors"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/proof"
)

func TestPriorRunRequiresCompletion(t *testing.T) {
	ctx := t.Context()
	f, records, req, decision := interruptedRun(t)
	next := proto.CloneOf(f.event.Write.Records[len(f.event.Write.Records)-1])
	next.Id, next.RequestId = "next", "next"
	next.GetRequest().GetExecution().Generation = 2
	next.GetRequest().GetExecution().Members = []string{"close"}
	_, err := f.runs.Recover(ctx, f.next(t, "replace", req, decision, next), decision.GetDecision().GetRecovery())
	if err != nil {
		t.Fatal(err)
	}

	// Replacement retires generation one. Its reported member can still
	// support its original receiver, but cannot be offered as a completed run.
	g := proofGraph{tx: f.store.read, owner: &stageOwner{}, in: f.event.Write,
		nodes:   map[string]*proof.Record{records[0].Id: records[0]},
		retired: map[string]bool{records[0].Id: true},
	}
	g.owner.spec.Repository = f.event.Authority.Isolation
	if err = g.retainedWitness(ctx, &g, records[1], f.primary, "open"); err != nil {
		t.Fatalf("original receiver lost its report: %v", err)
	}
	peer := g
	if err = peer.retainedWitness(ctx, &g, records[1], f.primary, "open"); !errors.Is(err, proof.ErrStale) {
		t.Fatalf("peer borrowed a retired attempt: %v", err)
	}
	if err = g.checkPriorRun(ctx, f.event.Authority.Access.Stage, records[1].Id); !errors.Is(err, proof.ErrForbidden) {
		t.Errorf("replaced attempt was eligible for reuse: %v", err)
	}

	completed, _ := runFixtures(t)
	done := completed.startReport(t)
	event, result := completed.finish(t, done)
	if err = completed.runs.Complete(ctx, event, result); err != nil {
		t.Fatal(err)
	}
	g.tx = completed.store.read
	if err = g.checkPriorRun(ctx, event.Authority.Access.Stage, done[1].Id); err != nil {
		t.Fatalf("completed observation no longer eligible: %v", err)
	}
}
