package enginehost

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

// invented names of the work and the sessions of the pending-work pass tests.
const (
	passKind       = "invented-kind"
	passUnknown    = "unregistered-kind"
	passWork       = "work-alpha"
	passWorkOther  = "work-beta"
	passEvent      = "event-alpha"
	passEventOther = "event-beta"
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
	rows  []store.OwedWork
	marks map[passOwedKey]bool
}

// newFakeOwedStore returns a fakeOwedStore of rows with no marks.
func newFakeOwedStore(rows ...store.OwedWork) *fakeOwedStore {
	return &fakeOwedStore{rows: rows, marks: make(map[passOwedKey]bool)}
}

// OwedWork returns the rows whose event is not marked under their caller.
func (f *fakeOwedStore) OwedWork(context.Context) ([]store.OwedWork, error) {
	var owed []store.OwedWork
	for _, row := range f.rows {
		if !f.marks[passOwedKey{session: row.Caller.ID, event: row.Work.Event}] {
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

// fakeStepRows is an invented store of step rows, by id.
type fakeStepRows struct {
	rows map[string]store.StepRow
}

// Step returns the row with id, and an error matching store.ErrNoStep when there is none.
func (f fakeStepRows) Step(_ context.Context, id string) (store.StepRow, error) {
	row, ok := f.rows[id]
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

// passEndedRow returns an ended row of kind for work under session, owed to a caller of kind callerKind, whose event is
// event.
func passEndedRow(session, callerKind, kind, work, event string) store.OwedWork {
	return store.OwedWork{
		Work: store.PendingWork{
			Session: session, Kind: kind, Work: work, Event: event,
			Started: fixedClock().Add(-time.Minute), Ended: fixedClock(),
		},
		Caller: store.CallerSession{ID: session, Kind: callerKind, State: "idle"},
	}
}

// passInventedKind returns a WorkKind named passKind whose end block names the work it ends.
func passInventedKind() WorkKind {
	return WorkKind{
		Name: passKind,
		EndBlock: func(_ context.Context, work store.PendingWork) (string, error) {
			return "invented end of " + work.Work, nil
		},
	}
}

// TestPendingWorkRecordPassSendsEndOnceAndMarksIt checks that the end of an ended row of a registered kind is rendered
// with its kind, sent once to its conversation caller as a prompt whose id is its event, and marked under the caller.
func TestPendingWorkRecordPassSendsEndOnceAndMarksIt(t *testing.T) {
	rows := newFakeOwedStore(passEndedRow(passSession, store.KindEngine, passKind, passWork, passEvent))
	var sent passDeliveries
	pass := NewPendingWorkEvents(PendingWorkEventsConfig{
		Store: rows, Sender: newPassSender(t, &sent, rows), Kinds: []WorkKind{passInventedKind()},
	})

	if err := pass.Pass(t.Context()); err != nil {
		t.Fatalf("Pass: %v", err)
	}
	want := DeliverRequest{ID: passSession, Text: "invented end of " + passWork, PromptID: passEvent}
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
	rows := newFakeOwedStore(passEndedRow(passSession, store.KindEngine, passKind, passWork, passEvent))
	var sent passDeliveries
	pass := NewPendingWorkEvents(PendingWorkEventsConfig{
		Store: rows, Sender: newPassSender(t, &sent, rows), Kinds: []WorkKind{passInventedKind()},
	})
	if err := pass.Pass(t.Context()); err != nil {
		t.Fatalf("first Pass: %v", err)
	}

	if err := pass.Pass(t.Context()); err != nil {
		t.Fatalf("second Pass: %v", err)
	}
	if len(sent.deliver) != 1 {
		t.Errorf("deliveries after two passes = %d, want the one from the first pass", len(sent.deliver))
	}
	owed, err := rows.OwedWork(t.Context())
	if err != nil {
		t.Fatalf("OwedWork: %v", err)
	}
	if len(owed) != 0 {
		t.Errorf("owed work after two passes = %+v, want none", owed)
	}
}

// TestPendingWorkRecordPassUnregisteredKindStaysOwed checks that an ended row of a kind no WorkKind is registered under
// stays owed and sends nothing, that the pass's error names the kind, and that the pass still sends the registered row.
func TestPendingWorkRecordPassUnregisteredKindStaysOwed(t *testing.T) {
	unknown := passEndedRow(passSession, store.KindEngine, passUnknown, passWork, passEvent)
	registered := passEndedRow(passSession, store.KindEngine, passKind, passWorkOther, passEventOther)
	rows := newFakeOwedStore(unknown, registered)
	var sent passDeliveries
	pass := NewPendingWorkEvents(PendingWorkEventsConfig{
		Store: rows, Sender: newPassSender(t, &sent, rows), Kinds: []WorkKind{passInventedKind()},
	})

	err := pass.Pass(t.Context())
	if err == nil || !strings.Contains(err.Error(), passUnknown) {
		t.Fatalf("Pass error = %v, want an error naming kind %s", err, passUnknown)
	}
	if len(sent.deliver) != 1 || sent.deliver[0].PromptID != passEventOther {
		t.Errorf("deliveries = %+v, want only the registered row %s sent past the unregistered one",
			sent.deliver, passEventOther)
	}
	owed, owedErr := rows.OwedWork(t.Context())
	if owedErr != nil {
		t.Fatalf("OwedWork: %v", owedErr)
	}
	if len(owed) != 1 || owed[0].Work.Event != passEvent {
		t.Errorf("owed work = %+v, want the unregistered row alone", owed)
	}
}

// TestPendingWorkRecordPassStepKindRendersStepEnd checks that the end of a step, owed to its step caller, is sent to
// the caller as the step_end block of the step that StepWorkKind renders, through the step's prompt, and marked.
func TestPendingWorkRecordPassStepKindRendersStepEnd(t *testing.T) {
	steps := fakeStepRows{rows: map[string]store.StepRow{passStepWork: {
		ID:     passStepWork,
		Agent:  "implementer",
		Result: "all green",
		End:    "done",
		Status: "passed",
		Reason: "checks passed",
	}}}
	stepKind := StepWorkKind(steps)
	row := passEndedRow(passStepCaller, store.KindStep, stepKind.Name, passStepWork, stepEventPrefix+passStepWork)
	rows := newFakeOwedStore(row)
	var sent passDeliveries
	pass := NewPendingWorkEvents(PendingWorkEventsConfig{
		Store: rows, Sender: newPassSender(t, &sent, rows), Kinds: []WorkKind{stepKind},
	})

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
	if !rows.marks[passOwedKey{session: passStepCaller, event: stepEventPrefix + passStepWork}] {
		t.Errorf("step end %s is not marked under %s after its send", stepEventPrefix+passStepWork, passStepCaller)
	}
}
