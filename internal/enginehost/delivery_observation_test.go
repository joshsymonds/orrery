package enginehost

import (
	"strings"
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestDeliveryBlueprintAuthenticatedObservation(t *testing.T) {
	f := newDeliveryFixture(t, false)
	ctx := t.Context()
	f.proposal.Proposed.Changes[1].After = nil
	body := contractTestBody(f.proposal.Proposed.Changes[0].Repository)
	body.Blueprints = []*enginev1.DesignBlueprint{
		{
			Id:       "display",
			Revision: 1,
			Title:    "Output",
			References: []*enginev1.EvidenceSource{
				{
					Path:   "display.svg",
					Commit: stepGitTestCommit(t, body.Repository, map[string]string{"display.svg": "<svg/>"}),
				},
			},
			Scenarios: []*enginev1.BlueprintScenario{
				{
					Id:            "joined",
					Stimulus:      "Open both",
					Expected:      "Matching counts",
					Requirements:  []string{"R1"},
					OwnerJudgment: true,
				},
			},
		},
	}
	version, err := contractVersionOf(epicServiceID, body, nil, "search", contractTestHeadless, contractTestAt().Unix())
	if err != nil {
		t.Fatal(err)
	}
	version.Version = 2
	if err = f.store.ReviseContract(ctx, epicServiceID, version); err != nil {
		t.Fatal(err)
	}
	pin := &v1.DeliveryGetRequest_Reference{Blueprint: "display", Index: new(uint32)}
	readFile := func(version int64) ([]byte, error) {
		file, fileErr := f.client.Get(
			ctx,
			connect.NewRequest(&v1.DeliveryGetRequest{Contract: epicServiceID, Version: version, Reference: pin}),
		)
		if fileErr != nil {
			return nil, fileErr
		}
		return file.Msg.GetReference(), nil
	}
	if _, e := readFile(1); e == nil {
		t.Fatal("version 1 had no Blueprint")
	}
	if data, e := readFile(2); e != nil || string(data) != "<svg/>" {
		t.Fatalf("versioned file: %q %v", data, e)
	}
	f.proposal.Version = 2
	request := connect.NewRequest(f.proposal)
	headlessCaller(request.Header())
	if _, err = f.client.Decide(ctx, request); err != nil {
		t.Fatal(err)
	}
	base := &v1.DeliveryDecideRequest{
		Contract: epicServiceID,
		Version:  2,
		Plan:     1,
		Action:   "begin",
		Reason:   "Build both",
	}
	if _, err = f.owner.Decide(ctx, connect.NewRequest(base)); err != nil {
		t.Fatal(err)
	}
	active := f.prepare(t)
	for _, change := range active.Plan.Changes {
		if err = f.store.EndEpic(ctx, change.Id, "done", "shipped", nil, contractTestAt()); err != nil {
			t.Fatal(err)
		}
	}
	read, err := f.client.Get(ctx, connect.NewRequest(&v1.DeliveryGetRequest{Contract: epicServiceID}))
	if err != nil {
		t.Fatal(err)
	}
	snapshot := read.Msg.Record.Snapshot
	if snapshot == "" {
		t.Fatal("missing snapshot")
	}
	ask := connect.NewRequest(proto.CloneOf(base))
	ask.Msg.Action, ask.Msg.Reason, ask.Msg.Snapshot = "ask", "Compare both panels", snapshot
	headlessCaller(ask.Header())
	pending, err := f.client.Decide(ctx, ask)
	if err != nil {
		t.Fatal(err)
	}
	answer := proto.CloneOf(base)
	answer.Action, answer.Reason, answer.PendingSeq = "accept", "I saw matching counts", pending.Msg.Record.PendingSeq
	spoof := connect.NewRequest(proto.CloneOf(answer))
	headlessCaller(spoof.Header())
	if _, err = f.client.Decide(ctx, spoof); connect.CodeOf(err) != connect.CodePermissionDenied {
		t.Fatalf("Director answer: %v", err)
	}
	got, err := f.owner.Decide(ctx, connect.NewRequest(answer))
	if err != nil {
		t.Fatal(err)
	}
	r := got.Msg.Record
	last := r.Decisions[len(r.Decisions)-1]
	if r.State != "verifying" || last.Actor != "owner" || last.Snapshot != snapshot || last.Reason != answer.Reason {
		t.Fatal(r)
	}
	events, err := f.store.DesignEvents(ctx)
	if err != nil || len(events) != 1 {
		t.Fatalf("want one wake after the owner answered, got %+v, %v", events, err)
	}
	wake := events[0]
	if wake.Recipient.ID != contractTestHeadless || wake.Line.Design != deliveryDesign ||
		!strings.Contains(wake.Line.Words, epicServiceID) || !strings.Contains(wake.Line.Words, "accepted") ||
		!strings.Contains(wake.Line.Words, answer.Reason) || !strings.Contains(wake.Line.Words, "plan_decide") {
		t.Fatalf("Director did not receive the owner's observation: %+v", wake)
	}
}
