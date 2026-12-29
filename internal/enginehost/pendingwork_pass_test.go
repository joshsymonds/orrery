package enginehost

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// invented names of the work and the sessions of the pending-work pass tests.
const (
	passWork       = "work-alpha"
	passWorkOther  = "work-beta"
	passEvent      = "step:" + passWork
	passEventOther = "step:" + passWorkOther
	passSession    = "session-1"
	passStepCaller = "step-caller-1"
	passStepWork   = "step-invented"
)

// passOwedKey names an event under a session, as the marks of fakeOwedStore hold it.
type passOwedKey struct {
	session, event string
}

// fakeOwedStore is an invented store of owed work. It lists the rows whose event is not marked under their caller, and
// it records the marks a CallerSender writes, as the store does.
type fakeOwedStore struct {
	steps map[string]store.StepRow
	rows  []store.OwedStepEnd
	marks map[passOwedKey]bool
}

// newFakeOwedStore returns a fakeOwedStore of rows with no marks.
func newFakeOwedStore(rows ...store.OwedStepEnd) *fakeOwedStore {
	steps := make(map[string]store.StepRow)
	for _, row := range rows {
		steps[row.Step.ID] = store.StepRow{ID: row.Step.ID, Agent: "helper", End: "done", Result: row.Step.ID}
	}
	return &fakeOwedStore{rows: rows, steps: steps, marks: make(map[passOwedKey]bool)}
}

// OwedStepEnds returns the rows whose event is not marked under their caller.
func (f *fakeOwedStore) OwedStepEnds(context.Context) ([]store.OwedStepEnd, error) {
	var owed []store.OwedStepEnd
	for _, row := range f.rows {
		if !f.marks[passOwedKey{session: row.Caller.ID, event: row.Step.Event}] {
			owed = append(owed, row)
		}
	}
	return owed, nil
}

// MarkCallerEvent records the mark of event under session.
func (f *fakeOwedStore) MarkCallerEvent(_ context.Context, event, session string, _ time.Time) error {
	f.marks[passOwedKey{session: session, event: event}] = true
	return nil
}

// Step returns the row with id, and an error matching store.ErrNoStep when there is none.
func (f *fakeOwedStore) Step(_ context.Context, id string) (store.StepRow, error) {
	row, ok := f.steps[id]
	if !ok {
		return store.StepRow{}, store.ErrNoStep
	}
	return row, nil
}

// passDeliveries records the requests a CallerSender sends through its Deliver and DeliverStep functions.
type passDeliveries struct {
	deliver, steps []DeliverRequest
}

// newPassSender returns a CallerSender over d and marks through marks. A pane caller is never woken in these tests, so
// WakePane fails the test if it is called.
func newPassSender(t *testing.T, d *passDeliveries, marks CallerEventStore) *CallerSender {
	t.Helper()
	return NewCallerSender(CallerSenderConfig{
		Deliver: func(_ context.Context, req DeliverRequest) error {
			d.deliver = append(d.deliver, req)
			return nil
		},
		DeliverStep: func(_ context.Context, req DeliverRequest) error {
			d.steps = append(d.steps, req)
			return nil
		},
		WakePane: func(context.Context, string, string, string, string) (bool, error) {
			t.Error("a pane caller was woken in a pending-work test")
			return false, nil
		},
		Store: marks,
		Now:   fixedClock,
	})
}

func passEndedRow(session, callerKind, id string) store.OwedStepEnd {
	return store.OwedStepEnd{
		Step: store.PendingStep{
			Caller: session, ID: id, Event: "step:" + id,
			Started: fixedClock().Add(-time.Minute), Ended: fixedClock(),
		},
		Caller: store.CallerSession{ID: session, Kind: callerKind, State: "idle"},
	}
}

// Leave one result outstanding so the wake holds the ended step until cancellation.
func pendingStepWake(ctx context.Context, goals *Goals) error {
	_, err := goals.wakeRPC(ctx, passSession, &v1.ApplyGoalRequest{
		Tool:      "wake_when",
		Arguments: `{"id":"both","mode":"all","steps":["step-1"],"commands":["build"]}`,
	})
	return err
}

func newPendingStepCaller(t *testing.T) (*store.Store, string) {
	t.Helper()
	db, path := openStore(t)
	add := store.EngineAdd{ID: passSession, ManagedGoals: true}
	if err := db.ApplyEngine(t.Context(), []store.EngineOp{add}, fixedClock()); err != nil {
		t.Fatal(err)
	}
	addEndedCallerStep(t, db, store.Caller{Session: passSession}, "green")
	return db, path
}

type registrationSnapshot struct {
	*store.Store
	goals *Goals
}

func (s registrationSnapshot) OwedStepEnds(ctx context.Context) ([]store.OwedStepEnd, error) {
	if s.goals.stepDelivery.TryLock() {
		s.goals.stepDelivery.Unlock()
		return nil, errors.New("owed snapshot outside registration lock")
	}
	return s.Store.OwedStepEnds(ctx)
}

func TestPendingWorkRegistrationBeforeSnapshot(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	db, _ := newPendingStepCaller(t)
	var sent passDeliveries
	pass := stepEndPass(newPassSender(t, &sent, db), db)
	goals := &Goals{DB: db, Wake: func() {}}
	pass.Goals = func() *Goals { return goals }
	// Probe the same lock at both boundaries. Neither assertion depends on
	// the order in which two goroutines happen to be scheduled.
	pass.Store = registrationSnapshot{db, goals}
	goals.Command = func(context.Context, string, string) (string, time.Time, error) {
		if goals.stepDelivery.TryLock() {
			goals.stepDelivery.Unlock()
			t.Error("command resolved outside registration lock")
		}
		return "running", time.Time{}, nil
	}
	if err := pendingStepWake(ctx, goals); err != nil {
		t.Fatal(err)
	}
	passStep(t, pass)
	if len(sent.deliver) != 0 || eventMarked(t, db, passSession) {
		t.Fatalf("ordinary pass consumed a covered end: %+v", sent.deliver)
	}

	_, err := goals.wakeRPC(ctx, passSession, &v1.ApplyGoalRequest{Tool: "wake_cancel", Arguments: `{"id":"both"}`})
	if err != nil {
		t.Fatal(err)
	}
	passStep(t, pass)
	passStep(t, pass)
	want := DeliverRequest{ID: passSession, PromptID: callerStepEvent, Text: wantStepEndBlock("green")}
	if len(sent.deliver) != 1 || sent.deliver[0] != want || !eventMarked(t, db, passSession) {
		t.Fatalf("deliveries after cancellation = %+v, want %+v once and marked", sent.deliver, want)
	}
}

func TestPendingWorkRecordPassSendsEndOnceAndMarksIt(t *testing.T) {
	rows := newFakeOwedStore(passEndedRow(passSession, store.KindEngine, passWork))
	var sent passDeliveries
	pass := &StepEndEvents{Store: rows, Sender: newPassSender(t, &sent, rows)}

	if err := pass.Pass(t.Context()); err != nil {
		t.Fatalf("Pass: %v", err)
	}
	want := DeliverRequest{ID: passSession, Text: store.StepEndBlock(rows.steps[passWork]), PromptID: passEvent}
	if len(sent.deliver) != 1 || sent.deliver[0] != want {
		t.Fatalf("deliveries = %+v, want %+v once", sent.deliver, want)
	}
	if len(sent.steps) != 0 {
		t.Errorf("step deliveries = %+v, want none for a conversation caller", sent.steps)
	}
	if !rows.marks[passOwedKey{session: passSession, event: passEvent}] {
		t.Errorf("event %s is not marked under %s after its send", passEvent, passSession)
	}
}

// TestPendingWorkRecordPassSecondPassSendsNothing checks that a second pass, after the first sent and marked the end,
// sends nothing and leaves nothing owed.
func TestPendingWorkRecordPassSecondPassSendsNothing(t *testing.T) {
	rows := newFakeOwedStore(passEndedRow(passSession, store.KindEngine, passWork))
	var sent passDeliveries
	pass := &StepEndEvents{Store: rows, Sender: newPassSender(t, &sent, rows)}
	if err := pass.Pass(t.Context()); err != nil {
		t.Fatalf("first Pass: %v", err)
	}

	if err := pass.Pass(t.Context()); err != nil {
		t.Fatalf("second Pass: %v", err)
	}
	if len(sent.deliver) != 1 {
		t.Errorf("deliveries after two passes = %d, want the one from the first pass", len(sent.deliver))
	}
	owed, err := rows.OwedStepEnds(t.Context())
	if err != nil {
		t.Fatalf("OwedStepEnds: %v", err)
	}
	if len(owed) != 0 {
		t.Errorf("owed work after two passes = %+v, want none", owed)
	}
}

// A failed step read leaves the event owed without holding up other deliveries.
func TestPendingWorkRecordPassMissingStepStaysOwed(t *testing.T) {
	rows := newFakeOwedStore(passEndedRow(passSession, store.KindEngine, passWork),
		passEndedRow(passSession, store.KindEngine, passWorkOther))
	delete(rows.steps, passWork)
	var sent passDeliveries
	pass := &StepEndEvents{Store: rows, Sender: newPassSender(t, &sent, rows)}

	err := pass.Pass(t.Context())
	if err == nil || !strings.Contains(err.Error(), passWork) {
		t.Fatalf("Pass error = %v, want an error naming step %s", err, passWork)
	}
	if len(sent.deliver) != 1 || sent.deliver[0].PromptID != passEventOther {
		t.Errorf("deliveries = %+v, want only the readable step %s",
			sent.deliver, passEventOther)
	}
	owed, owedErr := rows.OwedStepEnds(t.Context())
	if owedErr != nil {
		t.Fatalf("OwedStepEnds: %v", owedErr)
	}
	if len(owed) != 1 || owed[0].Step.Event != passEvent {
		t.Errorf("owed work = %+v, want the missing step alone", owed)
	}
}

func TestPendingWorkRecordPassRendersStepEnd(t *testing.T) {
	rows := newFakeOwedStore(passEndedRow(passStepCaller, store.KindStep, passStepWork))
	rows.steps[passStepWork] = store.StepRow{
		ID:     passStepWork,
		Agent:  "implementer",
		Result: "all green",
		End:    "done",
		Status: "passed",
		Reason: "checks passed",
	}
	var sent passDeliveries
	pass := &StepEndEvents{Store: rows, Sender: newPassSender(t, &sent, rows)}

	if err := pass.Pass(t.Context()); err != nil {
		t.Fatalf("Pass: %v", err)
	}
	want := "<orrery-event kind=\"step_end\" id=\"step:step-invented\" agent=\"implementer\" " +
		"end=\"done\" status=\"passed\">\n" +
		"Return: all green\n" +
		"Not shown: none\n" +
		"Reason: checks passed\n" +
		"More: step_result id step-invented\n" +
		"</orrery-event>"
	if len(sent.steps) != 1 || sent.steps[0].Text != want || sent.steps[0].ID != passStepCaller {
		t.Fatalf("step deliveries = %+v, want the step_end block to %s", sent.steps, passStepCaller)
	}
	if !rows.marks[passOwedKey{session: passStepCaller, event: "step:" + passStepWork}] {
		t.Errorf("step end %s is not marked under %s after its send", "step:"+passStepWork, passStepCaller)
	}
}

func TestPendingWorkQuietSession(t *testing.T) {
	t.Parallel()
	opt, count := storetest.Counting()
	db, _ := openStore(t, opt)
	addSessions(t, db, passSession)
	addEndedCallerStep(t, db, store.Caller{Session: passSession}, "green")
	m := NewManager(Config{Store: db})
	m.quiet[passSession] = struct{}{}
	c := &Goals{DB: db, Manager: m}
	var sent passDeliveries
	sender := newPassSender(t, &sent, db)
	sender.deliver = m.Deliver
	pass := stepEndPass(sender, db)
	pass.Goals = func() *Goals { return c }
	for range 2 {
		passStep(t, pass)
	}
	batch, single := count.Reads("PriorStepWrites"), count.Reads("WakeReceipt")
	if batch != 0 || single != 0 || eventMarked(t, db, passSession) {
		t.Fatalf("quiet session scanned receipts %d/%d or consumed its end", batch, single)
	}
	m.allowGoal(passSession)
	pass.Sender = newPassSender(t, &sent, db)
	passStep(t, pass)
	if len(sent.deliver) != 1 || !eventMarked(t, db, passSession) {
		t.Fatalf("after owner returned: %v", sent.deliver)
	}
}
