package enginehost

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// leaveOtherEpic is an epic whose brief leaveOtherBrief is held by no gatherer, since no gatherer is woken for it.
const (
	leaveOtherEpic  = "leave-other-epic"
	leaveOtherBrief = "brief-other"
)

// leaveSecondBrief is the second brief of the joined capture test, which the gatherer holds with briefOpenRunID.
const leaveSecondBrief = "brief-2"

// errLeavePoolRefused is the error the gate pool answers every grant with in the leave tests, so each capture they start
// could not start.
var errLeavePoolRefused = errors.New("the pool refuses the grant")

// leaveNoTimer is the After of the leave tests. Its channel never fires, so a store retry waits on nothing that a test must
// wait out.
func leaveNoTimer(time.Duration) <-chan time.Time {
	return nil
}

// leaveNoTimerArm is the NewTimer of the leave tests. Its timer never fires, and stopping it does nothing.
func leaveNoTimerArm(time.Duration) (<-chan time.Time, func() bool) {
	return nil, func() bool { return true }
}

// leaveRig is what the leave tests run over: the store, the steps the gatherers start in, the gatherers and the evidence
// runner that leave and attach briefs, and the captures that gatherers and other steps start. capSteps holds the step rows
// the captures read their callers from.
type leaveRig struct {
	st        *store.Store
	steps     *briefOpenSteps
	gatherers *Gatherers
	evidence  *Evidence
	captures  *Captures
	capSteps  captureTestSteps
}

// leaveSetup stores gathererTestEpic over a repository with one waiting captured brief per id in briefs, and returns a rig
// over it whose captures run on pools. Its clock is fixed and its timers never fire, so a gatherer moves on only when a
// test ends it.
func leaveSetup(t *testing.T, pools PoolCommands, briefs ...string) leaveRig {
	t.Helper()
	st, steps, gatherers := briefOpenSetup(t, briefs...)
	stateDir := t.TempDir()
	ev := NewEvidence(EvidenceConfig{
		Store: st, Steps: steps, StateDir: stateDir, Briefs: st, Gatherers: gatherers,
		Now: briefOpenNow, After: leaveNoTimer, NewTimer: leaveNoTimerArm,
	})
	t.Cleanup(ev.Close)
	home := t.TempDir()
	stepGateWriteFile(t, filepath.Join(home, "orrery", "pools.toml"), stepGatePoolsText("gate"))
	capSteps := captureTestSteps{}
	captures := NewCaptures(CapturesConfig{
		Store: st, Steps: capSteps, Briefs: ev, Deliver: (&captureTestDeliveries{}).deliver, Pools: pools,
		Environ: gateEnv("XDG_CONFIG_HOME=" + home), StateDir: stateDir, GateStateDir: gateShortStateDir(t),
		Now: briefOpenNow, NewTimer: leaveNoTimerArm,
	})
	t.Cleanup(captures.Close)
	return leaveRig{
		st: st, steps: steps, gatherers: gatherers, evidence: ev, captures: captures, capSteps: capSteps,
	}
}

// startCapture has step, a running step, start a capture of briefOpenRunID at its commit, and returns it as stored. The
// capture is not waited for.
func (r leaveRig) startCapture(t *testing.T, step string) store.Capture {
	t.Helper()
	run, err := r.st.EvidenceRun(t.Context(), briefOpenRunID)
	if err != nil {
		t.Fatalf("EvidenceRun %s: %v", briefOpenRunID, err)
	}
	r.capSteps[step] = store.StepRow{ID: step}
	capture, err := r.captures.Capture(t.Context(), step, CaptureArgs{
		Commit: run.Revision, Argv: []string{"/bin/sh", "-c", "cat marker"}, Briefs: []string{briefOpenRunID},
	})
	if err != nil {
		t.Fatalf("Capture of %s for %s: %v", briefOpenRunID, step, err)
	}
	return capture
}

// awaitDelivered waits until the capture id has ended and been delivered to its step, which is after its briefs are
// settled, and returns it as stored.
func (r leaveRig) awaitDelivered(t *testing.T, id string) store.Capture {
	t.Helper()
	waittest.Until(t, nil, "capture "+id+" is delivered", func() bool {
		stored, err := r.st.Capture(t.Context(), id)
		return err == nil && stored.Delivered
	})
	stored, err := r.st.Capture(t.Context(), id)
	if err != nil {
		t.Fatalf("Capture %s: %v", id, err)
	}
	return stored
}

// leaveAwaitRunning waits until step is recorded as the running gatherer of gathererTestEpic, which the store records after
// the step starts.
func leaveAwaitRunning(t *testing.T, st *store.Store, step string) {
	t.Helper()
	waittest.Until(t, nil, "gatherer "+step+" is recorded as running", func() bool {
		running, found, err := st.RunningEvidenceGatherer(t.Context(), gathererTestEpic)
		return err == nil && found && running.Step == step
	})
}

// leaveWantOpenAt fails the test unless the briefs the store held open when the n-th gatherer started are the one brief,
// waiting, held by no gatherer, and left by the given number of gatherers.
func leaveWantOpenAt(t *testing.T, steps *briefOpenSteps, n, gatherers int) {
	t.Helper()
	open := steps.openAt(n)
	if len(open) != 1 || open[0].ID != briefOpenRunID || open[0].State != store.RunWaiting ||
		open[0].Gatherer != "" || open[0].Gatherers != gatherers {
		t.Fatalf("briefs open at gatherer %d's start = %+v, want the brief waiting with no gatherer, left by %d",
			n, open, gatherers)
	}
}

// leaveFind returns the run with id among runs, and whether it is there.
func leaveFind(runs []store.EvidenceRun, id string) (store.EvidenceRun, bool) {
	i := slices.IndexFunc(runs, func(run store.EvidenceRun) bool { return run.ID == id })
	if i < 0 {
		return store.EvidenceRun{}, false
	}
	return runs[i], true
}

// leaveAddOtherEpicBrief stores leaveOtherEpic over a repository, with the waiting captured brief leaveOtherBrief of that
// epic. No gatherer is woken for the epic.
func leaveAddOtherEpicBrief(t *testing.T, st *store.Store) {
	t.Helper()
	repo, base := captureTestRepo(t)
	created := time.Unix(1700000000, 0)
	if err := st.CreateEpic(t.Context(), store.EpicRow{
		ID: leaveOtherEpic, Repository: repo, Base: base, Title: "Other leave epic", Intent: "Synthetic intent.",
		Care: "serious", Phase: "accepted", Created: created, Changed: created,
	}); err != nil {
		t.Fatalf("store CreateEpic %s: %v", leaveOtherEpic, err)
	}
	if err := st.AddEvidenceRun(t.Context(), store.EvidenceRun{
		ID: leaveOtherBrief, Epic: leaveOtherEpic, Item: "R1", Revision: base, Phase: evidence.PhaseRed,
		Source: evidence.SourceCaptured, State: store.RunWaiting,
		Spec: evidence.Item{
			Capture: []string{"/bin/sh", "-c", "cat marker"}, Limit: 60, Conclusion: "the marker says head",
		},
		Created: created,
	}); err != nil {
		t.Fatalf("AddEvidenceRun %s: %v", leaveOtherBrief, err)
	}
}

// TestBriefLeftByJudgement holds one brief for five gatherers in turn. Each starts a capture that could not start, then
// ends with a note, so the brief goes back to waiting after each, counting the gatherer that left it. The sixth gatherer's
// block lists the five gatherers, each with how it ended, and the five captures that captured nothing, each with its
// reason. The sixth refuses a leave with an empty reason and one from a gatherer that is not running, then leaves the brief
// with a reason. The brief ends with the reason the leave gives, and the sixth gatherer is marked as having made progress, so
// its end starts no seventh gatherer for the brief.
func TestBriefLeftByJudgement(t *testing.T) {
	t.Parallel()
	const gatherers = 5
	r := leaveSetup(t, &fakeGatePools{err: errLeavePoolRefused}, briefOpenRunID)
	r.gatherers.Wake(t.Context(), gathererTestEpic)

	steps := make([]string, 0, gatherers)
	failed := make([]store.Capture, 0, gatherers)
	for n := 1; n <= gatherers; n++ {
		step := briefOpenAwaitStart(t, r.steps, n).ID
		leaveWantOpenAt(t, r.steps, n, n-1)
		leaveAwaitRunning(t, r.st, step)
		stored := r.awaitDelivered(t, r.startCapture(t, step).ID)
		if !strings.HasPrefix(stored.NotCaptured, "could not start: ") {
			t.Fatalf("capture %s of gatherer %d captured with reason %q, want it could not start",
				stored.ID, n, stored.NotCaptured)
		}
		steps = append(steps, step)
		failed = append(failed, stored)
		briefOpenEnd(t, r.steps, step, fmt.Sprintf("attempt %d could not start", n))
	}

	first := r.steps.startedSteps()[0].Prompt
	if !strings.Contains(first, "  earlier gatherers that held it, oldest first:\n    none\n"+
		"  earlier captures of it that captured nothing, oldest first:\n    none\n") {
		t.Fatalf("first gatherer's block lists history, want none for each list:\n%s", first)
	}
	sixth := briefOpenAwaitStart(t, r.steps, gatherers+1).ID
	leaveWantOpenAt(t, r.steps, gatherers+1, gatherers)
	prompt := r.steps.startedSteps()[gatherers].Prompt
	history := make([]string, 0, 1+len(steps))
	history = append(history, "  earlier gatherers that held it, oldest first:")
	for n, step := range steps {
		history = append(history, fmt.Sprintf("    %s ended: attempt %d could not start", step, n+1))
	}
	if !strings.Contains(prompt, strings.Join(history, "\n")+"\n") {
		t.Fatalf("sixth gatherer's block lacks the five gatherers, each with how it ended:\n%s", prompt)
	}
	for _, capture := range failed {
		reason := strings.ReplaceAll(capture.NotCaptured, "\n", "\n      ")
		line := fmt.Sprintf(
			"    %s by %s, argv [\"/bin/sh\",\"-c\",\"cat marker\"]: %s", capture.ID, capture.Step, reason,
		)
		if !strings.Contains(prompt, line+"\n") {
			t.Fatalf("sixth gatherer's block lacks capture %s with its reason %q:\n%s",
				capture.ID, capture.NotCaptured, prompt)
		}
	}

	leaveAwaitRunning(t, r.st, sixth)
	if _, err := r.evidence.Leave(t.Context(), sixth, "", []string{briefOpenRunID}); !errors.Is(err, ErrLeaveRefused) {
		t.Fatalf("Leave with an empty reason = %v, want ErrLeaveRefused", err)
	}
	if _, err := r.evidence.Leave(
		t.Context(), steps[gatherers-1], "the fixture is missing", []string{briefOpenRunID},
	); !errors.Is(err, ErrLeaveRefused) {
		t.Fatalf("Leave from ended gatherer %s = %v, want ErrLeaveRefused", steps[gatherers-1], err)
	}
	if run := briefOpenRun(t, r.st); run.State != store.RunGathering || run.Gatherer != sixth {
		t.Fatalf("brief after refused leaves = %s held by %q, want gathering for %s",
			run.State, run.Gatherer, sixth)
	}

	want := "left by evidence gatherer " + sixth + ": the fixture is missing"
	left, err := r.evidence.Leave(t.Context(), sixth, "the fixture is missing", []string{briefOpenRunID})
	if err != nil {
		t.Fatalf("Leave: %v", err)
	}
	if len(left) != 1 || left[0].ID != briefOpenRunID || left[0].State != briefOpenEnded ||
		left[0].NotCaptured != want {
		t.Fatalf("Leave returned %+v, want the brief ended not captured with %q", left, want)
	}
	if run := briefOpenRun(t, r.st); run.State != briefOpenEnded || run.NotCaptured != want || run.Gatherer != "" {
		t.Fatalf("brief after Leave = state %q not captured %q held by %q, want ended with %q, held by none",
			run.State, run.NotCaptured, run.Gatherer, want)
	}
	gatherer, found, err := r.st.EvidenceGathererOf(t.Context(), sixth)
	if err != nil || !found || !gatherer.Progress {
		t.Fatalf("gatherer %s = found %t, progress %t, err %v; want found and marked as having made progress",
			sixth, found, gatherer.Progress, err)
	}

	briefOpenEnd(t, r.steps, sixth, "the brief is left")
	waittest.Until(t, nil, "the gatherer loop ends", r.gatherers.idle)
	if got := len(r.steps.startedSteps()); got != gatherers+1 {
		t.Fatalf("started %d steps, want the six gatherers and no seventh for the brief it left", got)
	}
}

// TestBriefLeftByJudgementRefusalsChangeNothing makes three leaves that are refused: one that names no brief, one whose
// reason is blank, and one that names two briefs of two epics, both held by the gatherer. None changes the briefs or marks
// the gatherer as having made progress, so the gatherer that then ends having done nothing ends its brief not captured,
// with a reason that names the gatherer.
func TestBriefLeftByJudgementRefusalsChangeNothing(t *testing.T) {
	t.Parallel()
	r := leaveSetup(t, &fakeGatePools{}, briefOpenRunID)
	leaveAddOtherEpicBrief(t, r.st)
	r.gatherers.Wake(t.Context(), gathererTestEpic)
	step := briefOpenAwaitStart(t, r.steps, 1).ID
	leaveAwaitRunning(t, r.st, step)
	// The store does not check epics, so the gatherer's hold on the other epic's brief leaves only the engine's check to
	// refuse a leave of both briefs.
	if err := r.st.TakeEvidenceBrief(t.Context(), leaveOtherBrief, step); err != nil {
		t.Fatalf("TakeEvidenceBrief %s for %s: %v", leaveOtherBrief, step, err)
	}

	refusals := []struct {
		name   string
		reason string
		briefs []string
	}{
		{"no brief named", "the fixture is missing", nil},
		{"a blank reason", " \t ", []string{briefOpenRunID}},
		{"briefs of two epics", "the fixture is missing", []string{briefOpenRunID, leaveOtherBrief}},
	}
	for _, tc := range refusals {
		if _, err := r.evidence.Leave(t.Context(), step, tc.reason, tc.briefs); !errors.Is(err, ErrLeaveRefused) {
			t.Fatalf("Leave with %s = %v, want ErrLeaveRefused", tc.name, err)
		}
	}
	for _, id := range []string{briefOpenRunID, leaveOtherBrief} {
		run, err := r.st.EvidenceRun(t.Context(), id)
		if err != nil {
			t.Fatalf("EvidenceRun %s: %v", id, err)
		}
		if run.State != store.RunGathering || run.Gatherer != step || run.NotCaptured != "" {
			t.Fatalf("brief %s after refused leaves = state %q held by %q not captured %q, want gathering for %s",
				id, run.State, run.Gatherer, run.NotCaptured, step)
		}
	}
	gatherer, found, err := r.st.EvidenceGathererOf(t.Context(), step)
	if err != nil || !found || gatherer.Progress {
		t.Fatalf("gatherer %s = found %t, progress %t, err %v; want found and no progress",
			step, found, gatherer.Progress, err)
	}

	briefOpenEnd(t, r.steps, step, "nothing attached")
	waittest.Until(t, nil, "the brief ends not captured", func() bool {
		return briefOpenRun(t, r.st).State == briefOpenEnded
	})
	run := briefOpenRun(t, r.st)
	if !strings.Contains(run.NotCaptured, step) || run.Gatherer != "" {
		t.Fatalf("brief ended not captured %q held by %q, want a reason naming gatherer %s and held by none",
			run.NotCaptured, run.Gatherer, step)
	}
	waittest.Until(t, nil, "the gatherer loop ends", r.gatherers.idle)
}

// TestBriefLeftByJudgementJoinedCaptureIsProgress has a gatherer join a capture that another step started and that still
// runs, for one of the two briefs it holds, then end with nothing else. The joined brief stays gathering while the capture
// runs, and the gatherer's progress from the join sends the other brief back to waiting, rather than ending it not
// captured.
func TestBriefLeftByJudgementJoinedCaptureIsProgress(t *testing.T) {
	t.Parallel()
	r := leaveSetup(t, &fakeGatePools{queue: make(chan struct{})}, briefOpenRunID, leaveSecondBrief)
	const other = "leave-other-step"
	running := r.startCapture(t, other)
	r.gatherers.Wake(t.Context(), gathererTestEpic)
	step := briefOpenAwaitStart(t, r.steps, 1).ID
	leaveAwaitRunning(t, r.st, step)

	if _, err := r.evidence.Attach(t.Context(), step, running.ID, []string{briefOpenRunID}); err != nil {
		t.Fatalf("Attach of running capture %s: %v", running.ID, err)
	}
	briefOpenEnd(t, r.steps, step, "joined the running capture")
	// The second gatherer starts for the brief that the join left waiting. Should that brief end instead, no second
	// gatherer starts, so the wait ends on the brief's end and the test fails below rather than waiting for a start that
	// will not come.
	waittest.Until(t, nil, "the second gatherer starts, or the second brief ends", func() bool {
		if len(r.steps.startedSteps()) >= 2 {
			return true
		}
		run, err := r.st.EvidenceRun(t.Context(), leaveSecondBrief)
		return err == nil && run.State == briefOpenEnded
	})
	if len(r.steps.startedSteps()) < 2 {
		t.Fatalf("no second gatherer started, so brief %s ended rather than waiting for one", leaveSecondBrief)
	}

	open := r.steps.openAt(2)
	second, found := leaveFind(open, leaveSecondBrief)
	if !found || second.State != store.RunWaiting || second.Gatherers != 1 || second.NotCaptured != "" {
		t.Fatalf("brief %s at the second start = %+v (found %t), want it waiting, left by one gatherer, not ended",
			leaveSecondBrief, second, found)
	}
	joined, found := leaveFind(open, briefOpenRunID)
	if !found || joined.State != store.RunGathering || joined.Gatherer != step {
		t.Fatalf("brief %s at the second start = %+v (found %t), want it still gathering for %s while its capture runs",
			briefOpenRunID, joined, found, step)
	}
}
