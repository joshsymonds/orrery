package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestDirectorBeginNeedsDeliveredOwnerWords(t *testing.T) {
	s := graphStore(t)
	ctx := t.Context()
	decideGraph(t, s, graphProposal())
	req := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "begin",
		Reason:   "The owner approved this pair",
		Quote:    "Build both as shown.",
	}
	begin := func() (*v1.DeliveryRecord, error) {
		return s.DecideDelivery(
			ctx,
			req,
			StageMakerOwnerConversation,
			"writer",
			time.Unix(113, 0),
			nil,
			emptyDeliveryStage,
		)
	}
	if _, err := begin(); err == nil {
		t.Fatal("invented approval")
	}
	device, err := s.RegisterDevice(ctx, "phone", "reader", "android", "phone", time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	body, err := proto.Marshal(
		&v1.ClientMessage{Body: &v1.ClientMessage_Say{Say: &v1.SayRequest{Id: "writer", Text: req.Quote}}},
	)
	if err != nil {
		t.Fatal(err)
	}
	approval, duplicate, err := s.StoreClientMessage(
		ctx,
		ClientMessage{
			ID:        "consent",
			Device:    device.ID,
			DeviceSeq: 1,
			Kind:      "say",
			Target:    "session:writer",
			Body:      body,
			Received:  111,
			State:     "delivered",
			StateAt:   112,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if duplicate {
		t.Fatal("approval was already recorded")
	}
	// A follow-up question is not itself an authorization and does not erase the approval.
	question, err := proto.Marshal(
		&v1.ClientMessage{
			Id:   "question",
			Body: &v1.ClientMessage_Say{Say: &v1.SayRequest{Id: "writer", Text: "Which repository goes first?"}},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.StoreClientMessage(
		ctx,
		ClientMessage{
			ID:        "question",
			Device:    device.ID,
			DeviceSeq: 2,
			Kind:      "say",
			Target:    "session:writer",
			Body:      question,
			Received:  112,
			State:     "delivered",
			StateAt:   112,
		},
	); err != nil {
		t.Fatal(err)
	}
	r, err := begin()
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "preparing" || r.AcceptedPlan != 1 || r.OwnerVersion != 1 || r.Decisions[1].Session != "writer" ||
		r.Decisions[1].Quote != req.Quote || !strings.Contains(r.Decisions[1].Reason, approval.ID) {
		t.Fatalf("missing approval: %v", r)
	}
	if _, err = begin(); err == nil {
		t.Fatal("repeated approval")
	}
}

func TestBeginQueuesBeforeExecutionPreparation(t *testing.T) {
	s := graphStore(t)
	decideGraph(t, s, graphProposal())
	r, err := s.DecideDelivery(
		t.Context(),
		&v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Version:  1,
			Plan:     1,
			Action:   "begin",
			Reason:   "Start both",
		},
		MakerOwner,
		"",
		time.Unix(110, 0),
		nil,
		emptyDeliveryStage,
	)
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "preparing" || r.AcceptedPlan != 1 {
		t.Fatal(r)
	}
	if rows, err := s.Epics(t.Context()); err != nil || len(rows) != 0 {
		t.Fatal("unexpected execution", err)
	}
}

func TestDeliveryStartRecovery(t *testing.T) {
	s := graphStore(t)
	ctx := t.Context()
	proposal := decideGraph(t, s, graphProposal())
	req := &v1.DeliveryDecideRequest{Contract: graphContractID, Version: 1, Plan: 1, Action: "begin", Reason: "Start"}
	at := time.Unix(110, 0)
	if _, err := s.DecideDelivery(ctx, req, MakerOwner, "", at, nil, emptyDeliveryStage); err != nil {
		t.Fatal(err)
	}
	pending := func() DeliveryStart {
		jobs, err := s.PendingDeliveryStarts(ctx)
		if err != nil || len(jobs) != 1 {
			t.Fatal(jobs, err)
		}
		return jobs[0]
	}
	first := pending()
	select {
	case <-s.DeliveryStartWake():
	default:
		t.Fatal("acceptance did not wake the worker")
	}
	var file string
	if err := s.read.QueryRowContext(ctx, "SELECT file FROM pragma_database_list WHERE name='main'").
		Scan(&file); err != nil {
		t.Fatal(err)
	}
	restarted, err := Open(ctx, file, noSync())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := restarted.Close(); err != nil {
			t.Error(err)
		}
	})
	s = restarted
	if pending() != first {
		t.Fatal("job lost on reopening the store")
	}
	if err := s.FinishDeliveryStart(ctx, first, nil, context.DeadlineExceeded, at); err != nil {
		t.Fatal(err)
	}
	status := func() *v1.DeliveryRecord { return getGraph(t, s, &v1.DeliveryGetRequest{Contract: graphContractID}) }
	if r := status(); r.State != DeliveryPreparationFailed || r.AcceptedPlan != 1 || r.Judgment == "" {
		t.Fatal(r)
	}
	req.Action = "retry_start"
	decideGraph(t, s, req)
	second := pending()
	rows := executionRows(t, proposal.Plan.Changes...)
	if err := s.FinishDeliveryStart(ctx, first, rows, nil, at); err != nil {
		t.Fatal(err)
	}
	if status().State != DeliveryPreparing {
		t.Fatal("stale completion took new job")
	}
	if err := s.FinishDeliveryStart(ctx, second, rows, nil, at); err != nil {
		t.Fatal(err)
	}
	if err := s.FinishDeliveryStart(ctx, second, nil, context.Canceled, at); err != nil {
		t.Fatal(err)
	}
	if r := status(); r.State != "active" || r.Plan.Changes[1].Phase != PhaseHeld || r.OwnerVersion != 1 {
		t.Fatal(r)
	}
}

func TestDeliveryConversationRefusesStaleOrMisboundMessages(t *testing.T) {
	for _, tc := range []struct {
		name, about, text, state string
		composed                 int64
	}{
		{"another design", "other", "Start", "delivered", 111},
		{"partial quote", graphDesignID, "Start only after review", "delivered", 111},
		{"undelivered", graphDesignID, "Start", "sent", 111},
		{"delayed from before proposal", graphDesignID, "Start", "delivered", 99},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := graphStore(t)
			ctx := t.Context()
			decideGraph(t, s, graphProposal())
			if _, err := s.RegisterDevice(ctx, "phone", "reader", "android", "phone", time.Unix(100, 0)); err != nil {
				t.Fatal(err)
			}
			body, err := proto.Marshal(
				&v1.ClientMessage{
					Id:       "consent",
					Composed: tc.composed,
					Body:     &v1.ClientMessage_Say{Say: &v1.SayRequest{Id: "writer", About: tc.about, Text: tc.text}},
				},
			)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err = s.StoreClientMessage(
				ctx,
				ClientMessage{
					ID:        "consent",
					Device:    "phone",
					DeviceSeq: 1,
					Kind:      "say",
					Target:    "session:writer",
					Body:      body,
					Received:  111,
					State:     tc.state,
					StateAt:   112,
				},
			); err != nil {
				t.Fatal(err)
			}
			req := &v1.DeliveryDecideRequest{
				Contract: graphContractID,
				Version:  1,
				Plan:     1,
				Action:   "begin",
				Reason:   "Owner approval",
				Quote:    "Start",
			}
			if _, err = s.DecideDelivery(
				ctx,
				req,
				StageMakerOwnerConversation,
				"writer",
				time.Unix(113, 0),
				nil,
				emptyDeliveryStage,
			); !errors.Is(
				err,
				ErrDeliveryAuthority,
			) {
				t.Fatalf("approval must fail: %v", err)
			}
		})
	}
}
