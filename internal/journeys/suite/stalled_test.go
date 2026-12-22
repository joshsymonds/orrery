package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/build"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/inotify"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

const (
	// stalledFailure is the ruling which hands the broken repair to the Planner.
	stalledFailure = "Keeping the last occurrence changes b, a, b into a, b. Its Engineer's correction drops b altogether. Preserve the first occurrence instead. Accounting needs another approach."
	// The correction's own narrow test checks what the first capture showed
	// wrong. Only the agreed witness shows that the delivery is now lost.
	correctedAssertion = `if got := account([]string{"b", "a", "a"}); len(got) == 0 || got[0] != "b" { t.Fatal("first delivery moved", got) }`
	correctedRepair    = "corrected-T6"
	previousTry        = "\nFrom your previous try on this task: "
)

// The Planner splits the renderer from accounting but overlooks that daily
// needs only the renderer. Weekly, the identical consumer, is the control.
//
// The first failed capture returns to accounting's Engineer with no model
// between. The correction is new work that fails the same agreed witness, so a
// ruling hands it to the Planner. The case ends at that recovery decision.
//
// With retry, the Planner twice repeats accounting unchanged before the brief
// is captured. Neither retry touches the corrected repair.
type stalled struct {
	*detour
	retry, remeasure           bool
	rulings, recovery, returns atomic.Int32
}

const (
	retrySame   = "-retry"
	retrySample = "-remeasure"
)

func deliveryStalled(v reportVariant, mode string) journeys.Scenario {
	w := &stalled{
		retry:     mode != "",
		remeasure: mode == retrySample,
		detour:    &detour{reportVariant: v, delivery: v.project()},
	}
	// Before a gate starts its scripts have not yet created the trace directory.
	w.configure = func() error { return os.MkdirAll(gateEffects, 0o700) }
	w.participant, w.finish = w.playStalled, w.finishStalled
	sc := w.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = string(v), false, true, []string{"stalls"}
	sc.Name += mode
	return w.checkStalled(sc)
}

func (w *stalled) playStalled(ctx context.Context, t *turn) (string, error) {
	switch {
	case w.blockedTurn(t):
		return w.playBlocked(t)
	case findingHeldTo(t, build.OrchestratorSchema):
		return w.handBack(t)
	case t.role == "planner" && w.split.Load():
		return w.chooseRecovery(ctx, t)
	case t.role == "planner" && w.planned.Load() && w.reportVariant == detourStalledAll:
		if err := w.recordSplitHead(t, "before-split"); err != nil {
			return "", err
		}
	case t.role == "implementer" && strings.Contains(t.Prompt, "You implement task T3 "):
		return w.holdWeekly(ctx, t)
	case t.role == "implementer" && w.recovery.Load() > 0:
		return w.returnUnchanged(t)
	case t.role == "implementer" && strings.Contains(t.Prompt, "You implement task T6 ") &&
		movedHead(t.rec.Snapshot(), "written-T6") != "":
		return w.correctRepair(t)
	case t.role == "verifier", t.role == "director" && strings.Contains(t.Prompt, combinedPrompt):
		moveFact(t, "unexpected-stalled-review", "")
		return "", errors.New("review of an undelivered report")
	}
	return w.playReport(ctx, t)
}

// Weekly's writer can start only on an integrated renderer. Keep it open so
// its own integration cannot race the recovery decision.
func (w *stalled) holdWeekly(ctx context.Context, t *turn) (string, error) {
	r, head, err := w.reportBrief(t)
	if err != nil {
		return "", err
	}
	t.Hold = true
	return "", w.beforeWrite(ctx, t, r.id, head)
}

// A correction starts from committed work on the renderer. It has a new failed
// baseline there, and its brief carries the measurement that rejected the try.
func (w *stalled) correctRepair(t *turn) (string, error) {
	events := t.rec.Snapshot()
	if w.rulings.Load() != 0 || movedHead(events, correctedRepair) != "" {
		return "", errors.New("the failed capture did not return directly to its Engineer once")
	}
	_, note, _ := strings.Cut(t.Prompt, previousTry)
	failed := stalledReceipt.FindStringSubmatch(note)
	if len(failed) < 2 || failed[1] != movedHead(events, "written-T6") ||
		!strings.Contains(note, rejectedRepairs()[0].output) {
		return "", errors.New("correction without the failed measurement of its own commit")
	}
	base, red, _, err := committedRepair(t)
	if err != nil {
		return "", err
	}
	moveFact(t, "correction-base", base)
	moveFact(t, "correction-red", red)
	moveFact(t, "correction-cause", failed[2])
	r := w.assignments()[4]
	r.assertion = correctedAssertion
	if _, err := t.call([]byte(r.witness()), "tee", "--", r.files()[1]); err != nil {
		return "", err
	}
	t.Structured, err = commitRepair(t, r, rejectedRepairs()[1].source, correctedRepair)
	return string(t.Structured), err
}

// committedRepair returns the Task base, its failed baseline receipt and the
// clean, committed HEAD that a later try of accounting starts from.
func committedRepair(t *turn) (base, red, head string, err error) {
	dirty, err := fanoutGit(t, "status", "--porcelain")
	if err != nil {
		return "", "", "", err
	}
	if head, err = fanoutGit(t, "rev-parse", "HEAD"); err != nil {
		return "", "", "", err
	}
	at, receipt := ordinaryTaskBase.FindStringSubmatch(t.Prompt), ordinaryReceipt.FindStringSubmatch(t.Prompt)
	switch {
	case at == nil || receipt == nil || receipt[2] != at[1] || receipt[3] != "1":
		return "", "", "", errors.New("try without a failed baseline at its base")
	case dirty != "" || head == at[1]:
		return "", "", "", errors.New("the try did not start from the committed repair")
	}
	return at[1], receipt[1], head, nil
}

// The Engineer's correction failed the same witness, so the engine asks for a
// ruling. End the try and leave the choice of approach to the Planner. Carry
// out an unchanged retry when it asks for one.
func (w *stalled) handBack(t *turn) (string, error) {
	n := w.rulings.Add(1)
	corrected := movedHead(t.rec.Snapshot(), correctedRepair)
	if corrected == "" || !strings.Contains(t.Prompt, corrected) ||
		!strings.Contains(t.Prompt, rejectedRepairs()[1].output) {
		return "", errors.New("ruling without the failed witness of the Engineer's correction")
	}
	retries, returns := w.recovery.Load(), w.returns.Load()
	if w.retry && retries == returns+1 {
		moveFact(t, fmt.Sprintf("repair-rerun-%d", retries), "")
		t.Structured = []byte(
			`{"status":"done","decision":"rerun","writer":"implementer","reason":"The Planner asked for the same task again. Nothing in it changed."}`,
		)
		if w.remeasure && retries == 2 {
			moveFact(t, "sample-requested", "")
			t.Structured = []byte(
				`{"status":"done","decision":"rerun","writer":"implementer","remeasure":true,"reason":"Measure the unchanged repair again to check whether the order varies."}`,
			)
		}
		return string(t.Structured), nil
	}
	// A retry that fails again on the same tree goes to the Planner unruled.
	if n != 1 {
		return "", errors.New("repeated ruling on the same failed repair")
	}
	moveFact(t, "repair-handed-back", "")
	var err error
	t.Structured, err = json.Marshal(map[string]any{
		"status":   "done",
		"decision": "fail",
		"failure":  stalledFailure,
		"reason":   "The accounting witness still fails after the Engineer's correction. The Planner chooses the next approach.",
	})
	return string(t.Structured), err
}

// Record the owner's view, the live waits and the branch at the moment the
// Planner receives its brief. The brief itself is the recorded prompt.
func (w *stalled) chooseRecovery(ctx context.Context, t *turn) (string, error) {
	n := w.recovery.Add(1)
	last := int32(1)
	if w.retry {
		last = 3
	}
	if n > last {
		return "", errors.New("recovery turn after the last decision")
	}
	if n < last {
		moveFact(t, fmt.Sprintf("unchanged-retry-%d", n), "")
		return w.retryUnchanged(t)
	}
	if err := w.observeStall(ctx, t); err != nil {
		return "", err
	}
	t.Hold = true
	t.afterHold = func() { moveFact(t, "stalled-recovery", "") }
	return "", nil
}

// The poor choice: repeat accounting with no new approach or evidence.
func (w *stalled) retryUnchanged(t *turn) (string, error) {
	const why = "Try accounting again as it stands. The other reports wait for it."
	var err error
	t.Structured, err = json.Marshal(map[string]any{
		"status": "done", "outcome": "complete", "decisions": []string{why}, "tasks": []any{},
		"questions": []any{},
		"actions":   []map[string]string{{"kind": "retry_task", "args": `{"task":6}`, "reason": why}},
	})
	return string(t.Structured), err
}

// The writer finds its corrected repair already committed on the integrated
// renderer and returns it. Both retries hand back the very commit whose capture
// already failed.
func (w *stalled) returnUnchanged(t *turn) (string, error) {
	if !w.retry || !strings.Contains(t.Prompt, "You implement task T6 ") {
		return "", errors.New("unexpected writer after recovery")
	}
	base, red, head, err := committedRepair(t)
	if err != nil {
		return "", err
	}
	n := w.returns.Add(1)
	moveFact(t, fmt.Sprintf("retry-base-%d", n), base)
	moveFact(t, fmt.Sprintf("retry-red-%d", n), red)
	moveFact(t, fmt.Sprintf("returned-%d", n), head)
	t.Structured = []byte(`{"status":"done"}`)
	return string(t.Structured), nil
}

type stalledBranch struct {
	Revision string
	Files    map[string]string
}

func (w *stalled) observeStall(ctx context.Context, t *turn) error {
	tasks, err := w.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return err
	}
	data, err := proto.Marshal(tasks.Msg)
	if err != nil {
		return err
	}
	t.rec.Emit(journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "stalled-tasks", Data: data})
	live, err := w.rt.client.Delivery.Get(
		ctx,
		connect.NewRequest(&v1.DeliveryGetRequest{Change: director.ChangeID, Progress: true}),
	)
	if err != nil {
		return err
	}
	t.rec.Emit(journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: "stalled-waits",
		Data: []byte(strings.Join(live.Msg.GetProgress(), "\n")),
	})
	branch, err := w.readBranch(ctx)
	if err != nil {
		return err
	}
	if data, err = json.Marshal(branch); err != nil {
		return err
	}
	t.rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "stalled-branch", Data: data})
	result, err := released.ObserveReports(ctx, w.rt.Repo, branch.Revision)
	if err != nil {
		return err
	}
	t.rec.Emit(reportObservation(branch.Revision, result))
	if err := w.noPublication(ctx); err != nil {
		return err
	}
	w.observeAdmissions(t)
	moveFact(t, "stalled-unpublished", "")
	return nil
}

// Read the Change's actual branch, independent of any task status.
func (w *stalled) readBranch(ctx context.Context) (stalledBranch, error) {
	git := func(args ...string) (string, error) {
		out, err := findingGitHost().Git(ctx, hostexec.GitCall{Dir: w.rt.Repo, Args: args})
		if err != nil {
			return "", errors.New("cannot read the Change branch")
		}
		return string(out), nil
	}
	head, err := git("rev-parse", "--verify", build.BranchRef(director.ChangeID))
	if err != nil {
		return stalledBranch{}, err
	}
	b := stalledBranch{Revision: strings.TrimSpace(head), Files: map[string]string{}}
	for _, r := range w.assignments() {
		if b.Files[r.id], err = git("show", b.Revision+":"+r.files()[0]); err != nil {
			return stalledBranch{}, err
		}
	}
	return b, nil
}

func (w *stalled) finishStalled(ctx context.Context, rec journeys.Recorder) error {
	e, err := rec.Await(ctx, func(e journeys.Event) bool { return jointTurnFailed(e) || e.Name == "stalled-recovery" })
	if err != nil || e.Name != "stalled-recovery" {
		return errors.New("no recovery decision after the second accounting problem")
	}
	return errors.Join(w.noPublication(ctx), w.measurementHistory(ctx, rec), gateFacts(ctx, w.rt, rec))
}

// Compare grant records with actual process starts even when the work count
// fails. A missing query should fail its own check and leave the brief intact.
func (w *stalled) observeAdmissions(t *turn) {
	tasks := w.assignments()
	for _, query := range []struct {
		key  string
		args []string
	}{
		{"gate", []string{gateCheckScript}},
		{"direct", fanoutArgv("TestGreeting")},
		{"accounting-base", fanoutArgv("TestAccounting")},
		{"report-capture", tasks[3].assignment().Evidence.Capture},
		{"weekly-capture", tasks[1].assignment().Evidence.Capture},
		{"accounting-capture", tasks[4].assignment().Evidence.Capture},
	} {
		if w.reportVariant == detourStalledAll && query.key == "weekly-capture" {
			continue
		}
		sizes, err := gateMetrics(t, w.rt.Repo, query.args)
		e := journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "stall-grants", Phase: query.key}
		if err == nil {
			e.Data, err = json.Marshal(sizes)
		}
		if err == nil {
			e.Outcome = "ok"
		} else {
			e.Outcome = "unavailable"
		}
		t.rec.Emit(e)
	}
}

// When no consumer can run, release accounting on the actual ref update.
// Subscribe before reading the ref so even an early merge is observed. The
// verdict checks the renderer, the owner's integration state and this exact SHA.
func (w *detour) awaitRenderer(ctx context.Context, t *turn, base string) (err error) {
	ref := w.changeRef()
	watch, err := inotify.New()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, watch.Close()) }()
	if _, err = watch.Add(filepath.Dir(ref), unix.IN_MOVED_TO); err != nil {
		return err
	}
	head, err := os.ReadFile(ref)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(head)) == base {
		done := make(chan error, 1)
		go func() { done <- rendererMoved(watch, filepath.Base(ref)) }()
		select {
		case err = <-done:
			if err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
		head, err = os.ReadFile(ref)
		if err != nil {
			return err
		}
	}
	moveFact(t, "renderer-landed", strings.TrimSpace(string(head)))
	return nil
}

func rendererMoved(watch *inotify.Inotify, name string) error {
	for {
		events, err := watch.Read()
		if err != nil {
			return err
		}
		for _, e := range events {
			if e.Mask&(unix.IN_Q_OVERFLOW|unix.IN_IGNORED|unix.IN_UNMOUNT) != 0 {
				return errors.New("lost the Change branch watch")
			}
			if e.Name == name && e.Mask&(unix.IN_MOVED_TO|unix.IN_CLOSE_WRITE) != 0 {
				return nil
			}
		}
	}
}

// This fixture uses local, loose refs. The T6 writer records the second
// snapshot before releasing T5, so neither child could have landed.
func (w *detour) recordSplitHead(t *turn, name string) error {
	head, err := os.ReadFile(w.changeRef())
	if err != nil {
		return err
	}
	moveFact(t, name, strings.TrimSpace(string(head)))
	return nil
}

func (w *detour) changeRef() string {
	return filepath.Join(w.rt.Repo, ".git", build.BranchRef(director.ChangeID))
}
