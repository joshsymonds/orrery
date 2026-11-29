package enginehost

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// The invented epics and steps of the share tests. Alpha's capture is the one beta's gatherer joins, and beta is the epic
// that joins it. evidenceShareStep is a running step that is no gatherer.
const (
	evidenceShareAlpha         = "share-alpha"
	evidenceShareBeta          = "share-beta"
	evidenceShareAlphaGatherer = "share-alpha-gatherer"
	evidenceShareBetaGatherer  = "share-beta-gatherer"
	evidenceShareStep          = "share-step"
)

// evidenceShareAt returns the time n seconds after the fake clock's epoch, 1700000000 seconds after the Unix epoch. Every time
// the share tests stamp is one of these, so nothing reads the wall clock.
func evidenceShareAt(n int64) time.Time {
	return time.Unix(1700000000+n, 0)
}

// evidenceShareStamp returns the text a line gives the time n seconds after the epoch.
func evidenceShareStamp(n int64) string {
	return evidenceShareAt(n).UTC().Format(time.RFC3339)
}

// evidenceShareNow is the clock the share tests give their runners. It reads no wall clock.
func evidenceShareNow() time.Time {
	return evidenceShareAt(100)
}

// evidenceShareAfter returns the After of the share tests' runners. The tests expect no runner to wait: their writes land and
// their judges answer at once. A wait that begins is reported, and its channel never ticks.
func evidenceShareAfter(t *testing.T) func(time.Duration) <-chan time.Time {
	t.Helper()
	return func(d time.Duration) <-chan time.Time {
		t.Errorf("a runner waited %v, which the share test does not expect", d)
		return make(chan time.Time)
	}
}

// evidenceShareNewTimer returns the NewTimer of the share tests' runners, under the same expectation as evidenceShareAfter.
func evidenceShareNewTimer(t *testing.T) func(time.Duration) (<-chan time.Time, func() bool) {
	t.Helper()
	return func(d time.Duration) (<-chan time.Time, func() bool) {
		t.Errorf("a runner armed a timer of %v, which the share test does not expect", d)
		return make(chan time.Time), func() bool { return true }
	}
}

// evidenceShareRig is what the share tests run over: the store, the Evidence that lists, attaches and judges, the Gatherers that
// start each epic's gatherer, and the steps each of them starts. The judges are evidenceRunSteps, whose judges are given in
// order, and the gatherers are gathererTestSteps.
type evidenceShareRig struct {
	st        *store.Store
	ev        *Evidence
	g         *Gatherers
	judges    *evidenceRunSteps
	gatherers *gathererTestSteps
}

// evidenceShareNew returns a rig over a new store, whose judge steps are judges, in order. Close runs when the test ends.
func evidenceShareNew(t *testing.T, judges ...evidenceRunJudge) evidenceShareRig {
	t.Helper()
	st := epicTestStore(t)
	rig := evidenceShareRig{st: st, judges: &evidenceRunSteps{judges: judges}, gatherers: &gathererTestSteps{}}
	deliveries := &captureTestDeliveries{}
	rig.g = NewGatherers(GatherersConfig{
		Store:    st,
		Steps:    rig.gatherers,
		Deliver:  deliveries.deliver,
		Getenv:   gathererTestGetenv(t, gathererTestRoles),
		Now:      evidenceShareNow,
		After:    evidenceShareAfter(t),
		NewTimer: evidenceShareNewTimer(t),
	})
	t.Cleanup(rig.g.Close)
	rig.ev = NewEvidence(EvidenceConfig{
		Store:     st,
		Steps:     rig.judges,
		StateDir:  t.TempDir(),
		Now:       evidenceShareNow,
		After:     evidenceShareAfter(t),
		NewTimer:  evidenceShareNewTimer(t),
		Briefs:    st,
		Gatherers: rig.g,
	})
	t.Cleanup(rig.ev.Close)
	return rig
}

// evidenceShareEpic stores the invented epic id in st, over repo at base.
func evidenceShareEpic(t *testing.T, st *store.Store, id, repo, base string) {
	t.Helper()
	created := evidenceShareAt(0)
	if err := st.CreateEpic(t.Context(), store.EpicRow{
		ID: id, Repository: repo, Base: base, Title: "Invented share epic", Intent: "Synthetic intent.",
		Care: "serious", Phase: "accepted", Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("store CreateEpic %s: %v", id, err)
	}
}

// evidenceShareBrief stores id as a waiting captured run of item in phase at commit, of epic, with a time limit of limit seconds.
// Its capture runs the cat command and keeps the marker file, and its conclusion is fixed.
func evidenceShareBrief(t *testing.T, st *store.Store, epic, id, item, phase, commit string, limit int64) {
	t.Helper()
	if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
		ID: id, Epic: epic, Item: item, Revision: commit, Phase: phase,
		Source: evidence.SourceCaptured, State: store.RunWaiting,
		Spec: evidence.Item{
			Capture: []string{"/bin/sh", "-c", "cat marker"}, Limit: limit, Artifacts: []string{"marker"},
			Conclusion: "the marker says head", Judge: "reviewer",
		},
		Created: evidenceShareAt(0),
	}); err != nil {
		t.Fatalf("AddEvidenceRun %s: %v", id, err)
	}
}

// evidenceShareRunning stores the two epics of the join tests over repo at head. Alpha holds one brief, alpha-brief, for its
// gatherer share-alpha-gatherer, which runs a granted capture that answers it. Beta holds two briefs, beta-1 and beta-2, for
// its gatherer share-beta-gatherer, and runs no capture. It returns the id of alpha's capture.
func evidenceShareRunning(t *testing.T, rig evidenceShareRig, repo, head string) string {
	t.Helper()
	ctx := t.Context()
	evidenceShareEpic(t, rig.st, evidenceShareAlpha, repo, head)
	evidenceShareEpic(t, rig.st, evidenceShareBeta, repo, head)
	evidenceShareBrief(t, rig.st, evidenceShareAlpha, "alpha-brief", "R1", evidence.PhaseRed, head, 60)
	// Beta's briefs ask for a longer limit than alpha's capture, which a join must leave as it is.
	evidenceShareBrief(t, rig.st, evidenceShareBeta, "beta-1", "R2", evidence.PhaseRed, head, 600)
	evidenceShareBrief(t, rig.st, evidenceShareBeta, "beta-2", "R3", evidence.PhaseRed, head, 600)
	if _, err := rig.st.StartEvidenceGatherer(
		ctx, evidenceShareAlpha, evidenceShareAlphaGatherer, evidenceShareAt(1),
	); err != nil {
		t.Fatalf("StartEvidenceGatherer %s: %v", evidenceShareAlphaGatherer, err)
	}
	if _, err := rig.st.StartEvidenceGatherer(
		ctx, evidenceShareBeta, evidenceShareBetaGatherer, evidenceShareAt(1),
	); err != nil {
		t.Fatalf("StartEvidenceGatherer %s: %v", evidenceShareBetaGatherer, err)
	}
	const capture = "share-join"
	if err := rig.st.AddCapture(ctx, store.Capture{
		ID: capture, Epic: evidenceShareAlpha, Repository: repo, Step: evidenceShareAlphaGatherer,
		Role: captureRoleGatherer, Runner: localRunnerName, Commit: head, Argv: []string{"/bin/sh", "-c", "cat marker"},
		Files: []string{"marker"}, Briefs: []string{"alpha-brief"}, Limit: 60, Created: evidenceShareAt(2),
	}); err != nil {
		t.Fatalf("AddCapture %s: %v", capture, err)
	}
	if err := rig.st.SetCaptureGrant(ctx, capture, "grant-join", "holder-join", evidenceShareAt(3)); err != nil {
		t.Fatalf("SetCaptureGrant %s: %v", capture, err)
	}
	return capture
}

// evidenceShareEnd records the end of the running capture id in st, as end says.
func evidenceShareEnd(t *testing.T, st *store.Store, id string, end store.EvidenceCapture) store.Capture {
	t.Helper()
	if err := st.RecordCaptureEnd(t.Context(), id, end); err != nil {
		t.Fatalf("RecordCaptureEnd %s: %v", id, err)
	}
	ended, err := st.Capture(t.Context(), id)
	if err != nil {
		t.Fatalf("Capture %s: %v", id, err)
	}
	return ended
}

// evidenceShareWantRun fails the test unless the run with id is stored in state, held by gatherer, and has been given to
// gatherers as many times as gatherers. An empty gatherer means no gatherer holds it.
func evidenceShareWantRun(t *testing.T, st *store.Store, id, state, gatherer string, gatherers int) {
	t.Helper()
	run, err := st.EvidenceRun(t.Context(), id)
	if err != nil {
		t.Fatalf("EvidenceRun %s: %v", id, err)
	}
	if run.State != state || run.Gatherer != gatherer || run.Gatherers != gatherers {
		t.Fatalf("run %s = state %q gatherer %q gatherers %d, want state %q gatherer %q gatherers %d",
			id, run.State, run.Gatherer, run.Gatherers, state, gatherer, gatherers)
	}
}

// evidenceShareCommitCaptures stores the captures the commit test lists in rig: two epics' captures at head in repo, one ended,
// one queued that was filed before a running capture with a grant, so the grant still puts the running one first, and one
// running at other. It returns the lines the captures at head are listed by, oldest first, each in its state.
func evidenceShareCommitCaptures(t *testing.T, rig evidenceShareRig, repo, head, other string) []string {
	t.Helper()
	ctx := t.Context()
	evidenceShareEpic(t, rig.st, evidenceShareAlpha, repo, head)
	evidenceShareEpic(t, rig.st, evidenceShareBeta, repo, head)
	evidenceShareBrief(t, rig.st, evidenceShareAlpha, "alpha-brief", "R1", evidence.PhaseRed, head, 60)
	evidenceShareBrief(t, rig.st, evidenceShareBeta, "beta-brief", "R2", evidence.PhaseGreen, head, 60)
	evidenceShareBrief(t, rig.st, evidenceShareAlpha, "other-brief", "R3", evidence.PhaseRed, other, 60)
	if _, err := rig.st.StartEvidenceGatherer(
		ctx, evidenceShareAlpha, evidenceShareAlphaGatherer, evidenceShareAt(1),
	); err != nil {
		t.Fatalf("StartEvidenceGatherer: %v", err)
	}

	ended := store.Capture{
		ID: "share-ended", Epic: evidenceShareAlpha, Repository: repo, Step: evidenceShareAlphaGatherer,
		Role: captureRoleGatherer, Runner: localRunnerName, Commit: head,
		Argv: []string{"/bin/sh", "-c", "go test ./..."}, Files: []string{"marker"}, Briefs: []string{"alpha-brief"},
		Limit: 60, Created: evidenceShareAt(1),
	}
	queued := store.Capture{
		ID: "share-queued", Epic: evidenceShareBeta, Repository: repo, Step: "share-beta-step",
		Role: captureRoleStep, Runner: localRunnerName, Commit: head,
		Argv: []string{"/bin/sh", "-c", "go test ./beta"}, Briefs: []string{"beta-brief"}, Limit: 60,
		Created: evidenceShareAt(2),
	}
	running := store.Capture{
		ID: "share-running", Epic: evidenceShareAlpha, Repository: repo, Step: evidenceShareAlphaGatherer,
		Role: captureRoleGatherer, Runner: localRunnerName, Commit: head,
		Argv: []string{"/bin/sh", "-c", "go test -run TestShare ./..."}, Briefs: []string{"alpha-brief"}, Limit: 60,
		Created: evidenceShareAt(3),
	}
	elsewhere := store.Capture{
		ID: "share-elsewhere", Epic: evidenceShareBeta, Repository: repo, Step: "share-beta-step",
		Role: captureRoleStep, Runner: localRunnerName, Commit: other,
		Argv: []string{"/bin/sh", "-c", "go test ./other"}, Briefs: []string{"other-brief"}, Limit: 60,
		Created: evidenceShareAt(4),
	}
	for _, capture := range []store.Capture{ended, running, queued, elsewhere} {
		if err := rig.st.AddCapture(ctx, capture); err != nil {
			t.Fatalf("AddCapture %s: %v", capture.ID, err)
		}
	}
	if err := rig.st.SetCaptureGrant(ctx, running.ID, "grant-share", "holder-share", evidenceShareAt(5)); err != nil {
		t.Fatalf("SetCaptureGrant: %v", err)
	}
	if err := rig.st.RecordCaptureEnd(ctx, ended.ID, store.EvidenceCapture{
		Exit: store.EnvironmentExit, NotCaptured: store.NotCapturedEnvironment, At: evidenceShareAt(6),
	}); err != nil {
		t.Fatalf("RecordCaptureEnd: %v", err)
	}

	want := []string{
		"share-ended: epic share-alpha, argv [\"/bin/sh\",\"-c\",\"go test ./...\"], runner local, files marker, " +
			"ended at " + evidenceShareStamp(6) + ", exit 75, timed out false, " +
			"not captured: exited 75 for its environment, answers alpha-brief (epic share-alpha, item R1, phase red)",
		"share-queued: epic share-beta, argv [\"/bin/sh\",\"-c\",\"go test ./beta\"], runner local, files none, " +
			"queued behind capture share-running for the commit's worktree, " +
			"answers beta-brief (epic share-beta, item R2, phase green)",
		"share-running: epic share-alpha, argv [\"/bin/sh\",\"-c\",\"go test -run TestShare ./...\"], runner local, " +
			"files none, running since " + evidenceShareStamp(5) +
			", answers alpha-brief (epic share-alpha, item R1, phase red)",
	}
	return want
}

// TestCapturesAtCommitListed stores captures of two epics at one commit, one ended, one queued and one running with a grant,
// and one running at another commit. The block of a brief at the commit lists the three, oldest first, each in its state, and
// not the fourth. ListCaptures gives the same three lines to the running gatherer of an epic, and refuses a caller that is not
// a running gatherer and a commit that does not resolve.
func TestCapturesAtCommitListed(t *testing.T) {
	t.Parallel()
	repo, head := captureTestRepo(t)
	other := stepGitTestCommit(t, repo, map[string]string{"marker": "other\n"})
	rig := evidenceShareNew(t)
	want := evidenceShareCommitCaptures(t, rig, repo, head, other)
	ctx := t.Context()
	for _, brief := range []struct{ id, item, phase string }{
		{"alpha-brief", "R1", evidence.PhaseRed},
		{"beta-brief", "R2", evidence.PhaseGreen},
	} {
		run, err := rig.st.EvidenceRun(ctx, brief.id)
		if err != nil {
			t.Fatalf("EvidenceRun %s: %v", brief.id, err)
		}
		row, err := rig.st.Epic(ctx, run.Epic)
		if err != nil {
			t.Fatalf("Epic %s: %v", run.Epic, err)
		}
		block, err := rig.g.briefText(ctx, row, run)
		if err != nil {
			t.Fatalf("block of %s: %v", brief.id, err)
		}
		section := "  captures at " + head + ", oldest first:\n    " + strings.Join(want, "\n    ") +
			"\n  earlier judged runs of " + brief.item + ", oldest first:"
		if !strings.Contains(block, section) {
			t.Errorf("block of %s lacks the captures at %s:\n%s\nwant:\n%s", brief.id, head, block, section)
		}
	}

	lines, err := rig.ev.ListCaptures(ctx, evidenceShareAlphaGatherer, head)
	if err != nil {
		t.Fatalf("ListCaptures by %s: %v", evidenceShareAlphaGatherer, err)
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Fatalf("ListCaptures = %q, want %q", lines, want)
	}

	if _, err = rig.ev.ListCaptures(ctx, evidenceShareStep, head); !errors.Is(err, ErrCapturesRefused) {
		t.Fatalf("ListCaptures by a caller that is no gatherer = %v, want ErrCapturesRefused", err)
	}
	if _, err = rig.ev.ListCaptures(ctx, evidenceShareAlphaGatherer, "no-such-commit"); !errors.Is(
		err, ErrCapturesRefused,
	) || !strings.Contains(err.Error(), "no-such-commit") {
		t.Fatalf("ListCaptures of an unresolved commit = %v, want ErrCapturesRefused naming it", err)
	}
	if _, err = rig.st.EndEvidenceGatherer(
		ctx, evidenceShareAlpha, evidenceShareAlphaGatherer, "done", evidenceShareAt(7),
	); err != nil {
		t.Fatalf("EndEvidenceGatherer: %v", err)
	}
	if _, err = rig.ev.ListCaptures(ctx, evidenceShareAlphaGatherer, head); !errors.Is(err, ErrCapturesRefused) {
		t.Fatalf("ListCaptures by an ended gatherer = %v, want ErrCapturesRefused", err)
	}
}

// TestJoinRunningCapture has beta's gatherer join its two briefs to alpha's running capture at their shared base. Beta's
// gatherer ends while the capture runs, and its joined briefs stay gathering. The capture then ends, and its end settles every
// brief it answers, alpha's and beta's, each of which is attached and judged once.
func TestJoinRunningCapture(t *testing.T) {
	t.Parallel()
	repo, head := captureTestRepo(t)
	rig := evidenceShareNew(t, evidenceRunHolds(), evidenceRunHolds(), evidenceRunHolds())
	capture := evidenceShareRunning(t, rig, repo, head)
	ctx := t.Context()

	joined, err := rig.ev.Attach(ctx, evidenceShareBetaGatherer, capture, []string{"beta-1", "beta-2"})
	if err != nil {
		t.Fatalf("Attach by %s: %v", evidenceShareBetaGatherer, err)
	}
	if len(joined) != 2 {
		t.Fatalf("Attach returned %d runs, want 2", len(joined))
	}
	for _, run := range joined {
		if run.State != store.RunGathering || run.Capture != "" {
			t.Fatalf("joined run %s = state %q capture %q, want gathering with no capture yet",
				run.ID, run.State, run.Capture)
		}
	}
	stored, err := rig.st.Capture(ctx, capture)
	if err != nil || stored.Limit != 60 {
		t.Fatalf(
			"capture %s limit after the join = %d, %v; want 60, the limit it was started with",
			capture,
			stored.Limit,
			err,
		)
	}

	released, err := rig.st.EndEvidenceGatherer(
		ctx, evidenceShareBeta, evidenceShareBetaGatherer, "returned", evidenceShareAt(6),
	)
	if err != nil || len(released) != 0 {
		t.Fatalf("EndEvidenceGatherer = %d released, %v; want the joined briefs kept for the running capture",
			len(released), err)
	}
	evidenceShareWantRun(t, rig.st, "beta-1", store.RunGathering, evidenceShareBetaGatherer, 0)
	evidenceShareWantRun(t, rig.st, "beta-2", store.RunGathering, evidenceShareBetaGatherer, 0)

	ended := evidenceShareEnd(t, rig.st, capture, store.EvidenceCapture{At: evidenceShareAt(7)})
	if err = rig.ev.Settle(ctx, ended); err != nil {
		t.Fatalf("Settle: %v", err)
	}
	for _, id := range []string{"alpha-brief", "beta-1", "beta-2"} {
		run := evidenceRunSettled(t, engineOf(rig.ev), rig.st, id)
		if run.Capture != capture || run.Verdict != "holds" {
			t.Fatalf("run %s = capture %q verdict %q, want capture %q holds", id, run.Capture, run.Verdict, capture)
		}
	}
	if n := rig.judges.startCount(); n != 3 {
		t.Fatalf("%d judge steps started, want one for each of the three briefs", n)
	}
}

// TestJoinRunningCaptureRefusesAnotherCommit has beta's gatherer try to join alpha's running capture to a brief of beta at
// another commit. The join is refused with ErrAttachRefused, which names both commits, and the brief stays waiting with no
// capture.
func TestJoinRunningCaptureRefusesAnotherCommit(t *testing.T) {
	t.Parallel()
	repo, head := captureTestRepo(t)
	other := stepGitTestCommit(t, repo, map[string]string{"marker": "other\n"})
	rig := evidenceShareNew(t)
	capture := evidenceShareRunning(t, rig, repo, head)
	evidenceShareBrief(t, rig.st, evidenceShareBeta, "beta-other", "R4", evidence.PhaseRed, other, 60)

	_, err := rig.ev.Attach(t.Context(), evidenceShareBetaGatherer, capture, []string{"beta-other"})
	if !errors.Is(err, ErrAttachRefused) || !strings.Contains(err.Error(), other) ||
		!strings.Contains(err.Error(), head) {
		t.Fatalf("Attach of capture %s at %s to a brief at %s = %v, want ErrAttachRefused naming both commits",
			capture, head, other, err)
	}
	evidenceShareWantRun(t, rig.st, "beta-other", store.RunWaiting, "", 0)
	if n := rig.judges.startCount(); n != 0 {
		t.Fatalf("%d judge steps started by a refused join, want none", n)
	}
}

// TestJoinRunningCaptureThatCapturesNothingWakesTheGatherer has beta's gatherer join its two briefs to alpha's running
// capture, then end while the capture runs. The capture then ends not captured. Its settle takes beta's briefs back to
// waiting, which wakes beta's gatherer, and the new gatherer takes them. No judge starts.
func TestJoinRunningCaptureThatCapturesNothingWakesTheGatherer(t *testing.T) {
	t.Parallel()
	repo, head := captureTestRepo(t)
	rig := evidenceShareNew(t)
	capture := evidenceShareRunning(t, rig, repo, head)
	ctx := t.Context()
	if _, err := rig.ev.Attach(ctx, evidenceShareBetaGatherer, capture, []string{"beta-1", "beta-2"}); err != nil {
		t.Fatalf("Attach by %s: %v", evidenceShareBetaGatherer, err)
	}
	if _, err := rig.st.EndEvidenceGatherer(
		ctx, evidenceShareBeta, evidenceShareBetaGatherer, "returned", evidenceShareAt(6),
	); err != nil {
		t.Fatalf("EndEvidenceGatherer: %v", err)
	}

	ended := evidenceShareEnd(t, rig.st, capture, store.EvidenceCapture{
		Exit: store.EnvironmentExit, NotCaptured: store.NotCapturedEnvironment, At: evidenceShareAt(7),
	})
	if err := rig.ev.Settle(ctx, ended); err != nil {
		t.Fatalf("Settle: %v", err)
	}

	// Beta's loop is what starts its gatherer, so once no loop of beta is under way and none is recorded, nothing will start one.
	betaLoopEnded := func() bool {
		rig.g.mu.Lock()
		defer rig.g.mu.Unlock()
		_, under := rig.g.loops[evidenceShareBeta]
		return !under
	}
	var running store.EvidenceGatherer
	waittest.UntilIdle(t, betaLoopEnded, "beta's gatherer is recorded as running", func() bool {
		var found bool
		var err error
		running, found, err = rig.st.RunningEvidenceGatherer(ctx, evidenceShareBeta)
		if err != nil {
			t.Fatalf("RunningEvidenceGatherer %s: %v", evidenceShareBeta, err)
		}
		return found
	})
	started := rig.gatherers.startedSteps()
	if len(started) != 1 || running.Step != started[0].ID {
		t.Fatalf("running gatherer of beta = step %q, want the one step started, %+v", running.Step, started)
	}
	evidenceShareWantRun(t, rig.st, "beta-1", store.RunGathering, running.Step, 1)
	evidenceShareWantRun(t, rig.st, "beta-2", store.RunGathering, running.Step, 1)
	evidenceShareWantRun(t, rig.st, "alpha-brief", store.RunGathering, evidenceShareAlphaGatherer, 0)
	if n := rig.judges.startCount(); n != 0 {
		t.Fatalf("%d judge steps started for a capture that captured nothing, want none", n)
	}
}
