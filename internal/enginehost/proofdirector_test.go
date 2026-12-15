package enginehost

import (
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
)

func TestProofDirectorScope(t *testing.T) {
	f := newDeliveryFixture(t, false)
	ctx := t.Context()
	f.proposal.Proposed.Changes[1].After = nil
	active := f.begin(t)
	for _, change := range active.Plan.Changes {
		if err := f.store.EndEpic(ctx, change.Id, "done", "delivered", nil, contractTestAt()); err != nil {
			t.Fatal(err)
		}
	}
	service := newProofService(ServeConfig{Delivery: f.store})
	inspect := func(session string, allowed bool) string {
		t.Helper()
		req := connect.NewRequest(
			&v1.ProofsGetRequest{
				Version: 1,
				Root:    &v1.ProofsGetRequest_Design{Design: deliveryDesign},
				Selector: &v1.ProofsGetRequest_Context{
					Context: &v1.ProofsGetRequest_ContextSelector{Section: "delivery"},
				},
			},
		)
		if session != "" {
			req.Header().Set(protocol.HeaderSession, session)
		}
		page, err := service.Get(ctx, req)
		if !allowed {
			if connect.CodeOf(err) != connect.CodePermissionDenied {
				t.Fatalf("unauthorized %q: %v", session, err)
			}
			return ""
		}
		if err != nil || len(page.Msg.Context.Entries) != 2 || page.Msg.Context.Entries[0].GetClaim().Source == "" {
			t.Fatalf("Director %q: %v %v", session, page, err)
		}
		return page.Msg.Context.Entries[0].GetClaim().Source
	}
	snapshot := inspect(contractTestHeadless, true)
	inspect("", false)
	inspect(contractTestPane, false)
	if err := f.store.ContinueDesign(ctx, deliveryDesign, contractTestPane, contractTestAt()); err != nil {
		t.Fatal(err)
	}
	inspect(contractTestHeadless, false)
	if inspect(contractTestPane, true) != snapshot {
		t.Fatal("handoff changed delivery")
	}
	judge := connect.NewRequest(
		&v1.DeliveryDecideRequest{
			Contract: epicServiceID,
			Version:  1,
			Plan:     1,
			Action:   "judge",
			Snapshot: snapshot,
			Reason:   "Need measurements",
			Verdicts: []*v1.DeliveryVerdict{
				{Requirement: "R1", Verdict: "undetermined", Reason: "No interface observation"},
				{Requirement: "R2", Verdict: "undetermined", Reason: "No joint observation"},
			},
		},
	)
	judge.Header().Set(protocol.HeaderSession, contractTestHeadless)
	if _, err := f.client.Decide(ctx, judge); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("former Director: %v", err)
	}
	judge.Header().Set(protocol.HeaderSession, contractTestPane)
	if _, err := f.client.Decide(ctx, judge); err != nil {
		t.Fatal(err)
	}
}
