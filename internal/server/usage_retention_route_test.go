package server

import (
	"testing"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/accountroute"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

func TestUsageRetentionRouteViews(t *testing.T) {
	t.Parallel()

	t.Run("Pins.Resolve", func(t *testing.T) {
		t.Parallel()
		retentionPins(t)
	})
	t.Run("Accounts.LimitQuestions", func(t *testing.T) {
		t.Parallel()
		retentionQuestionViews(t)
	})
}

func retentionPins(t *testing.T) {
	t.Helper()
	s := newFailoverSetup(t)
	check := func(label, account, claim string, until int64) {
		t.Helper()
		entry := s.resolveEntry(failoverWork1)
		t.Logf("%s: %v", label, entry)
		if entry.GetAccount() != failoverPinned || entry.GetPin() != failoverWork1 {
			t.Fatal("fallback changed the resolved pin")
		}
		requireFallback(t, entry, account, claim, until)
	}
	const reset = failoverNow + 600
	limit := failoverFiveHourReading("rejected", 1)
	held := failoverFiveHourReading("allowed", 0.6)
	held.Reset = nil
	reason := accountroute.FailoverReason("5h", reset)
	s.writeRequest("work-1", "work-1", "", failoverNow-100, limit)
	s.writeRequest("work-3", "work-3", "", failoverNow-90, failoverFiveHourReading("allowed", 0.21))
	s.writeRequest("work-2", "work-1", reason, failoverNow-80, held)
	check("recorded target has unknown reset", "work-3", "5h", reset)
	held.Reset = new(int64(reset))
	s.writeRequest("work-2", "work-1", reason, failoverNow-70, held)
	check("known reset, valid held target beats ranking", "work-2", "5h", reset)
	limit.Reset = new(int64(reset + 60))
	s.writeRequest("work-1", "work-1", "", failoverNow-60, limit)
	check("old reason still future but reset superseded", "work-3", "5h", reset+60)
	s.writeRequest("work-2", "work-1", accountroute.FailoverReason("7d", reset+60), failoverNow-50, held)
	check("same reset but different claim", "work-3", "5h", reset+60)
	s.writeRequest("work-2", "work-1", accountroute.FailoverReason("5h", reset+60), failoverNow-40,
		failoverFiveHourReading("rejected", 1))
	check("newest target now rejected", "work-3", "5h", reset+60)
	limit.Status, limit.Utilization = "allowed", new(0.0)
	s.writeRequest("work-1", "work-1", "", failoverNow-30, limit)
	check("limit lifted before historical reset", "", "", 0)
}

func retentionQuestionViews(t *testing.T) {
	t.Helper()
	s := newLimitTestSetup(t)
	fixture := failoverSetup{t: t, ctx: s.ctx, ledger: s.ledger}
	check := func(label string, choices ...*orreryv1.LimitChoice) {
		t.Helper()
		listed, err := s.accounts.LimitQuestions(s.ctx, connect.NewRequest(&orreryv1.AccountsLimitQuestionsRequest{}))
		if err != nil {
			t.Fatal(err)
		}
		got := listed.Msg.GetQuestions()
		t.Logf("%s: questions=%v", label, got)
		if choices == nil {
			if len(got) != 0 {
				t.Fatal("expected withdrawal")
			}
			return
		}
		want := &orreryv1.LimitQuestion{Account: "work-1", Claim: "5h", Reset_: limitTestReset, Choices: choices}
		if len(got) != 1 || !proto.Equal(got[0], want) {
			t.Fatalf("want %v", want)
		}
	}
	billed := &orreryv1.LimitChoice{Id: "billed", Account: "billed", Billed: true}
	other := &orreryv1.LimitChoice{Id: "other", Account: "other"}
	wait := &orreryv1.LimitChoice{Wait: true}
	s.recordLimitReading("work-1", "rejected", 1, limitTestReset)
	s.recordLimitReading("work-2", "allowed", 0, limitTestNow)
	outside := failoverFiveHourReading("allowed", 0.21)
	outside.Reset = nil
	fixture.writeRequest("other", "other", "", limitTestNow-90, outside)
	check("expired sibling, last observed outside", billed, wait)
	outside.Reset = new(int64(limitTestReset))
	fixture.writeRequest("other", "other", "", limitTestNow-80, outside)
	check("outside repaired with 21% and known reset", billed, other, wait)
	fixture.writeRequest("work-2", "work-2", "", limitTestNow-70, failoverFiveHourReading("allowed", 0))
	check("group repair withdraws")
	_, err := s.accounts.AnswerLimit(s.ctx, connect.NewRequest(&orreryv1.AccountsAnswerLimitRequest{
		Account: "work-1", Reset_: limitTestReset, Choice: "other",
	}))
	t.Logf("answer after group repair: %v", err)
	if connect.CodeOf(err) != connect.CodeFailedPrecondition {
		t.Fatalf("want withdrawn question refusal, got %v", err)
	}
	fixture.writeRequest("work-2", "work-2", "", limitTestNow-60, failoverFiveHourReading("rejected", 1))
	check("group now rejected", billed, other, wait)
	fixture.writeRequest("work-1", "work-1", "", limitTestNow-50, failoverFiveHourReading("allowed", 0))
	check("source correction withdraws")
}
