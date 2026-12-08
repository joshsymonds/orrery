package enginehost

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/store"
)

// The controller tests' epic is stored on host b, and the controller's own host is named afterReleaseCtlController. Requirement
// afterReleaseCtlMarked holds an item marked after release, and afterReleaseCtlUnmarked holds the same item unmarked.
const (
	afterReleaseCtlEpic       = "afterrelease-ctl-epic"
	afterReleaseCtlHost       = "b"
	afterReleaseCtlController = "controller"
	afterReleaseCtlMarked     = "R1"
	afterReleaseCtlUnmarked   = "R2"
)

// afterReleaseCtlStore is the store the controller tests' Evidence writes its runs to. It reports the id of each run whose verdict
// it records on verdicts, so a test waits on that signal and never polls.
type afterReleaseCtlStore struct {
	EvidenceStore
	verdicts chan<- string
}

// RecordEvidenceVerdict records verdict for the run with id, and then reports id on the verdicts channel.
func (s afterReleaseCtlStore) RecordEvidenceVerdict(
	ctx context.Context, id string, verdict store.EvidenceVerdict,
) error {
	if err := s.EvidenceStore.RecordEvidenceVerdict(ctx, id, verdict); err != nil {
		return err
	}
	s.verdicts <- id
	return nil
}

// afterReleaseCtlFixture is the rig of the controller tests: an Evidence and the Captures that answer its briefs over one store.
// Epic afterReleaseCtlEpic is stored on host b, and its repository holds the commits first and second, whose trees differ. Host b
// and the controller's host are recorders over this machine. The judge steps answer their judges in turn.
type afterReleaseCtlFixture struct {
	st            *store.Store
	repo          string
	first, second string
	stateDir      string
	b, ctl        *hostexectest.Recorder
	verdicts      <-chan string
	ev            *Evidence
	captures      *Captures
}

// afterReleaseCtlNever is a timer that never fires, so the controller tests wait on the signals of their work, never a clock.
func afterReleaseCtlNever(time.Duration) <-chan time.Time { return make(chan time.Time) }

// afterReleaseCtlNewTimer is a timer that never fires, with a stop that reports it stopped, as afterReleaseCtlNever never fires.
func afterReleaseCtlNewTimer(time.Duration) (<-chan time.Time, func() bool) {
	return make(chan time.Time), func() bool { return true }
}

// newAfterReleaseCtlFixture returns a fixture over a scratch repository, in which afterReleaseCtlEpic is stored with its two
// Requirements, and whose judges answer in the order given. Its clock is fixed, and its timers never fire.
func newAfterReleaseCtlFixture(t *testing.T, judges ...evidenceRunJudge) afterReleaseCtlFixture {
	t.Helper()
	repo := stepGitTestRepo(t)
	first := stepGitTestCommit(t, repo, map[string]string{"marker": "head\n"})
	second := stepGitTestCommit(t, repo, map[string]string{"other": "more\n"})
	st := openTestStore(t, filepath.Join(t.TempDir(), "orrery.db"))
	created := time.Unix(1700000000, 0)
	marked := briefJudgeItem()
	marked.AfterRelease = true
	if err := st.CreateEpic(t.Context(), store.EpicRow{
		ID: afterReleaseCtlEpic, Repository: repo, Host: afterReleaseCtlHost, Title: "Synthetic after-release epic.",
		Intent: "Synthetic intent.", Care: "serious", Phase: "accepted", Created: created, Changed: created,
		Requirements: []store.EpicRequirement{
			{
				ID: afterReleaseCtlMarked, Text: "Synthetic requirement.", Evidence: "Synthetic evidence.",
				Kind: "test", Item: marked,
			},
			{
				ID: afterReleaseCtlUnmarked, Text: "Synthetic requirement.", Evidence: "Synthetic evidence.",
				Kind: "test", Item: briefJudgeItem(),
			},
		},
	}); err != nil {
		t.Fatalf("store CreateEpic: %v", err)
	}
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText("gate"))
	verdicts := make(chan string, len(judges))
	f := afterReleaseCtlFixture{
		st: st, repo: repo, first: first, second: second, stateDir: t.TempDir(),
		b:        hostexectest.NewRecorder(hostexec.NewLocal()),
		ctl:      hostexectest.NewRecorder(hostexec.NewLocal()),
		verdicts: verdicts,
	}
	hosts := hostexec.Map{afterReleaseCtlHost: f.b, afterReleaseCtlController: f.ctl}
	now := func() time.Time { return created }
	f.ev = NewEvidence(EvidenceConfig{
		Store:      afterReleaseCtlStore{EvidenceStore: st, verdicts: verdicts},
		Steps:      &evidenceRunSteps{judges: judges},
		Hosts:      hosts,
		Controller: afterReleaseCtlController,
		StateDir:   f.stateDir,
		Now:        now,
		After:      afterReleaseCtlNever,
		Briefs:     st,
	})
	t.Cleanup(f.ev.Close)
	f.captures = NewCaptures(CapturesConfig{
		Store:        st,
		Steps:        captureTestSteps{captureTestStep: {ID: captureTestStep}},
		Briefs:       f.ev,
		Deliver:      func(context.Context, DeliverRequest) error { return nil },
		Hosts:        hosts,
		Controller:   afterReleaseCtlController,
		Pools:        &fakeGatePools{},
		Environ:      gateEnv("XDG_CONFIG_HOME=" + home),
		StateDir:     f.stateDir,
		GateStateDir: gateShortStateDir(t),
		Now:          now,
		NewTimer:     afterReleaseCtlNewTimer,
	})
	t.Cleanup(f.captures.Close)
	return f
}

// afterReleaseCtlRun files a red run of requirement at revision through f's Evidence, asks for its capture through f's Captures
// as the running step does, and waits until the run's verdict is recorded, which the store signals. It returns the run as it
// ended and the capture the run was answered by, as stored.
func afterReleaseCtlRun(
	t *testing.T, f *afterReleaseCtlFixture, requirement, revision string,
) (store.EvidenceRun, store.Capture) {
	t.Helper()
	run, err := f.ev.Run(t.Context(), afterReleaseCtlEpic, requirement, revision, evidence.PhaseRed)
	if err != nil {
		t.Fatalf("Run(%s, %s): %v", requirement, revision, err)
	}
	asked, err := f.captures.Capture(t.Context(), captureTestStep, CaptureArgs{
		Commit: run.Revision, Argv: run.Spec.Capture, Briefs: []string{run.ID}, Files: run.Spec.Artifacts,
	})
	if err != nil {
		t.Fatalf("Capture of run %s: %v", run.ID, err)
	}
	if got := <-f.verdicts; got != run.ID {
		t.Fatalf("verdict recorded for run %s, want run %s", got, run.ID)
	}
	ended, err := f.st.EvidenceRun(t.Context(), run.ID)
	if err != nil {
		t.Fatalf("read evidence run %s: %v", run.ID, err)
	}
	stored, err := f.st.Capture(t.Context(), asked.ID)
	if err != nil {
		t.Fatalf("read capture %s: %v", asked.ID, err)
	}
	return ended, stored
}

// TestAfterReleaseControllerRunsOnController files two runs of the marked Requirement, at the two commits of the repository.
// Each run resolves its revision, has its capture's worktree added, its artifact read, and is judged on the controller's host,
// and the capture is stored with the controller's name as its Host. The second run's judge reads the trees of both its revision
// and the first's, which are read on the controller too, and it is judged afresh since their trees differ. Host b records no call.
func TestAfterReleaseControllerRunsOnController(t *testing.T) {
	t.Parallel()
	f := newAfterReleaseCtlFixture(t, briefJudgeHolds(briefJudgeReason), briefJudgeHolds(briefJudgeReason))
	first, firstCapture := afterReleaseCtlRun(t, &f, afterReleaseCtlMarked, f.first)
	second, secondCapture := afterReleaseCtlRun(t, &f, afterReleaseCtlMarked, f.second)

	for _, capture := range []store.Capture{firstCapture, secondCapture} {
		if capture.Host != afterReleaseCtlController {
			t.Errorf("capture %s is stored on host %q, want the controller %q", capture.ID, capture.Host,
				afterReleaseCtlController)
		}
	}
	ctl := f.ctl.Calls()
	for _, commit := range []string{f.first, f.second} {
		if !hostRoutingGitCall(ctl, f.repo, "rev-parse", "--verify", "--end-of-options", commit+"^{commit}") {
			t.Errorf("controller recorded no resolve of commit %s: %v", commit, ctl)
		}
		wt := captureWorktreePath(filepath.Join(f.stateDir, "evidence-worktrees"), f.repo, commit)
		if !hostRoutingGitCall(ctl, f.repo, "worktree", "add", "--detach", wt) {
			t.Errorf("controller recorded no worktree add of %s: %v", wt, ctl)
		}
		if artifact := filepath.Join(wt, "marker"); !hostRoutingCallAt(ctl, "ReadRooted", artifact) {
			t.Errorf("controller recorded no read of artifact %s: %v", artifact, ctl)
		}
	}
	if !hostRoutingGitCall(ctl, f.repo, "rev-parse", "--verify", "--end-of-options", f.first+"^{tree}") ||
		!hostRoutingGitCall(ctl, f.repo, "rev-parse", "--verify", "--end-of-options", f.second+"^{tree}") {
		t.Errorf("controller recorded no read of the trees the judge compares: %v", ctl)
	}
	if first.Verdict != evidence.VerdictHolds || second.Verdict != evidence.VerdictHolds {
		t.Errorf("verdicts %q and %q, want holds for both", first.Verdict, second.Verdict)
	}
	if second.Judges != 1 {
		t.Errorf("second run has %d judges, want its own judge since the trees differ", second.Judges)
	}
	if calls := f.b.Calls(); len(calls) != 0 {
		t.Errorf("host b recorded %d calls, want none: %v", len(calls), calls)
	}
}

// TestAfterReleaseControllerUnmarkedRunsOnEpicHost files a run of the Requirement that is not marked after release. It resolves,
// has its capture's worktree added and its artifact read on host b, the host the epic is stored on, and its capture is stored
// with an empty Host, as every capture before the controller ran them. The controller records no call.
func TestAfterReleaseControllerUnmarkedRunsOnEpicHost(t *testing.T) {
	t.Parallel()
	f := newAfterReleaseCtlFixture(t, briefJudgeHolds(briefJudgeReason))
	run, capture := afterReleaseCtlRun(t, &f, afterReleaseCtlUnmarked, f.first)

	if run.Verdict != evidence.VerdictHolds {
		t.Errorf("verdict %q, want holds", run.Verdict)
	}
	if capture.Host != "" {
		t.Errorf("capture %s is stored on host %q, want an empty host for the epic's", capture.ID, capture.Host)
	}
	calls := f.b.Calls()
	if !hostRoutingGitCall(calls, f.repo, "rev-parse", "--verify", "--end-of-options", f.first+"^{commit}") {
		t.Errorf("host b recorded no resolve of commit %s: %v", f.first, calls)
	}
	wt := captureWorktreePath(filepath.Join(f.stateDir, "evidence-worktrees"), f.repo, f.first)
	if !hostRoutingGitCall(calls, f.repo, "worktree", "add", "--detach", wt) {
		t.Errorf("host b recorded no worktree add of %s: %v", wt, calls)
	}
	if artifact := filepath.Join(wt, "marker"); !hostRoutingCallAt(calls, "ReadRooted", artifact) {
		t.Errorf("host b recorded no read of artifact %s: %v", artifact, calls)
	}
	if calls := f.ctl.Calls(); len(calls) != 0 {
		t.Errorf("controller recorded %d calls, want none: %v", len(calls), calls)
	}
}
