package interpret

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// strandedWhy is the cause a task stranded by a failed batch is woken for (kinds.Rows.Stranded).
const strandedWhy = "a failed batch composed it, and the base a fresh task starts on does not hold its work"

// hostCalls records the host calls a guarded Hosts reports, which a test reads after a pass. Reports come from the pass
// and its drives, so it locks.
type hostCalls struct {
	mu  sync.Mutex
	ops []string
}

// report records one host call, as hostexec.GuardPass reports it.
func (c *hostCalls) report(host, op string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ops = append(c.ops, host+" "+op)
}

// snapshot returns the host calls recorded so far, and clear forgets them.
func (c *hostCalls) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.ops)
}

// clear forgets the host calls recorded so far.
func (c *hostCalls) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.ops = nil
}

// blockingOrigin is the OriginHead of the held-start drive test. A fetch the pass makes returns at once and is counted in
// onPass, since a fetch on the pass is what the drive must not do. A fetch off the pass waits on gate, as a slow origin
// does, until open is called.
type blockingOrigin struct {
	commit string
	gate   chan struct{}
	once   sync.Once
	onPass atomic.Int64
}

// OriginHead returns the commit the origin was given: at once when ctx is the pass's, and after gate opens otherwise.
func (o *blockingOrigin) OriginHead(ctx context.Context, _ hostexec.Host, _ string) (string, error) {
	if hostexec.InPass(ctx) {
		o.onPass.Add(1)
		return o.commit, nil
	}
	<-o.gate
	return o.commit, nil
}

// open opens gate, so the fetches waiting on it return.
func (o *blockingOrigin) open() {
	o.once.Do(func() { close(o.gate) })
}

// strandedFailedBatch makes task 1 of the test epic done and claimed by a failed integrate run at path. The run composed
// task 1 at composed, and the epic's candidate is candidate, which does not hold composed: the state a failed batch strands
// a task in (strandedTasks). Task 2, planned after task 1, waits on it.
func strandedFailedBatch(t *testing.T, w *integrateWorld, path, base, candidate, composed string) {
	t.Helper()
	ctx := context.Background()
	if err := w.s.StartNodes(ctx, runEpic, []store.NodeRun{{
		Path: path, ID: "integrate", Node: "integrate", Kind: kindIntegrate, Attempt: 1,
	}}, nil, runClock()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	result := fmt.Sprintf(
		`{"base":"%s","candidate":"%s","composed":[{"task":1,"commit":"%s"}],"leftOut":[]}`, base, candidate, composed,
	)
	if err := w.s.ClaimBatch(ctx, runEpic, path, 1, candidate, "", result, []int64{1}); err != nil {
		t.Fatalf("ClaimBatch: %v", err)
	}
	if err := w.s.EndBatch(ctx, runEpic, store.BatchEnd{
		Path: path, Attempt: 1, Outcome: outcomeFailed, Candidate: candidate, Over: base,
	}, nil, runClock()); err != nil {
		t.Fatalf("EndBatch: %v", err)
	}
}

// TestPassMakesNoHostCallReads: a pass makes no host call to read. A read an epic needs, such as the stranded tasks of an
// epic that awaits dependencies, runs as the epic's drive off the pass: the first pass starts it and leaves the epic
// undecided, the drive stores the result and wakes the epic, and the next pass decides from the stored result without a
// host call. A held epic's fetch of origin's default branch runs as its drive too, so a fetch that blocks holds no other
// epic's pass.
func TestPassMakesNoHostCallReads(t *testing.T) {
	t.Parallel()

	t.Run("stranded_read_is_stored_and_woken", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		w := newIntegrateWorld(t)
		// The epic's host is gated, so the stranded read's drive stays under way until the test opens the gate.
		held := newGatedHost(hostexec.NewLocal())
		defer held.open()
		var calls hostCalls
		cfg := nodeConfig(w.s, w.fakes)
		cfg.Hosts = hostexec.GuardPass(hostexec.Map{"": held}, calls.report)
		runner := New(cfg)
		runner.logger = w.runner.logger
		walk := func() {
			epic, err := w.s.Epic(ctx, runEpic)
			if err != nil {
				t.Fatalf("Epic: %v", err)
			}
			runner.passFlow(hostexec.WithPass(ctx), epic, integrateFlow())
		}

		composed := w.commit(w.base, "composed.txt", "composed\n")
		candidate := w.commit(w.base, "candidate.txt", "candidate\n")
		walk()
		plan := runPlan("complete")
		plan.Tasks[1].DependsOn = []string{"first"}
		completeTurn(t, w.s, plan)
		// Task 2's build is under way, waiting on task 1, so a lost dependency of task 2 wakes the planner (kinds.Stranded).
		if err := w.s.StartNodes(ctx, runEpic, []store.NodeRun{{
			Path: "plan/build/T2", ID: store.NodeRunID(runEpic, "plan/build/T2", 0, "turn 1 task 2"), Node: "build",
			Kind: kindBuild, Task: 2,
		}}, nil, runClock()); err != nil {
			t.Fatalf("StartNodes of task 2's build: %v", err)
		}
		w.accept(1, w.base, composed)
		strandedFailedBatch(t, w, rollingBatchPath, w.base, candidate, composed)

		// The first pass starts the read's drive and decides nothing: task 2 would wait on the lost dependency, and no
		// trigger is pending for it.
		walk()
		if got := w.pending(); got != 0 {
			t.Errorf("pending triggers after the first pass = %d, want none: the pass decides nothing", got)
		}
		open, ok, err := w.s.OpenHostCall(ctx, runEpic)
		if err != nil {
			t.Fatalf("OpenHostCall: %v", err)
		}
		if !ok || open.Call != "stranded tasks" || open.Key == "" || open.Host != "" {
			t.Fatalf("open host call = %+v (%v), want the stranded tasks read under way", open, ok)
		}
		if !runner.driving(runEpic) {
			t.Fatal("the epic has no drive under way for its stranded read")
		}

		// The drive stores the read's result under the key of the inputs it read, and wakes the epic.
		held.open()
		waitDrive(runner, runEpic)
		if woken := runner.takeWoken(); !slices.Contains(woken, runEpic) {
			t.Errorf("woken after the read's drive ended = %v, want the epic woken", woken)
		}
		flow, err := w.s.EpicFlow(ctx, runEpic)
		if err != nil {
			t.Fatalf("EpicFlow: %v", err)
		}
		key, err := strandedKey(flow)
		if err != nil {
			t.Fatalf("strandedKey: %v", err)
		}
		stored, ok, err := w.s.HostCallResult(ctx, runEpic, key)
		if err != nil || !ok {
			t.Fatalf("HostCallResult = %v, %v, want the read's result stored under its key", ok, err)
		}
		var seqs []int64
		if err = json.Unmarshal(stored.Result, &seqs); err != nil || !slices.Equal(seqs, []int64{1}) {
			t.Fatalf("stored stranded tasks = %v (%v), want [1]", seqs, err)
		}

		// The next pass reads the stored result, so it makes no host call, and it decides the epic from the result: task 2
		// waits on the lost dependency it names, which the pass carries as a pending trigger.
		calls.clear()
		walk()
		if got := calls.snapshot(); len(got) != 0 {
			t.Errorf("host calls made on the second pass = %v, want none: it decides from the stored result", got)
		}
		tasks := epicOf(t, w.s).Tasks
		if len(tasks) != 2 || tasks[0].Seq != 1 || tasks[1].Seq != 2 {
			t.Fatalf("tasks = %+v, want T1 and T2", tasks)
		}
		id, _ := kinds.LostTrigger(runEpic, tasks[1], tasks[0], strandedWhy)
		ids, err := w.s.TriggerIDs(ctx, runEpic, kinds.LostTriggerPrefix)
		if err != nil {
			t.Fatalf("TriggerIDs: %v", err)
		}
		if !slices.Equal(ids, []string{id}) {
			t.Errorf("lost-dependency triggers = %v, want [%s]", ids, id)
		}
		if w.logs.Len() != 0 {
			t.Errorf("passes logged: %s", w.logs.String())
		}

		// A stored result is kept for the inputs it read. A candidate that holds the composed commit is one the next pass
		// reads differently, so the read runs again under the new key, and its result is stored there.
		w.plantCandidate(composed)
		walk()
		waitDrive(runner, runEpic)
		changed, err := w.s.EpicFlow(ctx, runEpic)
		if err != nil {
			t.Fatalf("EpicFlow: %v", err)
		}
		changedKey, err := strandedKey(changed)
		if err != nil {
			t.Fatalf("strandedKey: %v", err)
		}
		if changedKey == key {
			t.Fatal("the key of a changed candidate is the old key: a stored result would be used for other inputs")
		}
		if _, ok, readErr := w.s.HostCallResult(ctx, runEpic, changedKey); readErr != nil || !ok {
			t.Errorf(
				"result under the changed candidate's key = %v, %v, want the read run again and stored",
				ok,
				readErr,
			)
		}
	})

	t.Run("held_start_fetches_off_pass", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, _ := openNodeStore(t)
		// Another epic, which advances on the pass the held epic's fetch is waiting on.
		createDriveEpic(t, s, driveFlowB, "", repo, base)
		heldStartWorld(t, s, heldStartPredecessor)
		heldStartRelease(t, s, heldStartPredecessor)
		origin := &blockingOrigin{commit: heldStartCommit, gate: make(chan struct{})}
		defer origin.open()
		rig := newDriveRig(t, s, nil, nil)
		rig.runner.originHead = origin.OriginHead

		rig.pass(ctx, driveFlowB)
		if n := origin.onPass.Load(); n != 0 {
			t.Errorf("origin fetches made on the pass = %d, want none: the held start's fetch is a drive", n)
		}
		if !rig.runner.driving(heldStartEpic) {
			t.Fatal("the held epic has no drive under way while its fetch waits")
		}
		// The other epic's gate run started on that pass, while the held epic's fetch still waits.
		lintRunOf(t, s, driveFlowB)

		origin.open()
		waitDrive(rig.runner, heldStartEpic)
		row := heldStartEpicRow(t, s)
		if row.Phase != runPhase || row.Base != heldStartCommit {
			t.Errorf("held epic phase = %q, base = %q after its fetch returned, want %q and %q",
				row.Phase, row.Base, runPhase, heldStartCommit)
		}
		if woken := rig.runner.takeWoken(); !slices.Contains(woken, heldStartEpic) {
			t.Errorf("woken after the held start's drive ended = %v, want the held epic woken", woken)
		}
	})
}
