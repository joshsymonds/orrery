package interpret

import (
	"context"

	"github.com/joshsymonds/orrery/internal/store/pgtest"

	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostrepo"
	"github.com/joshsymonds/orrery/internal/store"
)

// blockedRefs is the WaitRefs of the ref read test: each read enters, then blocks until the test releases it, and then
// reads through refs.
type blockedRefs struct {
	refs    WaitRefs
	entered chan struct{}
	release chan struct{}
}

// Read marks the read as entered, waits for the release, and then reads through refs.
func (b blockedRefs) Read(ctx context.Context, epic store.ChangeRow, condition store.WaitCondition) (RefSight, error) {
	b.entered <- struct{}{}
	<-b.release
	return b.refs.Read(ctx, epic, condition)
}

// enteredHost is a Host that runs its calls on the host it wraps. Once shut is set, its Git calls wait for the release,
// and the first of them signals entered before it waits. open releases every waiting call and every later one.
type enteredHost struct {
	hostexec.Host
	shut     atomic.Bool
	entered  chan struct{}
	release  chan struct{}
	signaled sync.Once
	opened   sync.Once
}

// newEnteredHost returns an enteredHost over base, which is not shut.
func newEnteredHost(base hostexec.Host) *enteredHost {
	return &enteredHost{Host: base, entered: make(chan struct{}, 1), release: make(chan struct{})}
}

// open releases the calls that wait, and the calls made after it.
func (h *enteredHost) open() {
	h.opened.Do(func() { close(h.release) })
}

// Git waits for the release while the host is shut, then runs the call on the host it wraps.
func (h *enteredHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	if h.shut.Load() {
		h.signaled.Do(func() { h.entered <- struct{}{} })
		<-h.release
	}
	return h.Host.Git(ctx, call)
}

// amendmentOf returns amendment seq of epic as epic holds it, or the zero amendment when epic holds none with seq.
func amendmentOf(epic store.ChangeRow, seq int64) store.EvidenceAmendment {
	for _, amended := range epic.Amendments {
		if amended.Seq == seq {
			return amended
		}
	}
	return store.EvidenceAmendment{}
}

// createAmendedEpic stores the epic id on host, at base in repo, with the Requirements of nodeRequirements, pinned to
// planBuildPin. Its flow starts no host work and no evidence run of its own, so only its amendment reaches the host. An
// amendment waits for the evidence runs its epic has under way (store.applyAmendment), so the built-in epic's red node,
// which a pass starts once the amendment's drive has ended, would hold the amendment in checking.
func createAmendedEpic(t *testing.T, s *store.Store, id, host, repo, base string) {
	t.Helper()
	if err := s.CreateEpic(t.Context(), store.ChangeRow{
		ID: id, Host: host, Repository: repo, Base: base, Title: "Amend the evidence", Phase: runPhase,
		Created: runClock(), Changed: runClock(), Requirements: nodeRequirements(), Workflow: planBuildPin(),
	}); err != nil {
		t.Fatalf("CreateEpic %s: %v", id, err)
	}
}

// moveStoredBase sets the stored base of epic, in the store file at path, to commit, as an integrate that composed its
// batches on commit leaves it. An amendment of an epic whose stored base is past its base captures at the stored base.
func moveStoredBase(t *testing.T, path, epic, commit string) {
	t.Helper()
	db, err := pgtest.Open(t, path)
	if err != nil {
		t.Fatalf("open the store file: %v", err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Errorf("close the store file: %v", err)
		}
	}()
	if _, err = pgtest.ExecContext(
		t.Context(),
		db,
		`UPDATE epics SET stored_base = $1 WHERE id = $2`,
		commit,
		epic,
	); err != nil {
		t.Fatalf("move the stored base of %s: %v", epic, err)
	}
}

// TestPassMakesNoHostCallWaitsAndAmendments: a pass makes no host call for the standing waits or the evidence amendments.
// A ref read runs off the pass, and a read that blocks holds only its own wait: the epics the pass goes on to advance,
// and the wait keeps the sight it had until the read returns, when the next pass judges it. An amendment's work runs as
// its epic's drive, which records the epic's open host call while its host blocks. A Hosts guarded with
// hostexec.GuardPass reports no host call the pass makes.
func TestPassMakesNoHostCallWaitsAndAmendments(t *testing.T) {
	t.Parallel()

	t.Run("ref_read_blocks_only_its_wait", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		base := t.TempDir()
		origin := refsInit(t, filepath.Join(base, "origin"))
		c1 := refsCommit(t, origin, "docs/a.md", "draft\n", "one")
		checkout := refsClone(t, origin, refsRootDir(t, base))
		s, path := refsOpenStore(t)
		refsCreate(t, s, refsWaiter)
		refsSeedWait(t, path, []store.WaitCondition{{Repository: checkout, Ref: refsRef, Contains: c1}})
		repo, baseCommit := nodeRepo(t)
		createDriveEpic(t, s, driveFlowB, "", repo, baseCommit)
		createDriveEpic(t, s, driveFlowC, "", repo, baseCommit)

		var mu sync.Mutex
		var reports []string
		hosts := hostexec.GuardPass(
			hostexec.Map{"": hostexec.NewLocal(), refsHost: hostexec.NewLocal()},
			func(host, op string) {
				mu.Lock()
				defer mu.Unlock()
				reports = append(reports, host+" "+op)
			},
		)
		blocked := blockedRefs{
			refs: NewRefReader(hosts, map[string]hostrepo.RootLister{
				refsHost: refsRoots{filepath.Join(base, "roots")},
			}),
			entered: make(chan struct{}, 1),
			release: make(chan struct{}),
		}
		reads := newRefsTally()
		checks := &driveChecks{store: s}
		runner := New(Config{
			Store: refsStore{Store: s, reads: reads}, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Checks: checks,
			Getenv: func(string) string { return "" }, Now: runClock, Hosts: hosts, WaitRefs: blocked,
		})
		t.Cleanup(func() { waitDrives(runner) })
		rig := &driveRig{s: s, runner: runner, checks: checks, hosts: hosts}

		// The first pass starts the wait's read, which blocks. The flows of the other epics advance past it: the second
		// pass starts each one's lint check, while the read still blocks.
		rig.pass(ctx, driveFlowB, driveFlowC)
		<-blocked.entered
		rig.pass(ctx, driveFlowB, driveFlowC)
		for _, epic := range []string{driveFlowB, driveFlowC} {
			if got := rig.checks.checksOf(epic); len(got) != 1 || got[0].Path != "lint" {
				t.Errorf("checks of %s = %+v, want the one lint check its flow starts while the read blocks", epic, got)
			}
		}

		// The wait keeps its sight until the read returns: no reading is stored, and no planner is woken.
		wait, found, err := s.StandingWait(ctx, refsWaiter)
		if err != nil || !found {
			t.Fatalf("StandingWait of %s = found %t, error %v, want it standing", refsWaiter, found, err)
		}
		if slices.ContainsFunc(wait.Seen, func(sight string) bool { return sight != "" }) {
			t.Errorf("sight of the wait while its read blocks = %q, want none", wait.Seen)
		}
		if got := refsWaitTriggers(t, s); len(got) != 0 {
			t.Errorf("wait triggers while the read blocks = %+v, want none", got)
		}

		close(blocked.release)
		reads.await(1)
		// The read has returned, and the next pass judges the wait: its reading that holds the condition wakes the planner
		// once.
		rig.pass(ctx)
		refsWantWake(t, s, refsWantCause(checkout,
			fmt.Sprintf("holds: refs/heads/main at %s contains %s", c1, c1)))

		mu.Lock()
		defer mu.Unlock()
		if len(reports) != 0 {
			t.Errorf("host calls reported in the passes = %v, want none: the read is not the pass's", reports)
		}
	})

	t.Run("amendment_runs_as_drive", func(t *testing.T) {
		t.Parallel()
		ctx := t.Context()
		repo, baseCommit := nodeRepo(t)
		tip := nodeEpicBranch(t, repo, "b.go")
		s, path := openNodeStore(t)
		createAmendedEpic(t, s, driveHeld, heldHost, repo, baseCommit)
		moveStoredBase(t, path, driveHeld, tip)
		held := newEnteredHost(hostexec.NewLocal())

		var mu sync.Mutex
		var reports []string
		hosts := hostexec.GuardPass(hostexec.Map{heldHost: held}, func(host, op string) {
			mu.Lock()
			defer mu.Unlock()
			reports = append(reports, host+" "+op)
		})
		runner := New(Config{
			Store: s, Planner: &fakePlanner{}, Builder: &fakeBuilder{}, Checks: &driveChecks{store: s},
			Evidence: &fakeEvidence{store: s}, Getenv: func(string) string { return "" }, Now: runClock, Hosts: hosts,
		})
		t.Cleanup(func() {
			held.open()
			waitDrives(runner)
		})

		// The red run starts at the base and fakeEvidence stores it, and judging it fails applies the amendment. The applied
		// amendment, whose stored base is past its base, captures its green run and reproduction at the stored base, through
		// the held host, so that capture is the first call on it. The host is shut only once the amendment is applied and
		// capturing, with its green run not stored and no host call under way: the pass that starts the capture drive is
		// then the one that reaches the held host.
		amended, err := s.AmendEvidence(ctx, driveHeld, store.Amendment{
			Requirement: "R1", Item: amendedTestItem("b.go"), Reason: "the test moved",
		}, store.Maker{By: store.MakerOwner}, runClock())
		if err != nil {
			t.Fatalf("AmendEvidence: %v", err)
		}
		runner.passDrives(ctx)
		judge(t, s, amended.RedRun, 1, evidence.VerdictFails)
		runner.passDrives(ctx)
		epic, err := s.Epic(ctx, driveHeld)
		if err != nil {
			t.Fatalf("Epic before the host shuts: %v", err)
		}
		applied := amendmentOf(epic, amended.Seq)
		if applied.State != store.AmendmentCapturing {
			t.Fatalf("amendment A%d of the held epic before its host shuts is %q, want %q: applied and capturing",
				amended.Seq, applied.State, store.AmendmentCapturing)
		}
		if _, err = s.EvidenceRun(ctx, applied.GreenRun); !errors.Is(err, store.ErrNoEvidenceRun) {
			t.Fatalf("green run %s before the host shuts: error %v, want it not stored", applied.GreenRun, err)
		}
		if _, open, err := s.OpenHostCall(ctx, driveHeld); err != nil || open {
			t.Fatalf("host call under way before the host shuts = %t (error %v), want none", open, err)
		}
		held.shut.Store(true)

		passed := make(chan struct{})
		go func() {
			defer close(passed)
			runner.Pass(ctx)
		}()
		// The test waits for the capture's call to enter the held host, or for the pass to end. The drive the pass started
		// runs off the pass, so when the pass ends first, the test waits on that drive as well: it either enters the held
		// host, or ends without it, which fails the test with what the pass did. The test never waits on a host the drive
		// did not reach.
		select {
		case <-held.entered:
		case <-passed:
			underWay := runner.driving(driveHeld)
			drained := make(chan struct{})
			go func() {
				waitDrive(runner, driveHeld)
				close(drained)
			}()
			select {
			case <-held.entered:
			case <-drained:
				mu.Lock()
				reported := slices.Clone(reports)
				mu.Unlock()
				after, err := s.Epic(ctx, driveHeld)
				if err != nil {
					t.Fatalf("Epic after the pass: %v", err)
				}
				t.Fatalf(
					"the pass ended without entering %s: it reported host calls %v, "+
						"a drive was under way when it ended %t, and amendment A%d is %q",
					heldHost, reported, underWay, amended.Seq, amendmentOf(after, amended.Seq).State,
				)
			}
		}
		call, open, err := s.OpenHostCall(ctx, driveHeld)
		if err != nil {
			t.Fatalf("OpenHostCall: %v", err)
		}
		if !open || call.Call != "amendment capturing" || call.Host != heldHost {
			t.Errorf("open host call of the held epic = %+v (open %t), want the amendment's capturing call on %s",
				call, open, heldHost)
		}
		mu.Lock()
		if len(reports) != 0 {
			t.Errorf("host calls reported in the pass = %v, want none: the amendment's work is a drive", reports)
		}
		mu.Unlock()

		held.open()
		<-passed
		waitDrives(runner)
	})
}
