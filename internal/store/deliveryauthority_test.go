package store

import (
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestDeliveryContinueInvalidatesPreparedAuthority(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := graphStore(t)
	plan := decideGraph(t, st, graphProposal())
	rows := executionRows(t, plan.Plan.Changes...)
	for index := range rows {
		rows[index].Steerer = "writer"
	}
	quoted := &v1.DeliveryDecideRequest{
		Contract: graphContractID, Version: 1, Plan: 1, Action: "begin", Reason: "Activate.", Quote: "Start this.",
	}
	if _, err := st.DecideDelivery(
		ctx,
		quoted,
		"owner",
		"writer",
		time.Unix(109, 0),
		rows,
		emptyDeliveryStage,
	); !errors.Is(err, ErrDeliveryAuthority) {
		t.Fatalf("Director acting as owner on the strength of a quote: %v", err)
	}
	if err := st.ContinueDesign(ctx, graphDesignID, "replacement", time.Unix(110, 0)); err != nil {
		t.Fatal(err)
	}
	for _, caller := range []struct{ actor, session, action string }{
		{"owner", "", "begin"}, {"director", "writer", "plan"},
	} {
		msg := &v1.DeliveryDecideRequest{
			Contract: graphContractID,
			Version:  1,
			Plan:     1,
			Reason:   "Prepare the same work.",
			Action:   caller.action,
		}
		var prepared []ChangeRow
		if caller.action == "begin" {
			prepared = rows
		} else {
			msg.Proposed = plan.Plan
		}
		_, err := st.DecideDelivery(
			ctx,
			msg,
			caller.actor,
			caller.session,
			time.Unix(111, 0),
			prepared,
			emptyDeliveryStage,
		)
		var stale *WorkingConversationError
		if !errors.As(err, &stale) || stale.Working != "replacement" {
			t.Fatalf("%+v: %v, want stale working conversation", caller, err)
		}
	}
	if got := getGraph(t, st, &v1.DeliveryGetRequest{Design: graphDesignID}); !proto.Equal(got, plan) {
		t.Fatalf("stale activation changed delivery: %v", got)
	}
}

func TestDeliveryRechecksDirectorWhenRecordingJudgment(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := graphStore(t)
	shipDelivery(t, st)
	addDesignSession(t, st, "successor")
	current := getGraph(t, st, &v1.DeliveryGetRequest{Contract: graphContractID})
	if _, err := st.MoveEpic(ctx, graphSecondID, "writer", Maker{By: MakerOwner}, steerTellAt()); err != nil {
		t.Fatal(err)
	}
	if err := st.ContinueDesign(ctx, graphDesignID, "successor", steerTellAt()); err != nil {
		t.Fatal(err)
	}
	judge := &v1.DeliveryDecideRequest{Contract: graphContractID, Version: 1, Plan: 1,
		Action: "judge", Reason: "Review", Snapshot: current.Snapshot,
	}
	_, err := st.DecideDelivery(ctx, judge, "judge", "writer", steerTellAt(), nil, emptyDeliveryStage)
	var stale *WorkingConversationError
	if !errors.As(err, &stale) || stale.Working != "successor" {
		t.Fatalf("former Director who still steers a Change: %v", err)
	}
}

func TestDeliveryRechecksAttachedRoleInWrite(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	st := graphStore(t)
	active := beginGraph(t, st)
	startGraphOrchestrator(t, st)
	if err := st.ApplyEngine(ctx, []EngineOp{StepEnd{ID: "step", End: "done"}}, time.Unix(112, 0)); err != nil {
		t.Fatal(err)
	}
	msg := &v1.DeliveryDecideRequest{
		Contract: graphContractID,
		Version:  1,
		Plan:     1,
		Action:   "accept",
		Reason:   "The plan still applies.",
	}
	if _, err := st.DecideDelivery(
		ctx,
		msg,
		"orchestrator",
		"step",
		time.Unix(113, 0),
		nil,
		emptyDeliveryStage,
	); !errors.Is(
		err,
		ErrDeliveryAuthority,
	) {
		t.Fatalf("finished orchestrator: %v", err)
	}
	if got := getGraph(t, st, &v1.DeliveryGetRequest{Design: graphDesignID}); !proto.Equal(got, active) {
		t.Fatalf("stale decision changed delivery: %v", got)
	}
}
