package enginehost

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

func asyncFixture(t *testing.T) (commandStartFixture, *commandService, string) {
	t.Helper()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	if err := f.store.ApplyEngine(
		t.Context(),
		[]store.EngineOp{
			store.EngineAdd{
				ID:    commandStartStep,
				Kind:  store.KindStep,
				Dir:   f.dir,
				Host:  commandStartHost,
				State: "working",
			},
		},
		commandStartTime(),
	); err != nil {
		t.Fatal(err)
	}
	s := &commandService{runs: f.runs}
	req := connect.NewRequest(
		&v1.StartCommandRequest{Run: &v1.RunCommandRequest{Argv: []string{"/bin/true"}, Limit: 90, Dir: f.dir}},
	)
	req.Header().Set(protocol.HeaderSession, commandStartStep)
	resp, err := s.StartCommand(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if got := <-f.launched; commandRunID(got.ID) != resp.Msg.GetId() {
		t.Fatal(got)
	}
	return f, s, resp.Msg.GetId()
}

func commandRead(id, caller string, wait bool) *connect.Request[v1.ReadCommandRequest] {
	req := connect.NewRequest(&v1.ReadCommandRequest{Id: id, Wait: wait})
	req.Header().Set(protocol.HeaderSession, caller)
	return req
}

func TestCommandAsyncAlreadyFinished(t *testing.T) {
	t.Parallel()
	f, s, id := asyncFixture(t)
	ctx := t.Context()
	if err := f.store.RecordCommandEnd(
		ctx,
		1,
		store.CommandEnd{State: commandExited, Exit: 7, Stdout: []byte("private"), Ended: commandStartTime()},
	); err != nil {
		t.Fatal(err)
	}
	for _, caller := range []string{"", "other"} {
		if _, err := s.ReadCommand(ctx, commandRead(id, caller, true)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("foreign wait: %v", err)
		}
	}
	if work, err := f.store.OpenWork(ctx, commandStartStep); err != nil || len(work) != 1 {
		t.Fatalf("lost end %v %v", work, err)
	}
	reply, err := s.ReadCommand(ctx, commandRead(id, commandStartStep, true))
	if err != nil || reply.Msg.GetExit() != 7 || strings.Contains(reply.Msg.GetStdout(), "private") {
		t.Fatalf("wait %v %v", reply, err)
	}
	if work, err := f.store.OpenWork(ctx, commandStartStep); err != nil || len(work) != 0 {
		t.Fatalf("duplicate wake %v %v", work, err)
	}
	result, err := s.ReadCommand(ctx, commandRead(id, commandStartStep, false))
	if err != nil || result.Msg.GetStdout() != "private" || f.calls.Load() != 1 {
		t.Fatalf("result %v %v", result, err)
	}
}

func TestCommandAsyncCancelWait(t *testing.T) {
	t.Parallel()
	f, s, id := asyncFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	f.runs.cfg.waitReady = cancel
	if _, err := s.ReadCommand(ctx, commandRead(id, commandStartStep, true)); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled wait, got %v", err)
	}
	reply, err := s.ReadCommand(t.Context(), commandRead(id, commandStartStep, false))
	if err != nil || reply.Msg.GetState() != store.CommandQueued || f.calls.Load() != 1 {
		t.Fatalf("read %v %v", reply, err)
	}
	end := store.CommandEnd{State: commandExited, Ended: commandStartTime()}
	if err := f.store.RecordCommandEnd(t.Context(), 1, end); err != nil {
		t.Fatal(err)
	}
	if due, err := f.store.OwedWork(t.Context()); err != nil || len(due) != 1 || due[0].Work.Work != id {
		t.Fatalf("missing completion after cancellation %v %v", due, err)
	}
}

func TestCommandAsyncCompletion(t *testing.T) {
	t.Parallel()
	f, s, id := asyncFixture(t)
	ctx := t.Context()
	if err := f.store.RecordCommandEnd(
		ctx,
		1,
		store.CommandEnd{State: commandNotRun, Reason: "private reason", Ended: commandStartTime()},
	); err != nil {
		t.Fatal(err)
	}
	var seen []DeliverRequest
	sender := NewCallerSender(
		CallerSenderConfig{Store: f.store, DeliverStep: func(_ context.Context, r DeliverRequest) error {
			seen = append(seen, r)
			return nil
		}},
	)
	pass := NewPendingWorkEvents(
		PendingWorkEventsConfig{Store: f.store, Sender: sender, Kinds: []WorkKind{CommandWorkKind(f.store)}},
	)
	release := f.store.HoldCommandEvent(commandStartStep, id)
	if err := pass.Pass(ctx); err != nil || len(seen) != 0 {
		t.Fatalf("event during wait %v %v", seen, err)
	}
	release()
	for range 2 {
		if err := pass.Pass(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != 1 || seen[0].ID != commandStartStep || seen[0].PromptID != "command:"+id ||
		!strings.Contains(seen[0].Text, "command_end") ||
		strings.Contains(seen[0].Text, "private") {
		t.Fatalf("events %v", seen)
	}
	res, err := s.ReadCommand(ctx, commandRead(id, commandStartStep, false))
	if err != nil || res.Msg.Exit != nil || res.Msg.GetReason() != "private reason" {
		t.Fatalf("refusal %v %v", res, err)
	}
}

func TestCommandAsyncPages(t *testing.T) {
	t.Parallel()
	f, s, id := asyncFixture(t)
	data := strings.Repeat("a", 10000) + "end"
	if err := f.store.RecordCommandEnd(
		t.Context(),
		1,
		store.CommandEnd{State: commandExited, Stdout: []byte(data), StdoutFrom: 100, Ended: commandStartTime()},
	); err != nil {
		t.Fatal(err)
	}
	req := commandRead(id, commandStartStep, false)
	reply, err := s.ReadCommand(t.Context(), req)
	if err != nil || len(reply.Msg.GetStdout()) >= len(data) || !strings.HasSuffix(reply.Msg.GetStdout(), "end") ||
		reply.Msg.GetStdoutTotal() != 10103 ||
		reply.Msg.Exit == nil {
		t.Fatalf("tail %v", err)
	}
	var offset int64
	req.Msg.Offset = &offset
	reply, err = s.ReadCommand(t.Context(), req)
	if err != nil || reply.Msg.GetStdoutFrom() != 100 || !strings.HasPrefix(data, reply.Msg.GetStdout()) ||
		reply.Msg.GetStdout() == "" {
		t.Fatalf("page %v", err)
	}
}

func TestCommandAsyncRestricted(t *testing.T) {
	t.Parallel()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	for _, step := range []store.StepAdd{
		{ID: "readonly", ReadOnly: true},
		{ID: "denied", Agents: `{"restricted":{"tools":["Read"]}}`},
		{ID: "explicit", Agents: `{"restricted":{"disallowedTools":["Bash"]}}`},
		{ID: "warden", Role: wardenStepRole},
	} {
		step.Agent = "restricted"
		step.Host = commandStartHost
		step.Prompt = "read"
		if err := f.store.ApplyEngine(t.Context(), []store.EngineOp{step}, commandStartTime()); err != nil {
			t.Fatal(err)
		}
		req := connect.NewRequest(
			&v1.StartCommandRequest{Run: &v1.RunCommandRequest{Dir: f.dir, Argv: []string{"/bin/true"}, Limit: 1}},
		)
		req.Header().Set(protocol.HeaderSession, step.ID)
		s := commandService{runs: f.runs}
		if _, err := s.StartCommand(t.Context(), req); connect.CodeOf(err) != connect.CodePermissionDenied {
			t.Fatalf("%s: %v", step.ID, err)
		}
	}
}

func TestCommandAsyncWaiting(t *testing.T) {
	t.Parallel()
	f, s, id := asyncFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	ready := make(chan struct{})
	f.runs.cfg.waitReady = sync.OnceFunc(func() { close(ready) })
	result := make(chan error, 1)
	go func() {
		reply, err := s.ReadCommand(ctx, commandRead(id, commandStartStep, true))
		if err == nil && reply.Msg.GetState() != commandStopped {
			err = errors.New("missing stop status")
		}
		result <- err
	}()
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case err := <-result:
		t.Fatalf("early wait result %v", err)
	case <-ready:
	}
	if err := f.store.RecordCommandEnd(
		ctx,
		1,
		store.CommandEnd{State: commandStopped, Ended: commandStartTime()},
	); err != nil {
		t.Fatal(err)
	}
	if due, err := f.store.OwedWork(ctx); err != nil || len(due) != 0 {
		t.Fatalf("event during wait %v %v", due, err)
	}
	f.runs.emit(1, CommandEvent{Ended: &CommandEnded{State: commandStopped}})
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if due, err := f.store.OpenWork(ctx, commandStartStep); err != nil || len(due) != 0 {
		t.Fatalf("duplicate after wait %v %v", due, err)
	}
}
