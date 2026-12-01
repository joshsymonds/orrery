package store

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"
)

// heldQuestionText is the text of the held question the tests ask of claimEpic.
const heldQuestionText = "Held after a predecessor that will not ship."

// heldQuestionOpen is the open held question AskHeldEpic opens on claimEpic, as the store reads it back: start and
// close, and no recommendation.
func heldQuestionOpen() EpicQuestion {
	return EpicQuestion{
		Seq: 1, Turn: 0, State: QuestionOpen, Label: HeldLabel, Text: heldQuestionText,
		Choices: []EpicChoice{
			{ID: "start", Does: "Start the epic now from origin's default branch as it is then"},
			{ID: "close", Does: "Close the epic abandoned"},
		},
		OffersOther: false,
	}
}

// createHeldEpic stores claimEpic in phase held, steered by engine-1, as a held epic that a predecessor holds.
func createHeldEpic(t *testing.T, s *Store) {
	t.Helper()
	held := fullEpic(claimEpic)
	held.Phase = PhaseHeld
	held.Steerer = "engine-1"
	createEpic(t, s, held)
	recordPendingCreator(t, s, claimEpic, "engine-1")
}

// TestDesignHeldEpicAsks checks that AskHeldEpic opens a held question on a held epic, which offers start and close
// and recommends nothing, and that the steering session is owed the question's event.
func TestDesignHeldEpicAsks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s, path := openPendingStore(t)
	addPendingEngines(t, s, "engine-1")
	createHeldEpic(t, s)

	if err := s.AskHeldEpic(ctx, claimEpic, HeldQuestion{}, heldQuestionText, claimedAt()); err != nil {
		t.Fatalf("AskHeldEpic: %v", err)
	}
	if want := []EpicQuestion{heldQuestionOpen()}; !reflect.DeepEqual(storedEpicRow(t, s).Questions, want) {
		t.Errorf("questions after the ask = %+v, want %+v", storedEpicRow(t, s).Questions, want)
	}
	want := []PendingEvent{
		{ID: EpicQuestionEvent(claimEpic, 1), Kind: CallerKindQuestion, Epic: claimEpic, Title: "Synthetic epic"},
	}
	if got := readPending(t, path, "engine-1"); !reflect.DeepEqual(got, want) {
		t.Errorf("pending events of the steering session = %+v, want %+v", got, want)
	}
}

// TestDesignHeldEpicAskReplacesOpenQuestion checks that a second AskHeldEpic, made while the first held question is
// open, overtakes the first in the same write, with orreryd's decision and a tell naming the question that replaces it,
// and opens the second: the epic has one open held question, and it carries the newer text.
func TestDesignHeldEpicAskReplacesOpenQuestion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	held := fullEpic(claimEpic)
	held.Phase = PhaseHeld
	createEpic(t, s, held)
	if err := s.AskHeldEpic(ctx, claimEpic, HeldQuestion{}, heldQuestionText, claimedAt()); err != nil {
		t.Fatalf("AskHeldEpic: %v", err)
	}

	const newer = "Held after a predecessor whose epic stopped."
	at := overtakenAt()
	if err := s.AskHeldEpic(ctx, claimEpic, HeldQuestion{Seq: 1, State: QuestionOpen}, newer, at); err != nil {
		t.Fatalf("second AskHeldEpic: %v", err)
	}

	first := heldQuestionOpen()
	first.State = QuestionOvertaken
	second := heldQuestionOpen()
	second.Seq, second.Text = 2, newer
	if got := questionsOf(t, s); !reflect.DeepEqual(got, []EpicQuestion{first, second}) {
		t.Errorf("questions after the second ask = %+v, want %+v", got, []EpicQuestion{first, second})
	}
	const why = "held question Q2 replaces it"
	wantDecisions := []EpicDecision{{
		Seq: 3, ID: "overtaken:Q1", Text: "Q1 held closed as overtaken: " + why + ".", Time: at,
		Maker: Maker{By: MakerOrreryd},
	}}
	if got := overtakenDecisionsOf(t, s); !reflect.DeepEqual(got, wantDecisions) {
		t.Errorf("overtaken decisions = %+v, want %+v", got, wantDecisions)
	}
	wantTells := []string{"Q1 held is overtaken and takes no answer: " + why + "."}
	if got := claimTells(t, s); !reflect.DeepEqual(got, wantTells) {
		t.Errorf("tells = %q, want %q", got, wantTells)
	}
}

// TestDesignHeldEpicAskAfterAnswer checks that AskHeldEpic on a held epic whose held question was answered start opens
// a new held question and leaves the answered one as it is: only an open held question is overtaken.
func TestDesignHeldEpicAskAfterAnswer(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	held := fullEpic(claimEpic)
	held.Phase = PhaseHeld
	createEpic(t, s, held)
	if err := s.AskHeldEpic(ctx, claimEpic, HeldQuestion{}, heldQuestionText, claimedAt()); err != nil {
		t.Fatalf("AskHeldEpic: %v", err)
	}
	if _, err := s.AnswerQuestion(
		ctx, claimEpic, "owner-wait", "wait for it", 1, ChoiceStart, Maker{By: MakerOwner}, completedAt(),
	); err != nil {
		t.Fatalf("AnswerQuestion start: %v", err)
	}

	if err := s.AskHeldEpic(
		ctx, claimEpic, HeldQuestion{Seq: 1, State: QuestionAnswered}, "Asked again.", overtakenAt(),
	); err != nil {
		t.Fatalf("second AskHeldEpic: %v", err)
	}
	questions := questionsOf(t, s)
	if len(questions) != 2 || questions[0].State != QuestionAnswered || questions[0].Choice != ChoiceStart ||
		questions[1].State != QuestionOpen || questions[1].Text != "Asked again." {
		t.Errorf("questions = %+v, want Q1 answered start and Q2 open with the new text", questions)
	}
	if got := overtakenDecisionsOf(t, s); len(got) != 0 {
		t.Errorf("overtaken decisions = %+v, want none: no held question was open", got)
	}
}

// TestDesignHeldEpicOvertakeHeldQuestion checks that OvertakeHeldQuestion closes the open held question as overtaken
// with the why it is given, and that a second call, with no held question open, writes nothing.
func TestDesignHeldEpicOvertakeHeldQuestion(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	held := fullEpic(claimEpic)
	held.Phase = PhaseHeld
	createEpic(t, s, held)
	if err := s.AskHeldEpic(ctx, claimEpic, HeldQuestion{}, heldQuestionText, claimedAt()); err != nil {
		t.Fatalf("AskHeldEpic: %v", err)
	}

	const why = "no predecessor has stopped short of shipping now"
	if err := s.OvertakeHeldQuestion(ctx, claimEpic, why, overtakenAt()); err != nil {
		t.Fatalf("OvertakeHeldQuestion: %v", err)
	}
	before := storedEpicRow(t, s)
	if err := s.OvertakeHeldQuestion(ctx, claimEpic, why, overtakenAt().Add(time.Minute)); err != nil {
		t.Fatalf("second OvertakeHeldQuestion: %v", err)
	}
	if after := storedEpicRow(t, s); !reflect.DeepEqual(after, before) {
		t.Errorf("row after the second overtake = %+v, want %+v", after, before)
	}
	question := heldQuestionOpen()
	question.State = QuestionOvertaken
	if want := []EpicQuestion{question}; !reflect.DeepEqual(before.Questions, want) {
		t.Errorf("questions after the overtake = %+v, want %+v", before.Questions, want)
	}
	wantTells := []string{"Q1 held is overtaken and takes no answer: " + why + "."}
	if got := claimTells(t, s); !reflect.DeepEqual(got, wantTells) {
		t.Errorf("tells = %q, want %q", got, wantTells)
	}
}

// TestDesignHeldQuestionWritesRefuseAnEpicNotHeld checks that AskHeldEpic and OvertakeHeldQuestion refuse an epic that
// is not held with ErrNotHeld, and an unknown epic with ErrNoEpic, and write nothing.
func TestDesignHeldQuestionWritesRefuseAnEpicNotHeld(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createEpic(t, s, fullEpic(claimEpic))

	if err := s.AskHeldEpic(
		ctx,
		claimEpic,
		HeldQuestion{},
		heldQuestionText,
		claimedAt(),
	); !errors.Is(
		err,
		ErrNotHeld,
	) {
		t.Errorf("AskHeldEpic of an accepted epic = %v, want ErrNotHeld", err)
	}
	if err := s.OvertakeHeldQuestion(ctx, claimEpic, "why", claimedAt()); !errors.Is(err, ErrNotHeld) {
		t.Errorf("OvertakeHeldQuestion of an accepted epic = %v, want ErrNotHeld", err)
	}
	if err := s.AskHeldEpic(
		ctx,
		"orrery-0000000/no-epic",
		HeldQuestion{},
		heldQuestionText,
		claimedAt(),
	); !errors.Is(
		err,
		ErrNoEpic,
	) {
		t.Errorf("AskHeldEpic of an unknown epic = %v, want ErrNoEpic", err)
	}
	if err := s.OvertakeHeldQuestion(ctx, "orrery-0000000/no-epic", "why", claimedAt()); !errors.Is(err, ErrNoEpic) {
		t.Errorf("OvertakeHeldQuestion of an unknown epic = %v, want ErrNoEpic", err)
	}
	if got := questionsOf(t, s); len(got) != 0 {
		t.Errorf("questions = %+v, want none", got)
	}
}

// TestDesignHeldEpicAnswerClose checks that answering close to the held question closes the epic abandoned in the same
// write, leaves the question answered with close, and stores the owner's decision against it.
func TestDesignHeldEpicAnswerClose(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	held := fullEpic(claimEpic)
	held.Phase = PhaseHeld
	createEpic(t, s, held)
	if err := s.AskHeldEpic(ctx, claimEpic, HeldQuestion{}, heldQuestionText, claimedAt()); err != nil {
		t.Fatalf("AskHeldEpic: %v", err)
	}

	if _, err := s.AnswerQuestion(
		ctx, claimEpic, "owner-close", "", 1, "close", Maker{By: MakerOwner}, claimedAt().Add(time.Minute),
	); err != nil {
		t.Fatalf("AnswerQuestion close: %v", err)
	}
	row := storedEpicRow(t, s)
	if row.Phase != PhaseClosedAbandoned {
		t.Errorf("phase after close = %q, want %q", row.Phase, PhaseClosedAbandoned)
	}
	answered := heldQuestionOpen()
	answered.State, answered.Choice = QuestionAnswered, "close"
	if want := []EpicQuestion{answered}; !reflect.DeepEqual(row.Questions, want) {
		t.Errorf("questions after close = %+v, want %+v", row.Questions, want)
	}
	if !slices.ContainsFunc(row.Decisions, func(d EpicDecision) bool {
		return d.ID == "owner-close" && d.Question == 1
	}) {
		t.Errorf("decisions after close = %+v, want owner-close answering question 1", row.Decisions)
	}
}

// TestDesignHeldEpicAskKeepsAStartAnsweredSinceTheRead checks that an ask decided on an open held question stores
// nothing once that question has been answered start since the read, so the start answer is not replaced: the ask is
// refused as ErrHeldQuestionMoved, and the epic keeps one held question, answered start.
func TestDesignHeldEpicAskKeepsAStartAnsweredSinceTheRead(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	held := fullEpic(claimEpic)
	held.Phase = PhaseHeld
	createEpic(t, s, held)
	if err := s.AskHeldEpic(ctx, claimEpic, HeldQuestion{}, heldQuestionText, claimedAt()); err != nil {
		t.Fatalf("AskHeldEpic: %v", err)
	}
	read := HeldQuestion{Seq: 1, State: QuestionOpen}
	if _, err := s.AnswerQuestion(
		ctx, claimEpic, "owner-start", "", 1, ChoiceStart, Maker{By: MakerOwner}, completedAt(),
	); err != nil {
		t.Fatalf("AnswerQuestion start: %v", err)
	}

	err := s.AskHeldEpic(ctx, claimEpic, read, "Asked on a stale read.", overtakenAt())
	if !errors.Is(err, ErrHeldQuestionMoved) {
		t.Fatalf("AskHeldEpic on a stale read = %v, want ErrHeldQuestionMoved", err)
	}
	questions := questionsOf(t, s)
	if len(questions) != 1 || questions[0].State != QuestionAnswered || questions[0].Choice != ChoiceStart {
		t.Fatalf("questions = %+v, want Q1 alone, answered start", questions)
	}
	if err = s.AskHeldEpic(ctx, claimEpic, HeldQuestion{}, "Asked as if none.", overtakenAt()); !errors.Is(
		err, ErrHeldQuestionMoved) {
		t.Fatalf("AskHeldEpic read as no question = %v, want ErrHeldQuestionMoved", err)
	}
}
