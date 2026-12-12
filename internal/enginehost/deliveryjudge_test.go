package enginehost

import (
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestDeliveryOnlyWorkingDirectorCanJudge(t *testing.T) {
	f := newDeliveryFixture(t, false)
	ctx := t.Context()
	f.proposal.Proposed.Changes[1].After = nil
	active := f.begin(t)
	for _, change := range active.GetPlan().GetChanges() {
		if err := f.store.EndEpic(ctx, change.Id, "done", "shipped", nil, contractTestAt()); err != nil {
			t.Fatal(err)
		}
	}
	read, err := f.client.Get(ctx, connect.NewRequest(&v1.DeliveryGetRequest{Contract: epicServiceID}))
	if err != nil {
		t.Fatal(err)
	}
	judge := connect.NewRequest(&v1.DeliveryDecideRequest{
		Contract: epicServiceID, Version: 1, Plan: 1, Action: "judge", Reason: "Need joint evidence.",
		Snapshot: read.Msg.GetRecord().GetSnapshot(), Verdicts: []*v1.DeliveryVerdict{
			{Requirement: "R1", Verdict: "undetermined", Reason: "Need observation."},
			{Requirement: "R2", Verdict: "undetermined", Reason: "Need observation."},
		},
	})
	judge.Header().Set(protocol.HeaderSession, contractTestPane)
	if _, err = f.client.Decide(ctx, judge); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("unrelated conversation: %v", err)
	}
	if _, err = f.store.MoveEpic(ctx, active.Plan.Changes[1].Id, contractTestPane,
		store.Maker{By: store.MakerOwner}, contractTestAt()); err != nil {
		t.Fatal(err)
	}
	if _, err = f.client.Decide(ctx, judge); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("steering one Change granted authority to judge the agreement: %v", err)
	}
	judge.Header().Set(protocol.HeaderSession, contractTestHeadless)
	response, err := f.client.Decide(ctx, judge)
	if err != nil {
		t.Fatal(err)
	}
	record := response.Msg.GetRecord()
	last := record.GetDecisions()[len(record.GetDecisions())-1]
	if record.GetState() != "needs_work" || last.GetSession() != contractTestHeadless || last.GetActor() != "judge" {
		t.Fatalf("judgment: %v", record)
	}
}
