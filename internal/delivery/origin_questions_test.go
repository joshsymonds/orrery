package delivery

import (
	"context"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestIdleOriginBlockedEngineer(t *testing.T) {
	c, s, _ := idleDesign()
	s.DirectorSession = "origin"
	ch := &v1.Change{Generation: s.Generation, Commission: &v1.Commission{Id: "render"}}
	s.Changes = []*v1.Change{ch}
	s.assign(ch, "commission")
	e := s.invocation(ch.Engineer)
	e.State, e.Status = running, blocked
	c.end(t.Context(), s, e, store.StepRow{End: "returned"})
	if c.recoverIdle(s) || len(s.Notices) != 1 || s.Notices[0].Recipient != "origin" || s.Notices[0].Source != e.Id {
		t.Fatal("duplicated or lost the Engineer's blocker", s.Notices)
	}
	s.Notices[0].DeliveredTo, s.Notices[0].Acknowledged = "origin", true
	if c.recoverIdle(s) {
		t.Fatal("repeated a consumed handoff")
	}
	s.assign(ch, "replacement")
	next := s.invocation(ch.Engineer)
	next.State, next.Status = ended, blocked
	c.history(s, next.Id, "", "return", blocked, next.Subject)
	if !c.recoverIdle(s) || len(s.Notices) != 2 || s.Notices[1].Source != next.Id {
		t.Fatal("missed a later stranded return", s.Notices)
	}
}

func originQuestion(t *testing.T) (*Controller, *state) {
	t.Helper()
	f := newCheckFixture(t, "")
	s := f.state(t)
	s.agreement().AuthorizeWork = true
	s.DirectorSession = "origin"
	e := s.Invocations[0]
	e.Generation = s.Generation
	q := &v1.Signal{Event: "scope", Detail: "Include omission?"}
	m := &v1.ActRequest{OperationId: "decision", Action: &v1.ActRequest_Ask{Ask: q}}
	if err := f.act(t.Context(), s, e, m, &v1.ActResponse{Id: m.OperationId}); err != nil {
		t.Fatal(err)
	}
	e.Status = blocked
	f.end(t.Context(), s, e, store.StepRow{End: "returned"})
	add := store.EngineAdd{ID: s.DirectorSession, Dir: "/example", State: "idle"}
	if err := f.db.ApplyEngine(t.Context(), []store.EngineOp{add}, f.now()); err != nil {
		t.Fatal(err)
	}
	return f.Controller, s
}

func deliverOriginNotice(t *testing.T, c *Controller, s *state, detail string) string {
	t.Helper()
	var id string
	c.DirectorEvent = func(ctx context.Context, r enginehost.DeliverRequest) error {
		if id != "" || r.ID != s.DirectorSession || !strings.Contains(r.Text, detail) {
			t.Error("expected one actionable notice", r)
		}
		id = r.PromptID
		return c.db.ApplyEngine(ctx, []store.EngineOp{
			store.EnginePrompt{ID: r.ID, WriteID: id, PromptID: id, Sender: store.PromptSenderEvent, Text: r.Text},
		}, c.now())
	}
	if err := c.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if err := c.deliver(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	c.Wait()
	current, err := c.load(t.Context(), s.id)
	if err != nil || id == "" {
		t.Fatal("missing prompt", err)
	}
	*s = *current
	return id
}

func recordQuestionState(t *testing.T, c *Controller, id, status string) {
	t.Helper()
	op := store.EnginePromptState{ID: "origin", WriteID: id, State: status}
	if err := c.db.ApplyEngine(t.Context(), []store.EngineOp{op}, c.now()); err != nil {
		t.Fatal(err)
	}
}

func checkQuestionRecovery(t *testing.T, c *Controller, s *state, want bool) {
	t.Helper()
	notices, invocations := len(s.Notices), len(s.Invocations)
	changed, err := c.recoverDirectorQuestions(t.Context(), s)
	if want {
		notices++
	}
	if err != nil || changed != want || len(s.Notices) != notices || len(s.Invocations) != invocations {
		t.Fatalf("changed %v, want %v, error %v, notices %v", changed, want, err, s.Notices)
	}
}

func TestOriginQuestionRecovery(t *testing.T) {
	c, s := originQuestion(t)
	checkQuestionRecovery(t, c, s, false)
	first := deliverOriginNotice(t, c, s, "Include omission?")
	checkQuestionRecovery(t, c, s, false)
	for _, status := range []string{store.PromptQueued, store.PromptStarted} {
		recordQuestionState(t, c, first, status)
		checkQuestionRecovery(t, c, s, false)
	}
	recordQuestionState(t, c, first, store.PromptCompleted)
	restart := func() {
		t.Helper()
		c = New(c.db, nil, t.TempDir(), "local", c.log, nil)
		var err error
		s, err = c.load(t.Context(), s.id)
		if err != nil {
			t.Fatal(err)
		}
	}
	restart()
	checkQuestionRecovery(t, c, s, true)
	if err := c.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	restart()
	checkQuestionRecovery(t, c, s, false)
	second := deliverOriginNotice(t, c, s, "Include omission?")
	if second == first || s.Notices[1].QuestionId != "decision" {
		t.Fatal("reminder needs a new prompt for the same question", s.Notices)
	}
	recordQuestionState(t, c, second, store.PromptStarted)
	checkQuestionRecovery(t, c, s, false)
	recordQuestionState(t, c, second, store.PromptCompleted)
	restart()
	checkQuestionRecovery(t, c, s, true)
	n := s.Notices[2]
	if n.Recipient != owner || !strings.Contains(n.Cause, "decision") || s.Waits[0].Satisfied {
		t.Fatal("lost the unanswered question", s.Notices, s.Waits)
	}
	n.Acknowledged = true
	if err := c.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	restart()
	checkQuestionRecovery(t, c, s, false)
}

func TestOriginQuestionHolds(t *testing.T) {
	c, s := originQuestion(t)
	first := deliverOriginNotice(t, c, s, "Include omission?")
	recordQuestionState(t, c, first, store.PromptCompleted)
	s.Execution = paused
	checkQuestionRecovery(t, c, s, false)
	s.Execution = active
	s.Delivered = &v1.Fulfillment{}
	checkQuestionRecovery(t, c, s, false)
	s.Delivered = nil
	s.Invocations[0].Stopped = true
	checkQuestionRecovery(t, c, s, false)
	s.Invocations[0].Stopped = false
	d := s.invocation(s.DirectorSession)
	if err := s.wait(
		d,
		&v1.Signal{Event: "owner-input", Detail: "Need confirmation"},
		false,
		&v1.ActResponse{},
	); err != nil {
		t.Fatal(err)
	}
	checkQuestionRecovery(t, c, s, false)
	if err := s.signal(&v1.Signal{Event: "owner-input", Detail: "Confirmed"}); err != nil {
		t.Fatal(err)
	}
	checkQuestionRecovery(t, c, s, false)
	reply := deliverOriginNotice(t, c, s, "Confirmed")
	recordQuestionState(t, c, reply, store.PromptStarted)
	checkQuestionRecovery(t, c, s, false)
	if err := s.answer(d, &v1.Signal{Event: "scope", QuestionId: "decision", Detail: "Include omission"}); err != nil {
		t.Fatal(err)
	}
	recordQuestionState(t, c, reply, store.PromptCompleted)
	checkQuestionRecovery(t, c, s, false)
}

// An answer can race the next delivery pass after the reminder was saved.
func TestOriginQuestionAnswerBeforeReminder(t *testing.T) {
	c, s := originQuestion(t)
	first := deliverOriginNotice(t, c, s, "Include omission?")
	recordQuestionState(t, c, first, store.PromptCompleted)
	checkQuestionRecovery(t, c, s, true)
	d := s.invocation(s.DirectorSession)
	if err := s.answer(d, &v1.Signal{Event: "scope", QuestionId: "decision", Detail: "Include omission"}); err != nil {
		t.Fatal(err)
	}
	c.DirectorEvent = func(context.Context, enginehost.DeliverRequest) error {
		t.Error("woke the Director for an answered question")
		return nil
	}
	if err := c.deliver(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	c.Wait()
}
