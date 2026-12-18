package enginehost

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

// Observe exactly when the real broker has finished applying each answer.
type observedMemberBroker struct {
	*grants.Broker
	applied chan error
}

func (b observedMemberBroker) DecideMembers(ctx context.Context, decisions []grants.MemberDecision) error {
	err := b.Broker.DecideMembers(ctx, decisions)
	b.applied <- err
	return err
}

func TestMemberAdmissionDuringProof(t *testing.T) {
	ctx := t.Context()
	count, calls := storetest.Counting()
	st, _ := openStore(t, count)
	f, broker := proofWithBroker(t, grants.Config{
		Store: st, Hosts: map[string]grants.HostProcesses{commandHostName: nil}, MemberAdmission: true,
	})
	f.release = make(chan struct{})
	work := f.work("overlap")
	result := make(chan physicalResult, 1)
	go func() { result <- f.execute(ctx, work) }()
	select {
	case early := <-result:
		t.Fatalf("proof ended before launch: %v", early.err)
	case <-f.started:
	}
	defer func() {
		close(f.release)
		r := <-result
		if r.err != nil || r.record.GetObservation() == nil || f.calls.Load() != 1 {
			t.Errorf("proof launches=%d observation=%v err=%v", f.calls.Load(), r.record, r.err)
		}
	}()
	placement, err := f.SavedPlacement(ctx, work.Fence)
	if err != nil || placement.Broker == nil || len(placement.Broker.Members) != 1 {
		t.Fatalf("proof placement %+v, %v", placement, err)
	}
	spare := "m2"
	if placement.Broker.Members[0].Name == spare {
		spare = "m1"
	}
	t.Logf("proof request=%s grant=%s attempt=%s spare=%s", work.Source.RequestID, placement.Broker.Grant,
		placement.Current.GetAttemptId(), spare)
	if err := broker.Hold(ctx, "origin", spare); err != nil {
		t.Fatal(err)
	}

	events := make(chan commandObserved, 16)
	runs := NewCommandRuns(CommandRunsConfig{
		Store: st, Pools: broker, Hosts: hostexec.Map{commandHostName: hostexec.NewLocal()},
		GateStateDir: gateShortStateDir(t), Environ: f.executor.Captures.captures.environ,
		observe: func(id int64, ev CommandEvent) { events <- commandObserved{id: id, ev: ev} },
	})
	// Attach the wake listener after both submissions to get a single batch.
	old := submitMemberCommand(t, runs, events, "withdrawn")
	interactive := submitMemberCommand(t, runs, events, "interactive")
	queued := time.Now()
	exerciseMemberReviews(t, broker, runs, events, old, interactive)
	approved := time.Now()
	status := broker.Status()
	if len(status.Pools) != 1 || len(status.Pools[0].Waiters) != 1 ||
		status.Pools[0].Waiters[0].Reason != grants.WaitMembers ||
		status.Pools[0].Waiters[0].CommandID != interactive ||
		len(status.Holds) != 1 {
		t.Fatalf("expected hold after approval: %+v", status)
	}
	for _, id := range []string{old, interactive} {
		if key, _, err := st.LastAttempt(ctx, id); err != nil || key.AttemptID != "" {
			t.Fatalf("premature attempt %+v, %v", key, err)
		}
	}
	t.Logf("request=%s wait=%s held=%s", interactive, status.Pools[0].Waiters[0].Reason, spare)
	t.Logf("queue notification to approval=%v", approved.Sub(queued))
	free := time.Now()
	if err := broker.Free(ctx, "origin", spare); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-events:
		t.Logf("free to running=%v", time.Since(free))
		checkMemberExecution(t, st, events, interactive, e)
	case <-time.After(3 * time.Second):
		t.Fatalf("no launch after free: %+v", broker.Status())
	}
	if _, ok := broker.GrantedRun(placement.Broker.Grant); !ok {
		t.Fatal("proof no longer running")
	}
	batch, individual := calls.Reads("CommandDemands"), calls.Reads("CommandDemand")
	t.Logf("demand reads batch=%d individual=%d ruling history=%d", batch, individual, calls.Reads("ListRunRulings"))
	if batch != 3 || individual != 0 {
		t.Fatal("expected one grouped demand read per step")
	}
}

func submitMemberCommand(t *testing.T, runs *CommandRuns, events <-chan commandObserved, session string) string {
	t.Helper()
	ctx := t.Context()
	add := store.EngineAdd{ID: session, Dir: t.TempDir(), Host: commandHostName, State: "working"}
	if err := runs.cfg.Store.ApplyEngine(ctx, []store.EngineOp{add}, time.Now()); err != nil {
		t.Fatal(err)
	}
	cores := 1.0
	estimate := &fleetv1.FleetDimensions{CpuCores: &cores}
	// A local holder without a systemd scope may have no cost readings.
	// Sample just the shell itself where procfs is available.
	const script = `echo "$1"
if [ -r /proc/self/schedstat ] && [ -r /proc/self/status ]; then
    read -r cpu rest < /proc/self/schedstat
    while read -r field value unit; do
        if [ "$field" = VmHWM: ]; then echo "cpu_ns=$cpu peak_rss=$value $unit" >&2; break; fi
    done < /proc/self/status
fi`
	argv := []string{"/bin/sh", "-c", script, "sample", session}
	start := time.Now()
	response, err := runs.StartEstimated(ctx, session, argv, time.Minute, add.Dir, estimate)
	if err != nil {
		t.Fatal(err)
	}
	id := response.GetRequestId()
	t.Logf("session=%s command=%s request=%s ack=%v", session, response.GetId(), id, time.Since(start))
	t.Cleanup(func() {
		if t.Failed() {
			_ = runs.Stop(context.WithoutCancel(ctx), id, "cleanup")
		}
	})
	event := <-events
	if commandRunID(event.id) != id || event.ev.Queued == nil ||
		event.ev.Queued.Reason != string(grants.WaitWarden) {
		t.Fatalf("request %s queue=%+v end=%+v", id, event.ev.Queued, event.ev.Ended)
	}
	return id
}

func exerciseMemberReviews(
	t *testing.T,
	broker *grants.Broker,
	runs *CommandRuns,
	events <-chan commandObserved,
	old, interactive string,
) {
	t.Helper()
	ctx := t.Context()
	steps := newWardenFakeSteps()
	timers := &fleetTimers{delays: make(chan time.Duration, 4), fires: make(chan chan time.Time, 4)}
	observed := observedMemberBroker{broker, make(chan error, 4)}
	warden := NewFleetWarden(FleetWardenConfig{
		Broker: observed, Store: runs.cfg.Store, Steps: steps, Controller: "origin", After: timers.after,
		Home: func(context.Context) (string, error) { return fleetTestHome, nil }, Getenv: wardenTestGetenv(t),
	})
	t.Cleanup(warden.Close)
	broker.OnFleetWake(func(w grants.FleetWake) { warden.Wake(ctx, w) })
	first := <-steps.starts
	offers := observed.MemberOffers()
	if len(offers) != 2 || offers[0].RequestID != old || offers[1].RequestID != interactive ||
		offers[1].Origin != commandHostName || offers[0].Token == offers[1].Token {
		t.Fatalf("offers %+v", offers)
	}
	t.Logf("Warden %s offers %s=%s %s=%s", first, old, offers[0].Token, interactive, offers[1].Token)
	if err := runs.Stop(ctx, old, "withdrawn while Warden was deciding"); err != nil {
		t.Fatal(err)
	}
	if e := <-events; e.ev.Ended == nil || e.ev.Ended.State != commandStopped || commandRunID(e.id) != old {
		t.Fatalf("withdrawal %+v", e)
	}
	const approve = `{"status":"done","decisions":[{"rows":[1],"choice":"approve","place":1,"seconds":0,"reason":"room"}]}`
	steps.end(first, wardenDoneRow(approve))
	if err := <-observed.applied; err == nil {
		t.Fatal("accepted withdrawn offer")
	}
	var second string
	select {
	case second = <-steps.starts:
	case d := <-timers.delays:
		t.Errorf("untouched request %s delayed behind stale offer by retry timer %v", interactive, d)
		(<-timers.fires) <- time.Now()
		second = <-steps.starts
	}
	// Even a syntactically valid answer from an interrupted step has no authority.
	steps.end(second, store.StepRow{End: "interrupted", Result: approve})
	select {
	case err := <-observed.applied:
		t.Fatalf("interrupted answer reached broker: %v", err)
	case d := <-timers.delays:
		t.Logf("Warden %s interrupted, retry=%v", second, d)
	}
	(<-timers.fires) <- time.Now()
	third := <-steps.starts
	pending := observed.MemberOffers()
	if len(pending) != 1 || pending[0].Token != offers[1].Token || pending[0].RequestID != interactive {
		t.Fatalf("lost surviving offer %+v", pending)
	}
	for i, start := range steps.stepStarts() {
		row := 1
		if i == 0 {
			row = 2
		}
		if start.Task != "fleet-member-admission" || !start.ReadOnly ||
			!strings.Contains(start.Prompt, fmt.Sprintf("row %d request=%q", row, interactive)) {
			t.Fatal("missing interactive request in member review")
		}
	}
	steps.end(third, wardenDoneRow(approve))
	if err := <-observed.applied; err != nil {
		t.Fatal(err)
	}
	t.Logf("Warden %s approved %s", third, interactive)
	if n := len(steps.stepStarts()); n != 3 {
		t.Fatalf("expected three Warden starts, got %d", n)
	}
}

func checkMemberExecution(t *testing.T, st *store.Store, events <-chan commandObserved, id string, e commandObserved) {
	t.Helper()
	if commandRunID(e.id) != id || e.ev.Running == nil || e.ev.Running.Machine != commandHostName {
		t.Fatalf("expected launch on member, got %+v end=%+v", e, e.ev.Ended)
	}
	for e.ev.Ended == nil {
		e = <-events
		if commandRunID(e.id) != id || e.ev.Running != nil || e.ev.Queued != nil {
			t.Fatalf("unexpected event %+v", e)
		}
	}
	row, err := st.CommandRunByID(t.Context(), e.id)
	if err != nil || row.Grant == "" || row.Holder == "" || row.End.State != commandExited || row.End.Exit != 0 ||
		string(row.End.Stdout) != "interactive\n" {
		t.Fatalf("command result %+v, %v", row, err)
	}
	key, feedback, err := st.LastAttempt(t.Context(), id)
	if err != nil || key.GrantID != row.Grant || key.Ordinal != 1 || feedback.GetAttemptId() != key.AttemptID ||
		feedback.GetGrantId() != row.Grant || feedback.GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED {
		t.Fatalf("attempt %+v feedback %v err=%v", key, feedback, err)
	}
	t.Logf("request=%s grant=%s attempt=%s result=%s readings=%v",
		id, row.Grant, key.AttemptID, feedback.Outcome, feedback.Readings)
	processes, err := st.ProcessRuns(t.Context(), "")
	if err != nil || len(processes) != 1 || processes[0].Grant != row.Grant ||
		processes[0].Kind != store.ProcessRunCommand {
		t.Fatalf("command accounting %+v, %v", processes, err)
	}
	process := processes[0]
	if process.QueuedAt.IsZero() || process.GrantedAt.IsZero() {
		t.Fatal("missing broker timestamps")
	}
	t.Logf("process=%d queued to grant=%v run_us=%d shell=%q",
		process.ID, process.GrantedAt.Sub(process.QueuedAt), process.RunUsec, row.End.Stderr)
}
