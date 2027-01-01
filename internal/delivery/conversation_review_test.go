package delivery

import (
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func reviewedDraft(t *testing.T, words string, legacy bool) (*yard, *v1.DesignSubmission) {
	t.Helper()
	return synthesizedDraft(t, words, legacy, &v1.DesignSynthesis{Summary: "Remove the old reader."})
}

func synthesizedDraft(
	t *testing.T, words string, legacy bool, synthesis *v1.DesignSynthesis,
) (*yard, *v1.DesignSubmission) {
	t.Helper()
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	m.OwnerInstruction = words
	m.Decision, m.Publication, m.Audience = draftDecision, acceptanceOnly, ""
	m.Review = &v1.DesignReviewRequest{OwnerWords: []string{"the deletion of the dead machinery"}}
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	y.edit(m.DesignId, func(s *state) {
		if legacy {
			// The previous controller recorded the prompt as used on Discovery.
			seq, _, err := y.db.DesignInstruction(t.Context(), publicationActor)
			if err != nil {
				t.Fatal(err)
			}
			s.record.InstructionSeq = seq
		}
		for _, id := range s.deliberation().Assignments {
			s.invocation(id).State = ended
		}
	})
	revised := &v1.DesignSubmission{
		DesignId: m.DesignId, OperationId: "revision", ExpectedDraft: m.OperationId,
		Decision: draftDecision, OwnerInstruction: words,
		Synthesis: synthesis,
	}
	if _, err := y.recordDecision(revised); err != nil {
		t.Fatal(err)
	}
	y.Controller = y.restarted()
	if s := y.state(m.DesignId); s.Execution != paused || s.Generation != 0 || s.mandate() != nil {
		t.Fatal("review started implementation or publication")
	}
	return y, &v1.DesignSubmission{
		DesignId: m.DesignId, OperationId: "start", ExpectedDraft: revised.OperationId,
		Decision: startDecision, OwnerInstruction: words,
	}
}

func TestConversationReviewAndStart(t *testing.T) {
	const words = "And the deletion of the dead machinery. Let's run it through steelman and start trying it."
	y, start := reviewedDraft(t, words, false)
	got, err := y.recordDecision(start)
	if err != nil {
		t.Fatal(err)
	}
	if got.Generation != 1 || got.Execution != active || got.Mandate != "" {
		t.Fatal(got)
	}
	again, err := y.recordDecision(start)
	if err != nil || !proto.Equal(again, got) {
		t.Fatal("lost START receipt", again, err)
	}
}

func TestConversationReviewSuperseded(t *testing.T) {
	y, start := reviewedDraft(t, "Include the deletion of the dead machinery, review and start.", false)
	pending := y.state(start.DesignId)
	if err := y.submit(t.Context(), pending, publicationActor, start, new(v1.DesignReceipt)); err != nil {
		t.Fatal(err)
	}
	y.ownerDecision(&v1.DesignSubmission{OperationId: "stop", OwnerInstruction: "Wait. Do not start."})
	if err := y.save(t.Context(), pending); err == nil {
		t.Fatal("committed START after a newer instruction")
	}
	if _, err := y.recordDecision(start); err == nil || y.state(start.DesignId).Generation != 0 {
		t.Fatal("superseded review started implementation")
	}
}

func TestConversationReviewUpgrade(t *testing.T) {
	y, start := reviewedDraft(t, "Review the deletion of the dead machinery only.", true)
	if _, err := y.recordDecision(start); err == nil {
		t.Fatal("upgrade revived a previously consumed instruction")
	}
}

func TestPrivateInstructionSupersedesDraftReview(t *testing.T) {
	y := newYard(t)
	y.policy = nil
	y.agree()
	m := y.publicationProposal()
	m.Decision, m.Publication, m.Audience = agreeDecision, acceptanceOnly, ""
	m.OwnerInstruction = "Agree without starting."
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	m.Decision, m.OperationId, m.ExpectedGeneration = draftDecision, "review", 1
	m.OwnerInstruction = "Review the list."
	m.Review = &v1.DesignReviewRequest{OwnerWords: []string{"the list"}}
	y.ownerDecision(m)
	if _, err := y.recordDecision(m); err != nil {
		t.Fatal(err)
	}
	const newer = "Start the revised list."
	y.edit(m.DesignId, func(s *state) {
		for _, id := range s.deliberation().Assignments {
			s.invocation(id).State = ended
		}
		control := &v1.ControlRequest{OperationId: "new", Action: &v1.ControlRequest_Message{Message: newer}}
		if err := y.Controller.control(t.Context(), s, control, new(v1.ControlResponse)); err != nil {
			t.Fatal(err)
		}
		y.history(s, owner, control.OperationId, ownerMessageCause, newer, subject(designKind, s.id))
	})
	synthesis := &v1.DesignSubmission{
		DesignId: m.DesignId, OperationId: "revision", ExpectedDraft: m.OperationId, ExpectedGeneration: 1,
		Decision: draftDecision, OwnerInstruction: m.OwnerInstruction,
		Synthesis: &v1.DesignSynthesis{Summary: "Ready to start."},
	}
	if _, err := y.recordDecision(synthesis); err == nil {
		t.Error("synthesis used the superseded conversation prompt")
	}
	start := &v1.DesignSubmission{
		DesignId: m.DesignId, OperationId: "start", ExpectedDraft: y.state(m.DesignId).Draft.OperationId,
		ExpectedGeneration: 1, Decision: startDecision, OwnerInstruction: newer,
	}
	if _, err := y.recordDecision(start); err != nil {
		t.Fatal(err)
	}
}
