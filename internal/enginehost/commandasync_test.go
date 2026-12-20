package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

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

func TestCommandFailureContext(t *testing.T) {
	t.Parallel()
	f, s, id := asyncFixture(t)
	ctx := t.Context()
	prefix := "    setup_test.go:9: passing log\n--- PASS: TestSetup\n" + strings.Repeat("setup\n", 1000)
	tail := strings.Repeat("progress\n", 1000) + "FAIL\n"
	out := prefix + "--- FAIL: TestGreeting\n    got empty greeting\n" + tail
	const lintSetup = "running lint\n"
	errout := gateRedactTail(lintSetup+"x.go:5:8: invalid value "+gateStraddleToken+"\n"+tail, commandRunTail)
	end := store.CommandEnd{
		State: commandExited, Exit: 1, Ended: commandStartTime(),
		Stdout: []byte(out), StdoutFrom: 100, Stderr: []byte(errout),
	}
	if err := f.store.RecordCommandEnd(ctx, 1, end); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReadCommand(ctx, commandRead(id, "other", false)); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign result: %v", err)
	}
	wait, err := s.ReadCommand(ctx, commandRead(id, commandStartStep, true))
	if err != nil || wait.Msg.GetReason() != "" || wait.Msg.GetStdout() != "" || wait.Msg.GetStderr() != "" {
		t.Fatalf("wait leaked output: %v %v", wait, err)
	}
	req := commandRead(id, commandStartStep, false)
	res, err := s.ReadCommand(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	got := res.Msg
	if got.GetStdout() != out[len(out)-4096:] || got.GetStderr() != errout[len(errout)-4096:] ||
		got.GetStdoutFrom() != int64(len(out)+100-4096) || got.GetStderrTotal() != int64(len(errout)) ||
		got.GetAccounting() == nil || got.GetExit() != 1 {
		t.Fatal("failure context displaced the original pages, exit or accounting")
	}
	if strings.Contains(got.GetReason(), gateStraddleToken) {
		t.Fatal("failure context leaked a credential")
	}
	if strings.Contains(got.GetReason(), "passing log") {
		t.Errorf("preview chose a passing test: %q", got.GetReason())
	}
	match := int64(len(prefix) + 100)
	for _, want := range []string{"Last stdout match", fmt.Sprintf("command_result offset %d)", match),
		"TestGreeting", "got empty greeting", "Last stderr match",
		fmt.Sprintf("command_result offset %d)", len(lintSetup)), "invalid value [redacted]"} {
		if !strings.Contains(got.GetReason(), want) {
			t.Errorf("default result lacks %q in %q", want, got.GetReason())
		}
	}
	for _, offset := range []int64{0, match} {
		req.Msg.Offset = &offset
		page, err := s.ReadCommand(ctx, req)
		first := max(offset, 100)
		if err != nil || page.Msg.GetReason() != "" || page.Msg.GetStdoutFrom() != first ||
			page.Msg.GetStdout() != out[first-100:first-100+4096] {
			t.Fatalf("explicit offset %d: changed page or repeated context, %v", offset, err)
		}
	}
}

func TestCommandFailureContextBounds(t *testing.T) {
	t.Parallel()
	run := store.CommandRun{State: store.CommandEnded, End: store.CommandEnd{
		State:      commandLimit,
		Reason:     "timed out",
		StdoutFrom: 37,
		Stdout: []byte(
			"panic: custom failure\xff" + strings.Repeat("x", commandRunTail-len("panic: custom failure\xff")),
		),
		Stderr:     []byte("last message"),
		StderrFrom: 100,
	}}
	reply, err := commandSummary(run, &v1.ReadCommandRequest{})
	if err != nil {
		t.Fatal(err)
	}
	reason := reply.GetReason()
	if !strings.HasPrefix(reason, run.End.Reason) || !strings.Contains(reason, "offset 37") ||
		!strings.Contains(reason, "custom failure") || !strings.Contains(reason, "before byte 100 was not retained") ||
		!utf8.ValidString(reason) || len(reason) >= 4096 {
		t.Fatalf("missing or unbounded match, %d bytes", len(reason))
	}
	run.End.State = commandExited
	reply, err = commandSummary(run, &v1.ReadCommandRequest{})
	if err != nil || reply.GetReason() != run.End.Reason {
		t.Fatalf("successful result changed: %v", err)
	}
}

func TestCommandFailureContextNoEarlierMatch(t *testing.T) {
	t.Parallel()
	run := store.CommandRun{State: store.CommandEnded, End: store.CommandEnd{
		State: commandExited, Exit: 1, StdoutFrom: 37,
		Stdout: []byte(strings.Repeat("setup\n", 1000) + "FAIL\n"),
	}}
	reply, err := commandSummary(run, &v1.ReadCommandRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if got := reply.GetReason(); got != "No earlier stdout match (command_result offset 37)." ||
		!strings.HasSuffix(reply.GetStdout(), "FAIL\n") {
		t.Fatalf("expected a paging hint without an excerpt, got %q", got)
	}
}

func TestCommandFailureContextPageBoundary(t *testing.T) {
	t.Parallel()
	const prefix = "setup\n"
	data := []byte(prefix + "panic: stopped\nFAIL\n")
	if got := commandDiagnosticOffset(data, int64(len(prefix))); got != -1 {
		t.Fatalf("matched a line on the page at %d", got)
	}
	if got := commandDiagnosticOffset(data, int64(len(prefix)+1)); got != len(prefix) {
		t.Fatalf("split diagnostic at %d, want %d", got, len(prefix))
	}
}

// A read-only verifier cannot use command_start. It can page its own
// permitted streaming check by the id printed by the CLI.
func TestVerifierCommandResult(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	step := store.StepAdd{
		ID: "verify", Agent: "verifier", Role: "task-verifier", ReadOnly: true,
		Host: commandStartHost, Prompt: "verify the finding",
	}
	if err := f.store.ApplyEngine(ctx, []store.EngineOp{step}, commandStartTime()); err != nil {
		t.Fatal(err)
	}
	s := commandService{runs: f.runs}
	req := connect.NewRequest(&v1.RunCommandRequest{Dir: f.dir, Argv: []string{"/bin/true"}, Limit: 1})
	req.Header().Set(protocol.HeaderSession, step.ID)
	req.Header().Set(protocol.HeaderCommandWatch, protocol.HeaderSession)
	resp, err := s.RunCommand(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	run := <-f.launched
	end := store.CommandEnd{
		State: commandExited, Exit: 1, Ended: commandStartTime(),
		Stdout: []byte("FAIL\n" + strings.Repeat("progress\n", 1000)),
	}
	if err := f.store.RecordCommandEnd(ctx, run.ID, end); err != nil {
		t.Fatal(err)
	}
	read := commandRead(resp.Msg.GetId(), step.ID, false)
	read.Msg.Offset = new(int64)
	page, err := s.ReadCommand(ctx, read)
	if err != nil || !strings.HasPrefix(page.Msg.GetStdout(), "FAIL\n") || f.calls.Load() != 1 {
		t.Fatalf("reading the original check: %v", err)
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
