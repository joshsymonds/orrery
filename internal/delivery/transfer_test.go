package delivery

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/store"
)

// Interleave a real controller decision at the remote Git boundary without
// relying on a slow machine, sleeps, or the scheduler choosing a goroutine.
type pausedTransferHost struct {
	hostexec.Host
	onTransfer func()
	interrupt  bool
}

func (h *pausedTransferHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if run := h.onTransfer; run != nil {
		h.onTransfer = nil
		run()
	}
	if h.interrupt {
		return nil, errors.New("interrupted transfer")
	}
	return h.Host.Git(ctx, call)
}

func TestControlDuringRemoteTransfer(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"placement", "return", "notice", "cleanup"} {
		t.Run(phase, func(t *testing.T) {
			f := newCheckFixture(t, "true")
			ctx := t.Context()
			s := f.state(t)
			s.Placement = &v1.DesignPlacement{Host: "build", Status: placementSelected}
			s.Candidates, s.Reviews, s.Invocations = nil, nil, nil
			s.record.ChecksRetired = true
			ch := s.Changes[0]
			ch.Candidate = ""
			ch.Commission.Owned = []string{"file"}
			s.assign(ch, "correction")
			i := s.invocation(ch.Engineer)
			h := &pausedTransferHost{Host: hostexec.NewLocal(), interrupt: phase != "placement"}
			f.steps = enginehost.NewSteps(enginehost.StepsConfig{
				Host: f.host, Store: f.db, Hosts: hostexec.Map{"build": h},
			})
			if phase == "placement" {
				s.agreement().AuthorizeWork = true
			} else {
				i.Host, i.Workspace, i.State = "build", f.roleDir(s, i), running
				ops := []store.EngineOp{store.StepAdd{ID: i.Id, Host: i.Host, Workspace: i.Workspace,
					Agent: "engineer", Prompt: "work", Revision: i.Base, ReadOnly: phase == "cleanup"}}
				if phase == "return" || phase == "cleanup" {
					ops = append(ops, store.StepEnd{ID: i.Id, End: "stopped"})
				} else {
					ch.Commission.Integrates = []string{"input"}
					s.Changes = append(
						s.Changes,
						&v1.Change{Commission: &v1.Commission{Id: "input"}, Generation: s.Generation, Revision: i.Base},
					)
					s.notify(i.Id, "input", "contribution")
				}
				if err := f.db.ApplyEngine(ctx, ops, f.now()); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.save(ctx, s); err != nil {
				t.Fatal(err)
			}
			h.onTransfer = func() { f.pauseDuringTransfer(t, s) }
			err := f.reconcile(ctx, s.id)
			if h.onTransfer != nil {
				t.Fatalf("did not reach remote Git: %v, %v", err, f.state(t).Design)
			}
			if err != nil {
				t.Fatal(err)
			}
			if phase == "placement" {
				if err := validateRoleHead(ctx, localSource(f.roleDir(s, i)), i.Base); err != nil {
					t.Fatalf("expected completed checkout: %v", err)
				}
				if _, err := f.db.Step(ctx, i.Id); !errors.Is(err, store.ErrNoStep) {
					t.Fatalf("launch after pause: %v", err)
				}
			}
			got := f.state(t)
			wantState, wantPlacement := i.State, placementSelected
			if phase == "cleanup" {
				// Cleanup only runs after the return has been committed.
				wantState, wantPlacement = ended, "started"
			}
			if got.Execution != paused || got.Placement.Status != wantPlacement ||
				got.invocation(i.Id).State != wantState {
				t.Fatalf("stale transfer applied after pause: %v", got.Design)
			}
			for _, n := range got.Notices {
				if n.DeliveredTo != "" {
					t.Fatal("delivered stale notice", n)
				}
			}
		})
	}
}

func (f *checkFixture) pauseDuringTransfer(t *testing.T, s *state) {
	t.Helper()
	ctx := t.Context()
	if !s.gate.TryLock() {
		t.Fatal("remote Git blocked inspection and owner decisions")
	}
	s.gate.Unlock()
	if _, err := f.inspect(ctx, "", &v1.InspectRequest{DesignId: s.id, Part: "index"}); err != nil {
		t.Fatal(err)
	}
	req := &v1.ControlRequest{
		DesignId:    s.id,
		Generation:  s.Generation,
		OperationId: "pause",
		Action:      &v1.ControlRequest_Execution{Execution: paused},
	}
	out := new(v1.ControlResponse)
	if err := f.write(
		ctx,
		owner,
		req,
		out,
		func(current *state) error { return f.control(ctx, current, req, out) },
	); err != nil {
		t.Fatal(err)
	}
}

// A writer can take time to validate a command. Inspection must still see
// the last complete Design, including the history for that exact version.
func TestInspectDuringDecision(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	s.gate.Lock()
	done := make(chan error, 1)
	go func() {
		out, err := f.inspect(t.Context(), "", &v1.InspectRequest{DesignId: s.id, Part: "index"})
		if err == nil && (out.Msg.Version != s.version || out.Msg.Design.Generation != s.Generation) {
			err = errors.New("inspection did not return the committed version")
		}
		done <- err
	}()
	select {
	case err := <-done:
		s.gate.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		s.gate.Unlock()
		<-done
		t.Fatal("inspection waited on an uncommitted decision")
	}
}

// A lost commit acknowledgement cannot authorize a launch from the old
// snapshot, even when a subsequent read shows that the write rolled back.
func TestUncertainDecisionDuringTransfer(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	gate := s.gate
	gate.Lock()
	defer gate.Unlock()
	err := s.transfer(true, func() error {
		gate.Lock()
		defer gate.Unlock()
		decision := f.state(t)
		decision.Execution = paused
		f.writes.Fail(func(store.Call) bool { return true }, store.ErrCommitUnknown)
		if failure := f.save(t.Context(), decision); !errors.Is(failure, store.ErrCommitUnknown) {
			t.Fatalf("expected uncertain commit, got %v", failure)
		}
		return nil
	})
	if !errors.Is(err, errTransferSuperseded) {
		t.Fatalf("continued from a snapshot after an uncertain pause: %v", err)
	}
}

func TestAwaitAfterCancelIgnoresEarlierWaitingStatus(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	a := &v1.CommandAttempt{
		Id: "cmd", Subject: subject(changeKind, "render"),
		Status: status(waiting, "no capacity", "cmd", 1),
	}
	s.Attempts = append(s.Attempts, a)
	read := func(await bool) error {
		_, err := f.executionView(t.Context(), s, "", &v1.InspectRequest{Part: attemptPart, Id: a.Id, Await: await})
		return err
	}
	if err := read(true); err != nil {
		t.Fatal("a current placement hold should be visible", err)
	}
	cancelAttempt(a, stopped)
	if err := read(false); err != nil {
		t.Fatal("read during cancellation", err)
	}
	if err := read(true); !errors.Is(err, errAwait) {
		t.Fatalf("await returned the pre-cancellation hold: %v", err)
	}
	assess(a.Status, stopped, "canceled", a.Id, 2)
	a.Ended = 2
	if err := read(true); err != nil {
		t.Fatal("await after cancellation", err)
	}
}
