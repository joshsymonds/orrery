package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Supply the proof index for PrepareAssessment and pause the working Director lookup during withdrawal.
type deskRecheck struct {
	deskBell
	checking chan struct{}
	working  chan string
}

func (*deskRecheck) ReadProofs(context.Context, proof.Access, *v1.ProofsGetRequest) (*v1.ProofsGetResponse, error) {
	return &v1.ProofsGetResponse{
		Version: proof.Version, Snapshot: "snap", Context: new(v1.ProofsGetResponse_ContextPage),
	}, nil
}

func (b *deskRecheck) DesignConversation(ctx context.Context, _ string) (string, error) {
	close(b.checking)
	select {
	case working := <-b.working:
		return working, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func deskJudgment() (proof.Judgment, *proof.Record) {
	receiver := &v1.ProofRecord_Consumer{ConsumerId: "consumer"}
	exp := &proof.Record{Id: "expect", Payload: &v1.ProofRecord_Expectation_{
		Expectation: &v1.ProofRecord_Expectation{Consumer: receiver, Member: "greeting", Assertion: "prints hello"},
	}}
	obs := &proof.Record{Id: "obs", Payload: &v1.ProofRecord_Observation_{Observation: &v1.ProofRecord_Observation{}}}
	req := &proof.Record{
		Id: "apply", Actor: "director",
		Scope: &v1.ProofRecord_Scope{
			Change: "change", Design: "design", DeliverySnapshot: "k.1",
			Effective: &v1.ProofRecord_Agreement{Contract: "c", Version: 2, Plan: 3},
		},
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: receiver,
			Operation: &v1.ProofRecord_Request_Applicability{Applicability: &v1.ProofRecord_Applicability{
				ObservationId: obs.Id, Required: &v1.ProofRecord_Coverage{Members: []string{"greeting"}},
			}},
		}},
	}
	return proof.Judgment{Request: req, Citations: []*proof.Record{exp, obs}}, exp
}

// An otherwise valid reply can arrive while the desk is checking authority. Once the desk learns of
// a replacement, neither the decision nor its verdicts may reach the collector's joint write.
func TestDeskWithdrawalWinsOverAReplacedDirectorsReply(t *testing.T) {
	t.Parallel()
	checkDeskReplyDuringRecheck(t, false)
}

func TestDeskAcceptedReplySurvivesShutdownDuringRecheck(t *testing.T) {
	t.Parallel()
	checkDeskReplyDuringRecheck(t, true)
}

func checkDeskReplyDuringRecheck(t *testing.T, shutdown bool) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		bell := &deskRecheck{checking: make(chan struct{}), working: make(chan string)}
		bell.delivery = &v1.DeliveryRecord{
			Contract: "c", Design: "design", State: store.PhaseVerifying, Version: 2,
			Plan: &v1.DeliveryPlan{Revision: 3}, Snapshot: "k.1",
		}
		d := newFulfillmentDesk(bell, deskNow)
		defer d.collecting(bell.delivery).end("k.1", collectionOutcome{})
		j, exp := deskJudgment()
		m := enginehost.ProofModel{
			Steps: &proofStepScript{}, Reader: bell,
			Start: enginehost.StepStart{Epic: "change", Caller: store.EpicCaller{Session: "director"}},
		}
		m.Access.Principal.ID = "director"
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var decision *proof.Record
		var verdicts *v1.ProofRecord_Verdicts
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			decision, verdicts, err = d.ask(ctx, m, j, exp)
		}()
		synctest.Wait()
		if deskWoken(done) {
			t.Fatalf("ask returned before a reply: %v", err)
		}
		page, readErr := d.Outstanding(ctx, "director", "c", fixedCombination("k.1"))
		if readErr != nil || len(page.Assessments) != 1 {
			t.Fatalf("read: %+v, %v", page, readErr)
		}
		d.Refresh()
		<-bell.checking
		answerErr := d.Answer(ctx, "director", "c", "apply", json.RawMessage(directorJoint))
		if shutdown {
			cancel()
		} else {
			bell.working <- "successor"
		}
		<-done
		if answerErr != nil {
			t.Fatalf("reply did not land during the check: %v", answerErr)
		}
		if shutdown {
			if err != nil || decision == nil || verdicts == nil {
				t.Fatalf("shutdown lost the accepted reply: %v", err)
			}
		} else if !errors.Is(err, errAssessmentStale) || decision != nil || verdicts != nil {
			t.Fatalf(
				"replaced Director returned decision %q, verdicts %t, error %v",
				decision.GetId(),
				verdicts != nil,
				err,
			)
		}
	})
}
