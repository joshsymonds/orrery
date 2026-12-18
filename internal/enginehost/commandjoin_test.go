package enginehost

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/gates"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

const sealedRoot = "/nix/store/00000000000000000000000000000000-fixture"

func joinFixture(t *testing.T) (commandStartFixture, []string) {
	t.Helper()
	f := newCommandStartFixture(t, stepGatePoolsText(gates.DefaultPool))
	argv := []string{sealedRoot + "/bin/env", "-i", "-C", sealedRoot, sealedRoot + "/bin/check"}
	policy, err := json.Marshal(
		[]map[string]any{{"host": commandStartHost, "directory": f.dir, "argv": argv, "effects": "pure-streams-v1"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	f.runs.cfg.Environ = append(f.runs.cfg.Environ, "ORRERY_SEALED_COMMANDS="+string(policy))
	f.runs.launchRun = func(_ context.Context, r store.CommandRun) error {
		f.calls.Add(1)
		select {
		case f.launched <- r:
		default:
		}
		return nil
	}
	return f, argv
}

func TestCommandJoinConcurrent(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	ctx := t.Context()
	var ids [6]string
	var group sync.WaitGroup
	for i := range ids {
		group.Go(func() {
			id, err := f.runs.Start(ctx, commandStartStep, argv, time.Minute, f.dir)
			if err != nil {
				t.Error(err)
			}
			ids[i] = id
		})
	}
	group.Wait()
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			t.Fatal(ids)
		}
		seen[id] = true
	}
	open, err := f.store.OpenCommandRuns(ctx)
	if err != nil || len(open) != 1 {
		t.Fatalf("physical runs %d, want one: %v", len(open), err)
	}
	if seen[commandRunID(open[0].ID)] {
		t.Fatal("physical id issued to consumer")
	}
}

func TestCommandJoinStopOwner(t *testing.T) {
	t.Parallel()
	f, s, id := asyncFixture(t)
	req := connect.NewRequest(&v1.StopCommandRequest{Id: id, Reason: "foreign stop"})
	req.Header().Set(protocol.HeaderSession, "other")
	if _, err := s.StopCommand(t.Context(), req); connect.CodeOf(err) != connect.CodeNotFound {
		t.Fatalf("foreign stop: %v", err)
	}
	if open, err := f.store.OpenCommandRuns(t.Context()); err != nil || len(open) != 1 {
		t.Fatal(open, err)
	}
}

func TestCommandJoinSubscribers(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	ctx := t.Context()
	s := commandService{runs: f.runs}
	for _, id := range []string{"one", "two"} {
		if err := f.store.ApplyEngine(
			ctx,
			[]store.EngineOp{store.EngineAdd{ID: id, Dir: f.dir, Host: commandStartHost, State: "working"}},
			commandStartTime(),
		); err != nil {
			t.Fatal(err)
		}
	}
	start := func(session string) string {
		t.Helper()
		req := connect.NewRequest(
			&v1.StartCommandRequest{Run: &v1.RunCommandRequest{Argv: argv, Limit: 90, Dir: f.dir}},
		)
		req.Header().Set(protocol.HeaderSession, session)
		resp, err := s.StartCommand(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		return resp.Msg.GetId()
	}
	first := start("one")
	physical := <-f.launched
	second := start("two")
	producer := commandRunID(physical.ID)
	for _, id := range []string{producer, second} {
		if _, err := s.ReadCommand(ctx, commandRead(id, "one", false)); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("read %s: %v", id, err)
		}
		req := connect.NewRequest(&v1.StopCommandRequest{Id: id})
		req.Header().Set(protocol.HeaderSession, "one")
		if _, err := s.StopCommand(ctx, req); connect.CodeOf(err) != connect.CodeNotFound {
			t.Fatalf("stop %s: %v", id, err)
		}
	}
	req := connect.NewRequest(&v1.StopCommandRequest{Id: first, Reason: "done"})
	req.Header().Set(protocol.HeaderSession, "one")
	if _, err := s.StopCommand(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RecordCommandEnd(
		ctx,
		physical.ID,
		store.CommandEnd{State: "exited", Exit: 7, Stdout: []byte("hi"), Ended: commandStartTime()},
	); err != nil {
		t.Fatal(err)
	}
	for id, session := range map[string]string{first: "one", second: "two"} {
		r, err := s.ReadCommand(ctx, commandRead(id, session, false))
		if err != nil {
			t.Fatal(err)
		}
		if id == first && (r.Msg.GetState() != commandStopped || r.Msg.GetStdout() != "" || r.Msg.Accounting != nil) {
			t.Fatal(r.Msg)
		}
		if id == second && (r.Msg.GetExit() != 7 || r.Msg.GetStdout() != "hi") {
			t.Fatal(r.Msg)
		}
	}
	if due, err := f.store.OwedWork(ctx); err != nil || len(due) != 2 {
		t.Fatal(due, err)
	}
	if f.calls.Load() != 1 {
		t.Fatal(f.calls.Load())
	}
}

func TestCommandJoinRecovery(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for range 2 {
		if _, err := f.runs.Start(ctx, commandStartStep, argv, time.Minute, f.dir); err != nil {
			t.Fatal(err)
		}
	}
	physical := <-f.launched
	open, err := f.store.OpenCommandRuns(ctx)
	if err != nil || len(open) != 1 {
		t.Fatal(open, err)
	}
	if err := f.runs.checkCommandAction(ctx, open[0]); err != nil {
		t.Fatal(err)
	}
	restored := NewCommandRuns(f.runs.cfg)
	restored.cfg.Environ = nil
	if err := restored.checkCommandAction(ctx, open[0]); err == nil {
		t.Fatal("queued producer survived revoked policy")
	}
	subs, err := f.store.OpenStepCommands(ctx, commandStartStep)
	if err != nil || len(subs) != 2 {
		t.Fatal(subs, err)
	}
	if err := f.store.RecordCommandLaunch(
		ctx,
		physical.ID,
		commandStartHost,
		"grant",
		"",
		commandStartTime(),
	); err != nil {
		t.Fatal(err)
	}
	if err := restored.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	for _, sub := range subs {
		got, err := restored.waitCommand(ctx, sub.ID)
		if err != nil || got.End.State != commandLost {
			t.Fatal(got, err)
		}
	}
}

func TestCommandJoinScope(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	ctx := t.Context()
	if _, err := f.runs.Start(ctx, commandStartStep, argv, time.Minute, f.dir); err != nil {
		t.Fatal(err)
	}
	r := <-f.launched
	for _, change := range []func(*store.CommandRun){
		func(x *store.CommandRun) { x.Host = "another" },
		func(x *store.CommandRun) { x.Dir += "/elsewhere" },
		func(x *store.CommandRun) { x.Repository += "other" },
		func(x *store.CommandRun) { x.Limit++ },
		func(x *store.CommandRun) { x.Argv = []string{"other"} },
		func(x *store.CommandRun) { x.Run = append([]string{"scripts/in-devenv", "-c"}, x.Run...) },
	} {
		other := r
		change(&other)
		if key, err := f.runs.commandAction(ctx, other); err != nil || key == r.Action {
			t.Fatal("joined different inputs", err)
		}
	}
	for range 2 {
		if _, err := f.runs.Start(
			ctx,
			commandStartStep,
			[]string{"/bin/echo", "hello"},
			time.Minute,
			f.dir,
		); err != nil {
			t.Fatal(err)
		}
	}
	if open, err := f.store.OpenCommandRuns(ctx); err != nil || len(open) != 3 {
		t.Fatal(open, err)
	}
}

func TestCommandJoinWithdrawal(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	queued := make(chan int64, 2)
	f.runs.cfg.Pools = &commandWaitPools{release: make(chan struct{})}
	f.runs.cfg.GateStateDir = gateShortStateDir(t)
	f.runs.cfg.observe = func(id int64, e CommandEvent) {
		if e.Queued != nil || e.Ended != nil {
			queued <- id
		}
	}
	f.runs.launchRun = f.runs.launch
	start := func() string {
		t.Helper()
		id, err := f.runs.Start(ctx, commandStartStep, argv, time.Minute, f.dir)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	first := start()
	var id int64
	select {
	case id = <-queued:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	second := start()
	if err := f.runs.stopCaller(ctx, commandStartStep, first, "withdraw"); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.CommandRunByID(ctx, id)
	if err != nil || got.State != store.CommandQueued || got.Fenced {
		t.Fatal(got, err)
	}
	if err := f.runs.stopCaller(ctx, commandStartStep, second, "withdraw"); err != nil {
		t.Fatal(err)
	}
	got, err = f.store.CommandRunByID(ctx, id)
	if err != nil || got.End.State != commandStopped || !got.Fenced {
		t.Fatal(got, err)
	}
}

func TestCommandJoinRequiresLiteralSubmission(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	r := store.CommandRun{Dir: f.dir, Host: commandStartHost, Caller: commandStartStep, Argv: argv[4:], Run: argv}
	if key, err := f.runs.commandAction(t.Context(), r); err != nil || key != "" {
		t.Fatal("project supplied the audited prefix", err)
	}
}

func TestCommandJoinWatchOffsets(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	id, err := f.runs.Start(ctx, commandStartStep, argv, time.Minute, f.dir)
	if err != nil {
		t.Fatal(err)
	}
	physical := <-f.launched
	if err := f.store.RecordCommandEnd(
		ctx,
		physical.ID,
		store.CommandEnd{State: commandExited, Stdout: []byte("hello"), Ended: commandStartTime()},
	); err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(ServeConfig{CommandRuns: f.runs})
	for _, caller := range []string{commandStartStep, "other", ""} {
		client := commandServedClient(t, handler, caller)
		stream, err := client.WatchCommand(ctx, connect.NewRequest(&v1.WatchCommandRequest{Id: id, StdoutOffset: 2}))
		if err != nil {
			t.Fatal(err)
		}
		if caller != commandStartStep {
			if stream.Receive() || connect.CodeOf(stream.Err()) != connect.CodeNotFound {
				t.Fatal("foreign stream", stream.Err())
			}
			continue
		}
		if !stream.Receive() || string(stream.Msg().GetOutput().GetData()) != "llo" || !stream.Receive() ||
			stream.Msg().GetEnded() == nil ||
			stream.Receive() ||
			stream.Err() != nil {
			t.Fatal("bad resumed stream", stream.Err())
		}
	}
}

func TestCommandJoinLegacyWatch(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	client := commandServedClient(t, NewHandler(ServeConfig{CommandRuns: f.runs}), "")
	req := connect.NewRequest(&v1.RunCommandRequest{Dir: f.dir, Limit: 10, Argv: argv})
	req.Header().Set(protocol.HeaderSession, commandStartStep)
	res, err := client.RunCommand(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	physical := <-f.launched
	if err := f.store.RecordCommandEnd(
		ctx,
		physical.ID,
		store.CommandEnd{State: commandExited, Ended: commandStartTime()},
	); err != nil {
		t.Fatal(err)
	}
	stream, err := client.WatchCommand(ctx, connect.NewRequest(&v1.WatchCommandRequest{Id: res.Msg.GetId()}))
	if err != nil {
		t.Fatal(err)
	}
	if !stream.Receive() || stream.Msg().GetEnded() == nil {
		t.Fatal("legacy watch rejected", stream.Err())
	}
	if physical.Action != "" {
		t.Fatal("legacy request was shared")
	}
}

func TestCommandJoinDemandWake(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	ctx := t.Context()
	var wakes []grants.WardenWake
	f.runs.cfg.Wake = func(_ context.Context, w grants.WardenWake) { wakes = append(wakes, w) }
	id, err := f.runs.Start(ctx, commandStartStep, argv, time.Minute, f.dir)
	if err != nil {
		t.Fatal(err)
	}
	r := <-f.launched
	w := FleetWarden{cfg: FleetWardenConfig{Store: f.store}}
	offers := []grants.MemberOffer{{Kind: grants.KindCommand, RequestID: commandRunID(r.ID)}}
	w.commandDemand(ctx, offers)
	if offers[0].Subscribers != 1 || offers[0].DemandSince == nil {
		t.Fatal(offers)
	}
	if err := f.store.AdmitCommand(ctx, r.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.runs.stopCaller(ctx, commandStartStep, id, "left"); err != nil {
			t.Fatal(err)
		}
	}
	row, readErr := ownCommand(ctx, f.store, commandStartStep, id)
	if readErr != nil || !strings.Contains(row.End.Reason, "shared execution may continue") {
		t.Fatal(row.End.Reason, readErr)
	}
	if len(wakes) != 1 || wakes[0].Host != commandStartHost {
		t.Fatal(wakes)
	}
	if open, err := f.store.OpenCommandRuns(ctx); err != nil || len(open) != 1 || open[0].Fenced {
		t.Fatal(open, err)
	}
}

func TestCommandDeclarationKey(t *testing.T) {
	t.Parallel()
	f, argv := joinFixture(t)
	d := sealedCommand{Host: commandStartHost, Directory: f.dir, Argv: argv, Effects: "pure-streams-v1"}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	r := store.CommandRun{Host: d.Host, Dir: d.Directory, Argv: argv, Limit: time.Minute}
	a, err := d.actionKey(r, "one")
	if err != nil || !strings.Contains(a, sealedDigest(raw)) || strings.Contains(a, "OUTCOME_SUCCEEDED") {
		t.Fatalf("expected declaration digest, got %q %v", a, err)
	}
	r.Limit++
	b, err := d.actionKey(r, "one")
	if err != nil || a == b {
		t.Fatal("different limits shared", err)
	}
}

func TestCommandCheckCannotFallBack(t *testing.T) {
	t.Parallel()
	f, _ := joinFixture(t)
	for _, name := range []string{"check", "task-check"} {
		_, err := f.runs.Start(
			t.Context(),
			commandStartStep,
			[]string{"orrery", name, "unknown", "check", strings.Repeat("a", 40)},
			time.Minute,
			f.dir,
		)
		if err == nil {
			t.Fatal("unbound reviewed request dispatched as a shell command")
		}
	}
}

func TestMemberCommandDemandBatch(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	option, counter := storetest.Counting()
	st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"), option)
	w := FleetWarden{cfg: FleetWardenConfig{Store: st}}
	start := time.Unix(100, 0)
	reserve := func(action string, elapsed time.Duration) string {
		t.Helper()
		run, err := st.ReserveCommand(ctx, store.CommandRun{
			Caller: "caller", Action: action, Created: start.Add(elapsed), State: store.CommandQueued,
			Argv: []string{"check"}, Run: []string{"check"}, Limit: time.Minute,
		})
		if err != nil {
			t.Fatal(err)
		}
		return commandRunID(run.Physical)
	}
	a := reserve("a", 0)
	b := reserve("b", time.Second)
	reserve("a", time.Minute)
	offers := []grants.MemberOffer{
		{RequestID: a}, {RequestID: "invalid", Kind: grants.KindCommand},
		{RequestID: b, Kind: grants.KindCommand}, {RequestID: a, Kind: grants.KindCommand},
		{RequestID: b, Kind: grants.KindCommand},
	}
	w.commandDemand(ctx, offers[:2])
	if counter.Reads("CommandDemands")+counter.Reads("CommandDemand") != 0 {
		t.Fatal("queried demand without eligible commands")
	}
	w.commandDemand(ctx, offers)
	if counter.Reads("CommandDemands") != 1 || counter.Reads("CommandDemand") != 0 {
		t.Errorf("demand reads: %d batched, %d individual",
			counter.Reads("CommandDemands"), counter.Reads("CommandDemand"))
	}
	for i, want := range []int64{0, 0, 1, 2, 1} {
		got := offers[i]
		since := start
		if got.RequestID == b {
			since = start.Add(time.Second)
		}
		if got.Subscribers != want || (want == 0) != (got.DemandSince == nil) ||
			got.DemandSince != nil && !got.DemandSince.Equal(since) {
			t.Errorf("offer %d: %d subscribers since %v", i, got.Subscribers, got.DemandSince)
		}
	}
}
