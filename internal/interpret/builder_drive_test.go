package interpret

import (
	"context"
	"sync"
	"testing"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// driveBuilder is the builder the build drive tests give a Runner. Each PassTasks call first reads the branch tip of
// the epic on tip, when tip is set, as the build's pass does (build.BranchTip), and then reports whether it moved the
// build: the next of moves, and false once moves runs out. Drives run concurrently with the test, so it locks.
type driveBuilder struct {
	tip   hostexec.Host
	repo  string
	moves []bool

	mu     sync.Mutex
	calls  int
	tipErr error
}

// PassTasks records the call, reads the branch tip when tip is set, and reports the call's move.
func (b *driveBuilder) PassTasks(ctx context.Context, id string, _ []int64) store.BuildPass {
	b.mu.Lock()
	b.calls++
	call := b.calls
	b.mu.Unlock()
	var tipErr error
	if b.tip != nil {
		_, _, tipErr = build.BranchTip(ctx, b.tip, b.repo, id)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tipErr == nil {
		b.tipErr = tipErr
	}
	return store.BuildPass{Moved: call <= len(b.moves) && b.moves[call-1]}
}

// state returns how many times the builder was called, and the first error its branch-tip reads returned.
func (b *driveBuilder) state() (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls, b.tipErr
}

// createBuildEpic stores epic id on host, at base in repo, accepted and pinned to the plan-and-build flow, with its
// plan turn completed: its two tasks are planned and open, so a pass gives their build runs to the builder.
func createBuildEpic(t *testing.T, s *store.Store, id, host, repo, base string) {
	t.Helper()
	ctx := context.Background()
	if err := s.CreateEpic(ctx, store.ChangeRow{
		ID: id, Host: host, Repository: repo, Base: base, Title: "Build the tasks", Phase: runPhase,
		Created: runClock(), Changed: runClock(), Workflow: planBuildPin(),
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", id, err)
	}
	turn, err := s.ClaimTurn(ctx, id, runClock())
	if err != nil {
		t.Fatalf("ClaimTurn %s: %v", id, err)
	}
	if err = s.CompleteTurn(ctx, id, turn.Seq, runPlan("work"), runClock()); err != nil {
		t.Fatalf("CompleteTurn %s: %v", id, err)
	}
}

// TestPassMakesNoHostCallBuilder: a pass does not make the build's host calls. The builder runs as the epic's drive
// (see deliver), so its branch-tip read and its step starts run off the pass: a read that hangs holds only its epic,
// and the other flows advance. A drive wakes its epic only when the builder reports that it moved the build.
func TestPassMakesNoHostCallBuilder(t *testing.T) {
	t.Parallel()

	t.Run("branch_tip_read_is_off_the_pass", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, _ := openNodeStore(t)
		createBuildEpic(t, s, driveHeld, heldHost, repo, base)
		createDriveEpic(t, s, driveFlowB, "", repo, base)
		createDriveEpic(t, s, driveFlowC, "", repo, base)
		var mu sync.Mutex
		var reports []string
		rig := newDriveRig(t, s, func(host, op string) {
			mu.Lock()
			defer mu.Unlock()
			reports = append(reports, host+" "+op)
		}, nil)
		held, err := rig.hosts.Host(heldHost)
		if err != nil {
			t.Fatalf("Host: %v", err)
		}
		builder := &driveBuilder{tip: held, repo: repo}
		rig.runner.builder = builder

		// The first pass starts the build drive of the held epic, whose branch-tip read hangs, and the other two flows'
		// prepares, which end.
		rig.pass(ctx, driveFlowB, driveFlowC)
		if !rig.runner.driving(driveHeld) {
			t.Fatal("the held epic has no build drive under way after the first pass")
		}
		// The second pass starts each other flow's gate, while the held epic's read still hangs.
		rig.pass(ctx, driveFlowB, driveFlowC)
		for _, epic := range []string{driveFlowB, driveFlowC} {
			checks := rig.checks.checksOf(epic)
			if len(checks) != 1 || checks[0].Path != "lint" {
				t.Errorf("checks of %s = %+v, want the one lint check its flow starts", epic, checks)
			}
		}
		if !rig.runner.driving(driveHeld) {
			t.Error("the held epic's build drive ended while its branch-tip read still hangs")
		}
		mu.Lock()
		if len(reports) != 0 {
			t.Errorf("host calls reported during the passes = %v, want none", reports)
		}
		mu.Unlock()

		rig.held.open()
		waitDrive(rig.runner, driveHeld)
		calls, tipErr := builder.state()
		if calls != 1 {
			t.Errorf("PassTasks calls = %d, want the one drive the held epic started", calls)
		}
		if tipErr != nil {
			t.Errorf("branch-tip read = %v, want it to read the tip once the host answers", tipErr)
		}
	})

	t.Run("build_drive_wakes_only_on_change", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, base := nodeRepo(t)
		s, _ := openNodeStore(t)
		createBuildEpic(t, s, driveHeld, "", repo, base)
		rig := newDriveRig(t, s, nil, nil)
		builder := &driveBuilder{moves: []bool{false, true, false}}
		rig.runner.builder = builder

		// The pass starts the build drive, which moves nothing: the drive wakes its epic on no change, so the pass that
		// started it is the only one.
		rig.runner.Pass(ctx)
		waitDrive(rig.runner, driveHeld)
		assertNoWake(t, rig.runner, "a build drive that moved nothing")
		if passes := len(rig.planner.named); passes != 1 {
			t.Errorf("passes = %d, want the one pass that started the build drive", passes)
		}

		// The next pass starts a build drive that moves the build, which wakes its epic once the drive ends.
		rig.runner.Pass(ctx)
		waitDrive(rig.runner, driveHeld)
		select {
		case <-rig.runner.signal:
		default:
			t.Fatal("a build drive that moved the build signaled no pass")
		}
		if woken := rig.runner.takeWoken(); len(woken) != 1 || woken[0] != driveHeld {
			t.Fatalf("woken after a build drive that moved the build = %v, want %v", woken, []string{driveHeld})
		}

		// The pass after that starts a drive that moves nothing again, and wakes its epic no more.
		rig.runner.Pass(ctx)
		waitDrive(rig.runner, driveHeld)
		assertNoWake(t, rig.runner, "a build drive that moved nothing after one that moved")
		if calls, tipErr := builder.state(); calls != 3 || tipErr != nil {
			t.Errorf("PassTasks calls = %d (tip error %v), want the three drives the passes started", calls, tipErr)
		}
		if passes := len(rig.planner.named); passes != 3 {
			t.Errorf("passes = %d, want 3", passes)
		}
	})
}
