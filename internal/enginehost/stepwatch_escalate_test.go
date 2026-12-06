package enginehost

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/store"
)

// escalateOffered is an escalation that offers its step escalate and gives it no rulings.
func escalateOffered(context.Context) (StepEscalation, error) {
	return StepEscalation{Offered: true}, nil
}

// escalateNotOffered is an escalation that offers its step nothing and gives it no rulings.
func escalateNotOffered(context.Context) (StepEscalation, error) {
	return StepEscalation{}, nil
}

// verdictEnum returns the enum of the verdict property of a monitor schema.
func verdictEnum(t *testing.T, schema string) []string {
	t.Helper()
	var parsed struct {
		Properties struct {
			Verdict struct {
				Enum []string `json:"enum"`
			} `json:"verdict"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(schema), &parsed); err != nil {
		t.Fatalf("monitor schema is not JSON: %v", err)
	}
	return parsed.Properties.Verdict.Enum
}

// A step offered escalate is asked for it: its schema's verdict enum adds escalate, and its input's instruction names
// escalate, says a long-running command is compared with the measured durations and the rulings and escalated only when
// it runs well past its measured duration or a ruling shows it was cut before, and says churn is no commits for a long
// stretch or repeated commands or tests, and gives escalate in those cases.
func TestStepMonitorWatchEvidenceEscalateOffered(t *testing.T) {
	t.Parallel()
	want := []string{watchVerdictProgressing, watchVerdictLongCommand, watchVerdictLooping, watchVerdictWedged,
		watchVerdictEscalate}
	if got := verdictEnum(t, stepMonitorSchemaFor(true)); !slices.Equal(got, want) {
		t.Fatalf("offered verdict enum = %v, want %v", got, want)
	}
	clock := &watchLoopClock{at: watchEpoch()}
	haiku := watchEvidenceProgressing(1)
	r := watchEvidenceRun(clock, haiku, stepRunConfig{escalation: escalateOffered})
	clock.set(time.Minute)
	input := watchEvidenceCall(t, r, haiku)
	if schema := haiku.recorded()[0]; schema != stepMonitorSchemaFor(true) {
		t.Fatalf("offered step's monitor used schema %q, want the escalate schema", schema)
	}
	watchLoopWantContains(t, input,
		"- escalate: the step stops at once and is handed to its orchestrator with this evidence.",
		"For this implementer step, a long-running command is not churn for its length alone.",
		"Compare it with what this repository measured for such a command, and with the rulings on the task, ",
		"which measured_durations and rulings give.",
		"Give escalate for it only when it runs well past that measured duration, or ",
		"when a ruling shows the orchestrator cut such a command before.",
		"Churn is a long stretch of time with few or no commits, or repeated commands or tests: ",
		"rewriting or restating the same work, or rerunning the same failing or hanging tests.",
		"For churn, and for such a command, give escalate with no nudge first",
		"- wedged: stuck, no sign of recovery.",
	)
}

// A step not offered escalate has neither: its schema's verdict enum has the four verdicts, and its input's instruction
// does not name escalate, whatever its escalation gives.
func TestStepMonitorWatchEvidenceEscalateNotOffered(t *testing.T) {
	t.Parallel()
	want := []string{watchVerdictProgressing, watchVerdictLongCommand, watchVerdictLooping, watchVerdictWedged}
	if got := verdictEnum(t, stepMonitorSchemaFor(false)); !slices.Equal(got, want) {
		t.Fatalf("not offered verdict enum = %v, want %v", got, want)
	}
	for _, tc := range []struct {
		name       string
		escalation func(context.Context) (StepEscalation, error)
	}{
		{name: "no escalation"},
		{name: "escalation not offered", escalation: escalateNotOffered},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := &watchLoopClock{at: watchEpoch()}
			haiku := watchEvidenceProgressing(1)
			r := watchEvidenceRun(clock, haiku, stepRunConfig{escalation: tc.escalation})
			clock.set(time.Minute)
			input := watchEvidenceCall(t, r, haiku)
			if schema := haiku.recorded()[0]; schema != stepMonitorSchema {
				t.Fatalf("not offered step's monitor used schema %q, want the four-verdict schema", schema)
			}
			if strings.Contains(input, watchVerdictEscalate) {
				t.Fatalf("not offered step's input names escalate:\n%s", input)
			}
			watchLoopWantContains(t, input, "- "+watchVerdictWedged+": stuck, no sign of recovery.")
		})
	}
}

// An escalate reply is a verdict only on a step offered escalate: the parse of a step offered it gives the verdict, and
// the parse of any other refuses it as a verdict its step is not offered.
func TestStepWatchEscalateParseOnlyWhenOffered(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`{"verdict":"escalate","doing":"rerunning the same failing tests"}`)
	verdict, doing, err := parseStepMonitor(raw, true)
	if err != nil {
		t.Fatalf("offered: unexpected error %v", err)
	}
	if verdict != watchVerdictEscalate || doing != "rerunning the same failing tests" {
		t.Fatalf("offered: got (%q, %q), want escalate with its doing line", verdict, doing)
	}
	if _, _, err := parseStepMonitor(raw, false); !errors.Is(err, errStepMonitorVerdict) {
		t.Fatalf("not offered: error = %v, want a refused verdict", err)
	}
}

// An escalate verdict ends the watch's step at once, even with a nudge open: the action is end, with escalated.
func TestStepWatchEscalateAppliesAtOnce(t *testing.T) {
	t.Parallel()
	want := watchAction{Kind: watchActEnd, End: watchEndEscalated}

	w := watchNewAt(watchLoopModelLimit)
	w.event(watchAt(0), session.Started{})
	trip := watchWantDue(t, w, 5*time.Minute, watchTripPeriodic)
	if got := watchApply(w, 5*time.Minute, trip, watchVerdictEscalate); got != want {
		t.Fatalf("escalate with no nudge open: action %+v, want %+v", got, want)
	}

	w = watchNewAt(watchLoopModelLimit)
	w.event(watchAt(0), session.Started{})
	trip = watchWantDue(t, w, 5*time.Minute, watchTripPeriodic)
	watchNudgeLands(t, w, 5*time.Minute, trip, watchVerdictLooping)
	if got := watchApply(w, 10*time.Minute, trip, watchVerdictEscalate); got != want {
		t.Fatalf("escalate with a nudge open: action %+v, want %+v", got, want)
	}
}

// newWatchEscalateFixture returns a started fixture like newWatchLoopFixture, whose run tune configures before it
// starts: the escalation its monitor calls ask, and the worktree of a writing step.
func newWatchEscalateFixture(
	t *testing.T, caller haikuCaller, sessions *stepLoopSessions, tune func(cfg *stepRunConfig),
) *watchLoopFixture {
	t.Helper()
	s, _ := openStore(t)
	add := store.StepAdd{
		ID: stepLoopID, Agent: "implementer", Prompt: "do it", Schema: stepLoopSchema, Workspace: "/ws",
		Revision: "abc123", Worktree: "/wt", DoneValue: stepLoopDone,
	}
	ops := []store.EngineOp{store.EngineAdd{ID: stepLoopID, Dir: "/work", State: "working", Kind: store.KindStep}, add}
	if err := s.ApplyEngine(t.Context(), ops, time.Unix(1, 0)); err != nil {
		t.Fatalf("add step row: %v", err)
	}
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	sessions.writer = writer
	f := &watchLoopFixture{
		store:    s,
		sessions: sessions,
		clock:    &watchLoopClock{at: watchEpoch()},
		timers:   &stepDeadlineTimers{},
		done:     make(chan struct{}),
	}
	cfg := stepRunConfig{
		id: stepLoopID, schema: stepLoopSchema, doneValue: stepLoopDone, sessions: sessions, store: s, writer: writer,
		logger: slog.New(slog.DiscardHandler), now: f.clock.now, modelLimit: watchLoopModelLimit, haiku: caller,
		newTimer: f.timers.newTimer, host: hostexec.NewLocal(),
	}
	tune(&cfg)
	f.run = newStepRun(cfg)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() {
		defer close(f.done)
		f.run.run(ctx)
	}()
	return f
}

// An escalate verdict on a step offered it ends the step at once, with no nudge first, as escalated. Its reason is the
// watch evidence the monitor was given, the tagged parts without the instruction. Its worktree and commits are kept.
func TestStepWatchEscalateEndsEscalatedWithEvidence(t *testing.T) {
	t.Parallel()
	repo := stepGitTestRepo(t)
	start := stepGitTestRun(t, repo, "rev-parse", "HEAD")
	head := stepGitTestCommit(t, repo, map[string]string{"a.txt": "one\n"})
	haiku := &watchLoopHaiku{replies: []watchLoopReply{watchLoopVerdict(watchVerdictEscalate, watchLoopDoing)}}
	sessions := &stepLoopSessions{}
	f := newWatchEscalateFixture(t, haiku, sessions, func(cfg *stepRunConfig) {
		cfg.writing, cfg.dir, cfg.start = true, repo, start
		cfg.escalation = escalateOffered
	})
	f.event(0, session.Started{})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripPeriodic, watchVerdictEscalate, watchLoopDoing, false, "hold")
	stepDeadlineSettle(t, f.run)
	row := f.row(t)
	if row.End != "" {
		t.Fatalf("end = %q, want none: an escalate holds the step for its orchestrator", row.End)
	}
	if !row.LoopHeld || row.LoopStage != store.StepStageHeld {
		t.Fatalf("held = %v in stage %q, want the step held in stage %q", row.LoopHeld, row.LoopStage,
			store.StepStageHeld)
	}
	if got := sessions.interruptedIDs(); len(got) != 1 {
		t.Fatalf("interrupts = %d, want 1: an escalate interrupts the running turn, as a hold does", len(got))
	}
	if got := sessions.continuedTexts(); len(got) != 0 {
		t.Fatalf("continues = %q, want none: an escalate holds the step with no nudge first", got)
	}
	before, _, found := strings.Cut(haiku.recordedInputs()[0], stepMonitorInstructionEscalate)
	if !found {
		t.Fatal("the monitor's input does not close with the escalate instruction")
	}
	if want := strings.TrimRight(before, "\n"); row.LoopEscalated != want {
		t.Fatalf("escalation = %q, want the watch evidence %q", row.LoopEscalated, want)
	}
	watchLoopWantContains(t, row.LoopEscalated,
		"<why>\n", "<work_since_start>\n1 commits since the step started, oldest first:\n", "</recent_events>")
	if got := stepGitTestRun(t, repo, "rev-parse", "HEAD"); got != head {
		t.Fatalf("worktree HEAD = %s after the end, want the step's commit %s kept", got, head)
	}
	if _, err := os.Stat(repo); err != nil {
		t.Fatalf("worktree after the end: %v, want it kept", err)
	}
}

// An escalate reply on a step not offered it is refused as a verdict it is not offered: the call gives no verdict, its
// error is stored with the action retry, and the step keeps running. The monitor is asked again after its wait.
func TestStepWatchEscalateRefusedWhenNotOffered(t *testing.T) {
	t.Parallel()
	haiku := &watchLoopHaiku{replies: []watchLoopReply{
		watchLoopVerdict(watchVerdictEscalate, watchLoopDoing),
		watchLoopVerdict(watchVerdictProgressing, "reading the diff"),
	}}
	sessions := &stepLoopSessions{}
	f := newWatchEscalateFixture(t, haiku, sessions, func(cfg *stepRunConfig) {
		cfg.escalation = escalateNotOffered
	})
	f.event(0, session.Started{})

	f.tick(t, 5*time.Minute)
	verdicts := f.waitVerdicts(t, 1)
	watchLoopWantVerdict(t, verdicts[0], watchTripPeriodic, "", "", true, "retry")
	if !strings.Contains(verdicts[0].Error, `"escalate"`) {
		t.Fatalf("error = %q, want the refused verdict named", verdicts[0].Error)
	}
	if row := f.row(t); row.End != "" {
		t.Fatalf("end = %q, want the step still running", row.End)
	}
	if got := sessions.stoppedIDs(); len(got) != 0 {
		t.Fatalf("stops = %d, want none", len(got))
	}

	f.tick(t, 5*time.Minute+watchRetryFirst)
	verdicts = f.waitVerdicts(t, 2)
	watchLoopWantVerdict(t, verdicts[1], watchTripPeriodic, watchVerdictProgressing, "reading the diff", false, "none")
	for i, schema := range haiku.recorded() {
		if schema != stepMonitorSchema {
			t.Fatalf("monitor call %d used schema %q, want the four-verdict schema", i, schema)
		}
	}
}

// A looping or wedged verdict still nudges the step, and the next one ends it with that verdict as its end, on a step
// offered escalate and on one not offered it. Each call uses the schema its step is offered.
func TestStepWatchEscalateLoopingAndWedgedNudgeThenEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		verdict string
		offered bool
	}{
		{name: "looping not offered", verdict: watchVerdictLooping},
		{name: "wedged not offered", verdict: watchVerdictWedged},
		{name: "looping offered", verdict: watchVerdictLooping, offered: true},
		{name: "wedged offered", verdict: watchVerdictWedged, offered: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			haiku := &watchLoopHaiku{replies: []watchLoopReply{
				watchLoopVerdict(tc.verdict, watchLoopDoing),
				watchLoopVerdict(tc.verdict, "still going round"),
			}}
			sessions := &stepLoopSessions{}
			escalation := escalateNotOffered
			if tc.offered {
				escalation = escalateOffered
			}
			f := newWatchEscalateFixture(t, haiku, sessions, func(cfg *stepRunConfig) {
				cfg.escalation = escalation
			})
			f.event(0, session.Started{})

			f.tick(t, 5*time.Minute)
			verdicts := f.waitVerdicts(t, 1)
			watchLoopWantVerdict(t, verdicts[0], watchTripPeriodic, tc.verdict, watchLoopDoing, false, "nudge")
			f.turnEnd(5*time.Minute, session.TurnEnded{IsError: true, Subtype: "error_during_execution"})
			f.waitContinue(t)

			f.event(5*time.Minute, session.Started{})
			f.tick(t, 10*time.Minute)
			verdicts = f.waitVerdicts(t, 2)
			watchLoopWantVerdict(t, verdicts[1], watchTripPeriodic, tc.verdict, "still going round", false, "end")
			if row := f.waitEnd(t); row.End != tc.verdict {
				t.Fatalf("end = %q, want %q", row.End, tc.verdict)
			}
			for i, schema := range haiku.recorded() {
				if want := stepMonitorSchemaFor(tc.offered); schema != want {
					t.Fatalf("monitor call %d used schema %q, want the schema of its step", i, schema)
				}
			}
		})
	}
}
