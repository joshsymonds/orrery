package delivery

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"connectrpc.com/connect"

	"github.com/joshsymonds/vada/internal/enginehost"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/hostexec"
	"github.com/joshsymonds/vada/internal/store"
)

type inspectingSession struct {
	*enginehost.Manager
	start func(enginehost.StepSession)
}

func (p inspectingSession) StartStep(_ context.Context, step enginehost.StepSession) error {
	p.start(step)
	return nil
}

func TestInspectDuringLaunch(t *testing.T) {
	t.Parallel()
	for _, part := range []string{"work", attemptPart, pressurePart, "conflict"} {
		t.Run(part, func(t *testing.T) {
			f := newCheckFixture(t, "true")
			s := f.state(t)
			s.Changes[0].Commission.Owned = []string{"file"}
			s.assign(s.Changes[0], "correction")
			i := s.invocation(s.Changes[0].Engineer)
			s.Attempts = []*v1.CommandAttempt{{Id: "proof", Subject: i.Subject}}
			if err := f.save(t.Context(), s); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				f.inspectDuringLaunch(t, s, i, part)
			})
		})
	}
}

func (f *checkFixture) inspectDuringLaunch(t *testing.T, s *state, i *v1.Invocation, part string) {
	t.Helper()
	ctx := t.Context()
	conflict := part == "conflict"
	if conflict {
		part = "work"
	}
	req := &v1.InspectRequest{DesignId: s.id, Part: part, Id: "proof"}
	if part == "work" {
		req.Id = i.Id
	}
	read := make(chan error, 1)
	before := s.version
	session := inspectingSession{start: func(step enginehost.StepSession) {
		go func() {
			out, err := f.inspect(ctx, step.ID, req)
			if err == nil && out.Msg.Version != before+1 {
				t.Errorf("read version %d before launch committed", out.Msg.Version)
			}
			if err == nil && part == "work" {
				got := out.Msg.Design.Invocations[0]
				if got.State != running || got.Host != f.host || got.Workspace != step.Dir {
					t.Errorf("wrong launch: %v", got)
				}
			}
			read <- err
		}()
		synctest.Wait()
		if len(read) != 0 {
			t.Error("role inspection returned inside StartStep")
		}
		for _, actor := range []string{"", "engineer"} {
			out, err := f.inspect(ctx, actor, &v1.InspectRequest{DesignId: s.id})
			if err != nil || out.Msg.Version != before {
				t.Fatalf("unrelated inspection by %q: %v, %v", actor, out, err)
			}
		}
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		if _, err := f.inspect(canceled, step.ID, req); !errors.Is(err, context.Canceled) {
			t.Errorf("canceled inspection: %v", err)
		}
		if conflict {
			f.writes.Fail(func(store.Call) bool { return true }, store.ErrDeliveryConflict)
		}
	}}
	f.steps = enginehost.NewSteps(enginehost.StepsConfig{
		Host: f.host, Store: f.db, Hosts: hostexec.Map{f.host: hostexec.NewLocal()}, Sessions: session,
	})
	defer f.steps.Close()
	s.gate.Lock()
	err := f.launch(ctx, s, i)
	s.gate.Unlock()
	if conflict {
		if !errors.Is(err, store.ErrDeliveryConflict) || connect.CodeOf(<-read) != connect.CodePermissionDenied {
			t.Fatalf("expected a conflicting save and denied inspection, launch returned %v", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if failure := <-read; failure != nil {
		t.Fatalf("inspection after launch: %v", failure)
	}
}
