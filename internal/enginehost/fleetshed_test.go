package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// The recording port admits one head at a time. Interleave another writer
// between read and compare, without a scheduler race or a wall clock.
type shedJournal struct {
	state                 store.FleetRestore
	seen                  fleet.BoardPage
	beforeCommit          func()
	afterCommit           func()
	failClaim, failFinish bool
	order                 []string
	settled               store.FleetCommit
}

func (j *shedJournal) RestoreFleet(context.Context) (store.FleetRestore, error) { return j.state, nil }
func (j *shedJournal) ReadFleetSnapshot(context.Context, string) (fleet.BoardPage, error) {
	return j.seen, nil
}

func (j *shedJournal) CommitFleet(_ context.Context, tx store.FleetCommit) error {
	if hook := j.beforeCommit; hook != nil {
		j.beforeCommit = nil
		hook()
	}
	if tx.ExpectedGeneration == nil || *tx.ExpectedGeneration != j.state.Generation {
		return fleet.ErrStaleRuling
	}
	if len(tx.Claims) != 0 {
		if j.failClaim || len(j.state.Claims) != 0 {
			return errors.New("claim rejected")
		}
		j.state.Claims = tx.Claims
		if tx.Decision != nil {
			j.state.Decisions = append(j.state.Decisions, *tx.Decision)
		}
		j.state.Holds = append(j.state.Holds, tx.Holds...)
		j.state.Pending = append(j.state.Pending, tx.Reasons...)
		j.order = append(j.order, "commit:"+tx.Claims[0].ID)
	}
	if len(tx.Finishes) != 0 {
		if j.failFinish || len(j.state.Finishes) != 0 {
			return errors.New("finish rejected")
		}
		history := j.state.Histories[0]
		if len(tx.Appends) != 1 || tx.Appends[0].ExpectedSequence != int64(len(history.Records)) {
			return errors.New("wrong append head")
		}
		history.Records = slices.Concat(history.Records, tx.Appends[0].Records)
		if err := history.ValidateLinks(); err != nil {
			return err
		}
		j.state.Histories[0] = history
		j.state.Finishes, j.state.Reoffers = tx.Finishes, tx.Reoffers
		j.settled = tx
		j.order = append(j.order, "commit:result")
	}
	j.state.Generation++
	if hook := j.afterCommit; hook != nil {
		j.afterCommit = nil
		hook()
	}
	return nil
}

func shedFixture() (*shedJournal, fleet.RunningAttempt, store.FleetCommit) {
	now := time.Unix(2000, 0).UTC()
	machine := &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "boot-a"}
	fence := fleet.AttemptFence{
		RequestID: "check",
		AttemptID: "attempt-1",
		GrantID:   "grant-1",
		LeaseID:   "lease-1",
		HolderID:  "holder-1",
		Machine:   machine,
	}
	request := &fleetv1.FleetRequest{
		RequestId: fence.RequestID,
		Origin:    &fleetv1.FleetMachine{MachineId: "origin", Incarnation: "boot-b"},
		Arrived:   timestamppb.New(now.Add(-time.Hour)),
	}
	records := []*fleetv1.FleetRecord{
		{
			RecordId: "board",
			Body: &fleetv1.FleetRecord_Board{
				Board: &fleetv1.FleetBoard{Generation: 1, RequestIds: []string{fence.RequestID}},
			},
		},
		{
			RecordId: "grant",
			Body: &fleetv1.FleetRecord_Ruling{
				Ruling: &fleetv1.FleetRuling{
					BoardId:         "board",
					BoardGeneration: 1,
					Decision:        fleetv1.FleetDecision_FLEET_DECISION_GRANT,
				},
			},
		},
		{
			RecordId: fence.LeaseID,
			Body: &fleetv1.FleetRecord_Lease{
				Lease: &fleetv1.FleetLease{
					RulingId: "grant",
					HolderId: fence.HolderID,
					GrantId:  fence.GrantID,
					Machine:  machine,
				},
			},
		},
		{
			RecordId: fence.AttemptID,
			Body: &fleetv1.FleetRecord_Attempt{
				Attempt: &fleetv1.FleetAttempt{
					LeaseId:  fence.LeaseID,
					HolderId: fence.HolderID,
					GrantId:  fence.GrantID,
					Machine:  machine,
				},
			},
		},
	}
	for _, record := range records {
		record.RequestId = request.RequestId
	}
	version := fleet.RequestVersion{RequestID: request.RequestId, Revision: 2, Sequence: int64(len(records))}
	run := fleet.RunningAttempt{
		Use:         fleet.Use{Version: version, Attempt: fence},
		Restartable: true,
		Started:     now.Add(-time.Minute),
	}
	ref := fleet.SnapshotRef{ID: "pressure", Generation: 2}
	journal := &shedJournal{state: store.FleetRestore{Generation: ref.Generation,
		Histories: []fleet.History{{Request: request, Records: records}},
		Queue:     []store.FleetQueueEntry{{Version: version, Arrived: request.Arrived.AsTime(), State: "running"}},
		Grants:    []store.GrantRow{{ID: fence.GrantID, Project: "gpu"}, {ID: "unrelated"}},
	}, seen: fleet.BoardPage{Snapshot: ref, Running: []fleet.RunningAttempt{run}}}
	look := now.Add(time.Minute)
	tx := store.FleetCommit{
		Decision: &store.FleetDecision{
			ID:      "relieve",
			Decided: now,
			Batch: fleet.Batch{Snapshot: ref, Actions: []fleet.Action{
				{
					Kind:     fleet.Hold,
					HoldID:   "busy",
					Reason:   "memory pressure",
					NextLook: &look,
					Scope:    &fleet.HoldScope{Machine: machine},
				},
				{Kind: fleet.Shed, HoldID: "busy", Reason: "protect the host", Victim: &fence},
			}},
		},
	}
	return journal, run, tx
}

func (j *shedJournal) broker(t *testing.T, stop fleet.StopAttempt) *grants.Broker {
	t.Helper()
	broker := grants.NewBroker(
		grants.Config{Now: func() time.Time { return time.Unix(2010, 0).UTC() }, Rulings: &grants.RulingConfig{
			Journal: j,
			Stop:    stop,
			Notify:  func(_ context.Context, lane fleet.Lane) { j.order = append(j.order, "wake:"+string(lane)) },
		}},
	)
	t.Cleanup(broker.Close)
	return broker
}

func TestFleetR6_ShedRace(t *testing.T) {
	t.Run("dump before escalation and one linked reoffer", testShedHolder)
	t.Run("withdrawn authority and stale replacement", testShedRefusal)
	t.Run("reconcile after interrupted write", testShedRecovery)
	for _, cause := range []string{"completion", "watchdog", "loss", "cancellation"} {
		t.Run(cause+" wins compare", func(t *testing.T) {
			journal, run, tx := shedFixture()
			stops := 0
			broker := journal.broker(t, func(context.Context, fleet.AttemptClaim) (fleet.StopOutcome, error) {
				stops++
				return fleet.StopOutcome{}, errors.New("loser stopped run")
			})
			claim := fleet.AttemptClaim{Attempt: run.Use.Attempt, ID: cause, Cause: cause, Claimed: tx.Decision.Decided}
			journal.beforeCommit = func() {
				if err := broker.ClaimFleetEnd(t.Context(), claim); err != nil {
					t.Fatal(err)
				}
			}
			err := broker.CommitFleetRelief(
				t.Context(),
				tx,
				func(context.Context, string) (fleet.RunningAttempt, error) { return run, nil },
			)
			if !errors.Is(err, fleet.ErrStaleRuling) || len(journal.state.Claims) != 1 ||
				len(journal.state.Holds) != 0 ||
				stops != 0 {
				t.Fatalf("compare lost: %v, claims=%v stops=%d", err, journal.state.Claims, stops)
			}
			if cause == "completion" {
				result := shedOutcome(run.Use.Attempt, false)
				result.Result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED
				if err := broker.ResolveFleetClaim(
					t.Context(),
					claim,
					result,
				); err != nil ||
					len(journal.state.Reoffers) != 0 {
					t.Fatalf("completion replayed: %v %+v", err, journal.settled)
				}
			}
			t.Logf(
				"%s won %s: claims=%d shed stops=%d reoffers=%d",
				cause,
				claim.Attempt.AttemptID,
				len(journal.state.Claims),
				stops,
				len(journal.state.Reoffers),
			)
		})
	}
}

func shedOutcome(fence fleet.AttemptFence, uncertain bool) fleet.StopOutcome {
	return fleet.StopOutcome{Result: &fleetv1.FleetResult{AttemptId: fence.AttemptID, LeaseId: fence.LeaseID,
		Machine: fence.Machine, EffectUncertain: uncertain, Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED},
		Evidence: []*fleetv1.FleetEvidence{{ArtifactId: "exit", Sha256: fmt.Sprintf("%x", sha256.Sum256(nil))}}}
}

func testShedRecovery(t *testing.T) {
	for _, uncertain := range []bool{false, true} {
		journal, run, tx := shedFixture()
		journal.failFinish = true
		stops := 0
		stop := func(_ context.Context, claim fleet.AttemptClaim) (fleet.StopOutcome, error) {
			stops++
			return shedOutcome(claim.Attempt, uncertain), nil
		}
		broker := journal.broker(t, stop)
		live := func(context.Context, string) (fleet.RunningAttempt, error) { return run, nil }
		if err := broker.CommitFleetRelief(
			t.Context(),
			tx,
			live,
		); err == nil || stops != 1 ||
			len(journal.state.Finishes) != 0 {
			t.Fatalf("missing unresolved stop: err=%v stops=%d", err, stops)
		}
		broker.Close()
		broker = journal.broker(t, stop)
		journal.failFinish = false
		claim := journal.state.Claims[0]
		tx.Decision = &store.FleetDecision{ID: "duplicate", Decided: claim.Claimed, Batch: fleet.Batch{
			Snapshot: fleet.SnapshotRef{
				ID:         "next",
				Generation: journal.state.Generation,
			},
			Actions: tx.Decision.Batch.Actions[1:],
		}}
		journal.seen.Snapshot = tx.Decision.Batch.Snapshot
		if err := broker.CommitFleetRelief(t.Context(), tx, live); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatalf("duplicate: %v", err)
		}
		adapter := FleetShed{
			Keep: func(_ context.Context, fence fleet.AttemptFence, _ hostexec.Exit) (*fleetv1.FleetEvidence, error) {
				return shedOutcome(fence, uncertain).Evidence[0], nil
			},
		}
		observed, recordErr := adapter.Record(
			t.Context(),
			claim,
			hostexec.Exit{Reason: hostexec.ReasonStopped},
			uncertain,
		)
		if recordErr != nil {
			t.Fatal(recordErr)
		}
		if err := broker.ResolveFleetClaim(t.Context(), claim, observed); err != nil {
			t.Fatal(err)
		}
		if err := broker.ResolveFleetClaim(t.Context(), claim, observed); !errors.Is(err, fleet.ErrStaleRuling) {
			t.Fatalf("duplicate finish: %v", err)
		}
		want := 1
		if uncertain {
			want = 0
		}
		if stops != 1 || len(journal.state.Finishes) != 1 || len(journal.state.Reoffers) != want ||
			len(journal.settled.Reserve) != 0 {
			t.Fatalf("restart replayed effect: stops=%d finish=%+v", stops, journal.settled)
		}
		t.Logf(
			"reopen %s unresolved claim: stops=%d results=%d ambiguous=%t reoffers=%d (ambiguous refused), auto-runs=0",
			claim.Attempt.AttemptID,
			stops,
			len(journal.state.Finishes),
			uncertain,
			len(journal.state.Reoffers),
		)
	}
}

func testShedRefusal(t *testing.T) {
	for _, change := range []string{"write failed", "not restartable", "uncertain", "holder", "lease", "attempt", "incarnation", "replacement after commit"} {
		journal, run, tx := shedFixture()
		stops := 0
		broker := journal.broker(t, func(context.Context, fleet.AttemptClaim) (fleet.StopOutcome, error) {
			stops++
			return fleet.StopOutcome{}, errors.New("stale effect")
		})
		switch change {
		case "write failed":
			journal.failClaim = true
		case "not restartable":
			run.Restartable = false
		case "uncertain":
			run.EffectUncertain = true
		case "holder":
			run.Use.Attempt.HolderID = "reused"
		case "lease":
			run.Use.Attempt.LeaseID = "new-lease"
		case "attempt":
			run.Use.Attempt.AttemptID = "new-attempt"
		case "incarnation":
			run.Use.Attempt.Machine = &fleetv1.FleetMachine{MachineId: "worker", Incarnation: "new"}
		case "replacement after commit":
			journal.afterCommit = func() { run.Use.Attempt.AttemptID = "replacement" }
		}
		err := broker.CommitFleetRelief(
			t.Context(),
			tx,
			func(context.Context, string) (fleet.RunningAttempt, error) { return run, nil },
		)
		if err == nil || stops != 0 || len(journal.state.Reoffers) != 0 {
			t.Fatalf("%s: err=%v stops=%d", change, err, stops)
		}
		t.Logf("%s refused: stale victim stops=%d reoffers=%d", change, stops, len(journal.state.Reoffers))
	}
}

// Only a dump notification advances the child's first grace. The directory
// watch and any subsequent grace remain frozen.
type shedClock struct{ grace chan time.Time }

func (c shedClock) After(d time.Duration) <-chan time.Time {
	if d == time.Hour {
		return c.grace
	}
	return nil
}

func controlledShedHolder(t *testing.T, session string) FleetShedRun {
	t.Helper()
	dir := gateShortStateDir(t)
	fifo := filepath.Join(dir, "traps")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	// Keep the FIFO pollable so Close interrupts a missing notification.
	events, err := os.OpenFile(fifo, os.O_RDWR|syscall.O_NONBLOCK, 0)
	if err != nil {
		t.Fatal(err)
	}
	clock := shedClock{grace: make(chan time.Time, 1)}
	// wait runs traps promptly even on shells that restart a foreground read.
	// The helper holds stdin open until the holder signals the whole group.
	script := `exec 3<&0
read -r line <&3 & s=$!
trap 'printf "dump\n" >&2; printf d > "$1"' QUIT
trap 'printf "escalation\n" >&2; exit 0' TERM
printf r > "$1"
while :; do wait "$s"; done`
	cfg := holder.Config{Dir: filepath.Join(dir, "run"), Session: session, Clock: clock,
		Child: holder.ChildConfig{Path: sh, Args: []string{"-c", script, "sh", fifo}, Grace: time.Hour}}
	ended := make(chan struct{})
	var exit holder.Exit
	var runErr error
	ctx, cancel := context.WithCancel(t.Context())
	closeEvents := sync.OnceFunc(func() {
		if err := events.Close(); err != nil {
			t.Error(err)
		}
	})
	go func() {
		defer close(ended)
		defer closeEvents()
		exit, runErr = holder.Run(ctx, cfg)
	}()
	read := func(want byte) error {
		var signal [1]byte
		if _, err := io.ReadFull(events, signal[:]); err != nil {
			return err
		}
		if signal[0] != want {
			return fmt.Errorf("unexpected holder event %q", signal)
		}
		return nil
	}
	ready := make(chan error, 1)
	dumped := make(chan error, 1)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		// Only failure or cleanup releases both escalation steps.
		defer close(clock.grace)
		readErr := read('r')
		ready <- readErr
		if readErr != nil {
			return
		}
		readErr = read('d')
		dumped <- readErr
		if readErr == nil {
			clock.grace <- time.Time{}
			<-ctx.Done()
		}
	}()
	t.Cleanup(func() {
		cancel()
		closeEvents()
		<-readerDone
		<-ended
		if runErr != nil {
			t.Error(runErr)
		}
	})
	select {
	case <-ended:
		t.Fatalf("holder ended before ready: %v", runErr)
	case err := <-ready:
		if err != nil {
			t.Fatal(err)
		}
	}
	path, err := holder.SocketPath(cfg.Dir)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := holder.Dial(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := peer.Close(); err != nil {
			t.Error(err)
		}
	})
	return FleetShedRun{Peer: peer, Exit: func(context.Context) (hostexec.Exit, bool, error) {
		<-ended
		return exit, false, errors.Join(runErr, <-dumped)
	}}
}

func testShedHolder(t *testing.T) {
	journal, run, tx := shedFixture()
	victim := run.Use.Attempt
	live := controlledShedHolder(t, victim.HolderID)
	live.Run = run
	unrelated, stops, dumps := 0, 0, 0
	adapter := FleetShed{Lookup: func(_ context.Context, grant string) (FleetShedRun, error) {
		if grant != victim.GrantID {
			unrelated++
			return FleetShedRun{}, fleet.ErrStaleRuling
		}
		return live, nil
	}, Keep: func(_ context.Context, fence fleet.AttemptFence, exit hostexec.Exit) (*fleetv1.FleetEvidence, error) {
		if !grants.SameFleetAttempt(fence, victim) || exit.Stderr != "dump\nescalation\n" ||
			exit.Reason != holder.ReasonStopped {
			return nil, fmt.Errorf("wrong exit/dump order: %+v", exit)
		}
		dumps++
		journal.order = append(journal.order, "QUIT:dump", "TERM:escalation")
		return &fleetv1.FleetEvidence{
			ArtifactId: "dump-1",
			SizeBytes:  int64(len(exit.Stderr)),
			Sha256:     fmt.Sprintf("%x", sha256.Sum256([]byte(exit.Stderr))),
		}, nil
	}}
	stale := victim
	stale.AttemptID = "former-attempt"
	if _, err := adapter.Stop(
		t.Context(),
		fleet.AttemptClaim{ID: "prior", Attempt: stale},
	); !errors.Is(
		err,
		fleet.ErrStaleRuling,
	) {
		t.Fatalf("reused holder accepted prior claim: %v", err)
	}
	t.Logf(
		"reused %s, stale attempt=%s live attempt=%s: stale stops=0",
		victim.HolderID,
		stale.AttemptID,
		victim.AttemptID,
	)
	var broker *grants.Broker
	broker = journal.broker(t, func(ctx context.Context, claim fleet.AttemptClaim) (fleet.StopOutcome, error) {
		if len(journal.state.Holds) != 1 || len(journal.state.Claims) != 1 || len(journal.state.Pending) != 1 ||
			journal.state.Holds[0].LookID != journal.state.Pending[0].ID {
			return fleet.StopOutcome{}, errors.New("stop before hold, look and claim")
		}
		watchdog := claim
		watchdog.ID = "watchdog"
		if err := broker.ClaimFleetEnd(ctx, watchdog); !errors.Is(err, fleet.ErrStaleRuling) {
			return fleet.StopOutcome{}, fmt.Errorf("watchdog contended: %w", err)
		}
		stops++
		journal.order = append(journal.order, "stop:"+claim.Attempt.AttemptID)
		return adapter.Stop(ctx, claim)
	})
	if err := broker.CommitFleetRelief(t.Context(), tx, adapter.Current); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"commit:relief/relieve/1",
		"wake:distress",
		"stop:attempt-1",
		"QUIT:dump",
		"TERM:escalation",
		"commit:result",
		"wake:arrival",
	}
	finish := journal.settled
	if !slices.Equal(journal.order, want) || stops != 1 || dumps != 1 || unrelated != 0 || len(finish.Finishes) != 1 ||
		len(finish.Reoffers) != 1 ||
		len(finish.Reserve) != 0 ||
		len(finish.Release) != 1 ||
		!grants.SameFleetAttempt(finish.Release[0], victim) {
		t.Fatalf("order=%v stops=%d dumps=%d unrelated=%d finish=%+v", journal.order, stops, dumps, unrelated, finish)
	}
	result := finish.Appends[0].Records[0]
	offer := finish.Reoffers[0]
	change := finish.Changes[0]
	request := journal.state.Histories[0].Request
	if offer.AttemptID != victim.AttemptID || offer.ResultID != result.RecordId ||
		offer.Revision != run.Use.Version.Revision+1 ||
		change.Expected != run.Use.Version ||
		change.State != "waiting" ||
		change.PreviousAttemptID != victim.AttemptID ||
		len(finish.Intakes) != 0 ||
		len(result.Evidence) != 1 ||
		result.Evidence[0].ArtifactId != "dump-1" ||
		result.GetResult().Outcome != fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED ||
		request.Origin.MachineId != "origin" ||
		tx.Decision.Decided.Sub(request.Arrived.AsTime()) != time.Hour {
		t.Fatalf("lost evidence or lineage: offer=%+v result=%v change=%+v", offer, result, change)
	}
	t.Logf(
		"hold+claim before stop: %v; watchdog lost; stops=%d dumps=%d results=%d unrelated victim count=%d",
		journal.order,
		stops,
		dumps,
		len(finish.Finishes),
		unrelated,
	)
	t.Logf(
		"linked reoffer: %s lease=%s -> result=%s -> %s revision=%d previousAttemptID=%s origin=%s age=%s starts=0 (await Warden)",
		victim.AttemptID,
		victim.LeaseID,
		offer.ResultID,
		change.Expected.RequestID,
		offer.Revision,
		change.PreviousAttemptID,
		request.Origin.MachineId,
		tx.Decision.Decided.Sub(request.Arrived.AsTime()),
	)
}
