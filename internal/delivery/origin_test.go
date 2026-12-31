package delivery

import (
	"context"
	"fmt"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/store"
)

func TestTransferDirector(t *testing.T) {
	_, s, d := idleDesign()
	s.record.Conversation = "origin"
	s.notify(d.Id, "worker", "question format")
	s.Waits = []*v1.Dependency{{Recipient: d.Id, Reason: &v1.Signal{Event: "device"}}}
	worker := s.enqueue(engineer, "commission", d.Base, subject(changeKind, "list"))
	worker.State = running
	s.Changes = []*v1.Change{
		{Commission: &v1.Commission{Id: "list", Target: targetAccepted}, Engineer: worker.Id, Generation: 1},
	}
	d.State = running
	if s.transferDirector("foreign") == nil || s.transferDirector("origin") == nil || s.invocation("origin") != nil {
		t.Fatal("stole the role during a live turn")
	}
	d.State = ended
	next := s.enqueue(director, "blocked", d.Base, subject(designKind, s.id))
	if err := s.transferDirector("origin"); err != nil {
		t.Fatal(err)
	}
	if s.Generation != 1 || worker.State != running || next.State != retired {
		t.Fatal("changed ongoing work or left a Director queued", s.Design)
	}
	if s.responsible(d) || s.responsible(next) || !s.authorized(s.invocation("origin")) {
		t.Fatal("Director authority was not exclusive")
	}
	if s.Notices[0].Recipient != "origin" || s.Waits[0].Recipient != "origin" {
		t.Fatal("lost pending work", s.Design)
	}
}

func TestConversationReviewHandoff(t *testing.T) {
	c, s, _ := idleDesign()
	s.DirectorSession = "origin"
	ch := &v1.Change{Commission: &v1.Commission{Id: "list", Target: targetAccepted}, Candidate: "fixed", Generation: 1}
	s.Changes = []*v1.Change{ch}
	worker := s.enqueue(engineer, "commission", "base", subject(changeKind, "list"))
	ch.Engineer = worker.Id
	worker.State = ended
	k := &v1.Candidate{Submission: &v1.Submission{Id: "fixed", Changes: []string{"list"}}, Generation: 1}
	s.Candidates = []*v1.Candidate{k}
	s.incomplete(&v1.Review{Generation: 1, Candidate: "fixed"}, "unresolved evidence", c.now())
	s.handoff(k)
	if len(s.Notices) != 2 || s.Notices[0].Cause != "Review incomplete" || s.Notices[1].Cause != "accepted" {
		t.Fatal(s.Notices)
	}
	for _, n := range s.Notices {
		if n.Recipient != "origin" {
			t.Fatal(n)
		}
	}
}

func TestDirectorRecoveryWindow(t *testing.T) {
	f := newCheckFixture(t, "")
	s := f.state(t)
	s.record.Conversation = "origin"
	old := s.enqueue(director, "agreement", "base", subject(designKind, s.id))
	transfer := func() error {
		return f.control(
			t.Context(),
			s,
			&v1.ControlRequest{Action: &v1.ControlRequest_DirectorSession{DirectorSession: "origin"}},
			new(v1.ControlResponse),
		)
	}
	if transfer() == nil {
		t.Fatal("accepted a missing session")
	}
	if err := f.db.ApplyEngine(t.Context(), []store.EngineOp{
		store.EngineAdd{ID: "origin", Kind: store.KindEngine, Host: "local"},
		store.StepAdd{ID: old.Id, Agent: "astra-high", Prompt: "direct"},
	}, f.now()); err != nil {
		t.Fatal(err)
	}
	if transfer() == nil || s.DirectorSession != "" || old.State != queued {
		t.Fatal("lost a started step before reconciliation")
	}
	if err := f.recoverInvocation(t.Context(), s, old); err != nil || old.State != running {
		t.Fatal("could not recover the original Director", err)
	}
	if err := f.db.ApplyEngine(
		t.Context(),
		[]store.EngineOp{store.StepEnd{ID: old.Id, End: done, Status: done}},
		f.now(),
	); err != nil {
		t.Fatal(err)
	}
	if err := f.recoverInvocation(t.Context(), s, old); err != nil {
		t.Fatal(err)
	}
	if err := transfer(); err != nil || s.DirectorSession != "origin" {
		t.Fatal("transfer after recovery", err)
	}
}

func TestConversationNoticeRecovery(t *testing.T) {
	f := newCheckFixture(t, "")
	s := f.state(t)
	s.record.Conversation, s.DirectorSession = "origin", "origin"
	s.agreement().AuthorizeWork = true
	s.direct("worker", "question format", "base")
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	apply := func(ops ...store.EngineOp) {
		t.Helper()
		if err := f.db.ApplyEngine(t.Context(), ops, f.now()); err != nil {
			t.Fatal(err)
		}
	}
	apply(store.EngineAdd{ID: "origin", Kind: store.KindEngine, Host: "local"})
	var sent []string
	f.DirectorEvent = func(ctx context.Context, r enginehost.DeliverRequest) error {
		// A remote resume can block. Other decisions must still take the gate.
		s.gate.Lock()
		sent = append(sent, r.PromptID)
		s.gate.Unlock()
		return f.db.ApplyEngine(
			ctx,
			[]store.EngineOp{
				store.EnginePrompt{
					ID:       r.ID,
					PromptID: r.PromptID,
					Text:     r.Text,
					Sender:   store.PromptSenderEvent,
					WriteID:  fmt.Sprint(len(sent)),
				},
			},
			f.now(),
		)
	}
	pass := func() {
		t.Helper()
		current := f.state(t)
		current.gate.Lock()
		err := f.deliver(t.Context(), current)
		current.gate.Unlock()
		f.Wait()
		if err != nil {
			t.Fatal(err)
		}
	}
	pass()
	if len(sent) != 1 {
		t.Fatal("first delivery", sent)
	}
	apply(store.EnginePromptState{ID: "origin", WriteID: "1", State: store.PromptDiscarded})
	pass()
	pass()
	if len(sent) != 2 || sent[0] != sent[1] || f.state(t).Notices[0].DeliveredTo != "origin" {
		t.Fatal("expected exactly one replay", sent)
	}
}

func TestCombinationUsesConversationForReview(t *testing.T) {
	y := newYard(t)
	y.together()
	y.write(projectFile, projectTOML)
	y.agree()
	remoteThreadRows(t, y, store.EngineAdd{ID: "origin", Kind: store.KindEngine, Host: y.host, Dir: y.repo})
	source := y.state("list")
	if err := y.selectCheckout(t.Context(), source, "origin", &v1.AgreeRequest{Base: y.base}); err != nil {
		t.Fatal(err)
	}
	y.repo = source.Checkout.Repository
	y.git("checkout", "-q", "-B", "main", y.base)
	placed := func(d *v1.Design) {
		d.DirectorSession = "origin"
		d.Checkout = proto.CloneOf(source.Checkout)
	}
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), placed)
	y.design("notes", y.commit(y.base, map[string]string{"notes": "two notes\n"}), placed)
	y.settle()
	s := y.state(y.lane().Batches[0].Id)
	if !proto.Equal(s.Checkout, source.Checkout) {
		t.Fatal("combination lost its source checkout")
	}
	if s.DirectorSession != "origin" || s.record.Conversation != "origin" {
		t.Fatal("combination lost its Director", s.DirectorSession)
	}
	s.direct("review", "Review incomplete", s.agreement().Base)
	if n := s.Notices[len(s.Notices)-1]; n.Recipient != "origin" {
		t.Fatal(n)
	}
}

func TestNoCommissionedDirector(t *testing.T) {
	f := newCheckFixture(t, "")
	s := f.state(t)
	s.agreement().AuthorizeWork = true
	s.Execution = active
	n := len(s.Invocations)
	s.direct("worker", "Review incomplete", "base")
	if len(s.Invocations) != n || len(s.Notices) == 0 || s.Notices[len(s.Notices)-1].Recipient != owner {
		t.Fatal("commissioned a Director instead of notifying the owner")
	}
	old := s.enqueue(director, "old", "base", subject(designKind, s.id))
	old.State = running
	if s.authorized(old) || s.permits(old, &v1.ActRequest{Generation: s.Generation}) {
		t.Fatal("a historical Director step retained authority")
	}
}

func TestRecoverExistingConversationAndBatch(t *testing.T) {
	y := newYard(t)
	y.together()
	y.agree()
	y.design("list", y.commit(y.base, map[string]string{"list": shippedList}), nil)
	y.design("notes", y.commit(y.base, map[string]string{"notes": "notes v2\n"}), nil)
	y.settle()
	b := y.lane().Batches[0]
	lead := b.Members[len(b.Members)-1].Design
	s := y.state(lead)
	id := s.record.Conversation
	if err := y.db.ApplyEngine(
		t.Context(),
		[]store.EngineOp{store.EngineAdd{ID: id, Kind: store.KindEngine, Host: "local"}},
		y.now(),
	); err != nil {
		t.Fatal(err)
	}
	s.DirectorSession = ""
	d := s.enqueue(director, "legacy", "base", subject(designKind, lead))
	s.notify(d.Id, "worker", "question")
	s.Waits = append(s.Waits, &v1.Dependency{Recipient: d.Id, Reason: &v1.Signal{Event: "device"}})
	if err := y.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	batch := y.state(b.Id)
	batch.DirectorSession, batch.record.Conversation = "", ""
	batch.notify(owner, "candidate", "Review incomplete")
	batch.notify(owner, "owner", "grant required")
	if err := y.save(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{b.Id, lead} {
		before := y.state(name)
		for range 2 {
			if err := y.upgrade(t.Context(), y.state(name)); err != nil {
				t.Fatal(err)
			}
		}
		got := y.state(name)
		if got.DirectorSession != id || got.record.Conversation != id || got.version != before.version+1 ||
			!proto.Equal(before.combination(), got.combination()) ||
			len(before.Reviews) != len(got.Reviews) {
			t.Fatalf("wrong transfer on %s: %s version %d", name, got.DirectorSession, got.version)
		}
		if name == lead {
			if got.invocation(d.Id).State != retired || got.Waits[len(got.Waits)-1].Recipient != id {
				t.Fatal("lost historical wait")
			}
		} else if got.Notices[len(before.Notices)-2].Recipient != id || got.Notices[len(before.Notices)-1].Recipient != owner {
			t.Fatal("lost coordination or moved owner decision", got.Notices)
		}
	}
}
