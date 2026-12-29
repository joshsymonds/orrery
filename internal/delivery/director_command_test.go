package delivery

import (
	"context"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// Before command_end, a Design receipt and an ordinary session request could
// share an ID. Losing the Design reply must not change either binding on upgrade.
func TestDirectorCommandUpgradeReplay(t *testing.T) {
	for _, kind := range []string{"request", "plan"} {
		t.Run(kind, func(t *testing.T) {
			f, ctx, actor, q := directorCommandFixture(t)
			id := sessionCommandID(actor, q.OperationId)
			ordinary := &v1.RunCommandRequest{OperationId: q.OperationId, Argv: []string{"true"}}
			if kind == "plan" {
				dir := f.planDir(id)
				if err := holder.PrepareDir(dir); err != nil {
					t.Fatal(err)
				}
				p := sessionPlan{Request: ordinary, Attempt: &v1.CommandAttempt{Actor: actor}}
				if err := persist(filepath.Join(dir, planFile), p); err != nil {
					t.Fatal(err)
				}
			} else if _, err := f.runCommand(ctx, actor, f.host, t.TempDir(), ordinary); err != nil {
				t.Fatal(err)
			}
			first, err := f.commissionedCommand(ctx, commissionedRequest(actor, q))
			if err != nil {
				t.Fatal(err)
			}
			c := f.restarted()
			c.CommandPending = func(context.Context, string, string) error {
				t.Error("registered a new obligation on replay")
				return nil
			}
			got, err := c.RunCommand(ctx, commissionedRequest(actor, q))
			if err != nil || got.Msg.Execution != first.Msg.Execution || got.Msg.Phase != running {
				t.Fatalf("replay of %s: %v, %v", first.Msg.Execution, got, err)
			}
			q.Argv = []string{"app", "changed"}
			_, err = c.RunCommand(ctx, commissionedRequest(actor, q))
			if connect.CodeOf(err) != connect.CodeAlreadyExists {
				t.Fatalf("changed submission: %v", err)
			}
			if bound, failure := c.WakeCommandScope(ctx, actor, q.OperationId); failure != nil || bound {
				t.Fatalf("rebound ordinary operation: %v, %v", bound, failure)
			}
			checkCommandResult(t, c, actor, q.OperationId, pending, time.Time{})
			if len(f.state(t).Attempts) != 1 {
				t.Fatal("replay dispatched another attempt")
			}
		})
	}
}

// Reconnect with pending registrations, then commit unrelated notes and
// cancellations without Observations. No follower should reload the Design.
func TestDirectorCommandCommitReads(t *testing.T) {
	f, ctx, actor, q := directorCommandFixture(t)
	const count = 4
	for n := range count {
		q.OperationId = fmt.Sprintf("op-%d", n)
		if _, err := f.RunCommand(ctx, commissionedRequest(actor, q)); err != nil {
			t.Fatal(err)
		}
	}
	f.Controller = f.restarted()
	s := f.state(t)
	registered := make(chan struct{})
	var registrations atomic.Int32
	f.CommandPending = func(context.Context, string, string) error {
		if registrations.Add(1) == count {
			close(registered)
		}
		return nil
	}
	var kicks atomic.Int32
	f.CommandChanged = func() { kicks.Add(1) }
	ctx, cancel := context.WithCancel(ctx)
	f.resumeCommands(ctx)
	drained := make(chan struct{})
	go func() {
		f.Wait()
		close(drained)
	}()
	defer func() {
		cancel()
		<-drained
	}()
	guard, stop := waittest.Guard(t)
	defer stop()
	select {
	case <-registered:
	case <-guard:
		t.Fatal("command registrations stalled")
	}
	before := f.writes.Reads("GetDelivery")
	for n, a := range s.Attempts {
		s.gate.Lock()
		f.history(s, actor, fmt.Sprintf("note-%d", n), "note", "checking later", subject(designKind, s.id))
		err := f.save(ctx, s)
		if err == nil && n == count-1 {
			// Transfer retires the last pending operation without a kick.
			s.DirectorSession = "successor"
			err = f.save(ctx, s)
		} else if err == nil {
			cancelAttempt(a, stopped)
			err = f.withdrawn(ctx, s, a, "withdrawn before dispatch")
		}
		s.gate.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-drained:
	case <-guard:
		t.Fatal("command followers did not drain after Director transfer")
	}
	if got := kicks.Load(); got != count-1 {
		t.Fatalf("got %d completion kicks, want %d", got, count-1)
	}
	for _, a := range s.Attempts {
		if !exists(f.planDir(sessionCommandID(actor, a.Id)), "settled") {
			t.Fatalf("did not settle %s", a.Id)
		}
	}
	if reads := f.writes.Reads("GetDelivery") - before; reads != 0 {
		t.Fatalf("followers reloaded the Design %d times", reads)
	}
}
