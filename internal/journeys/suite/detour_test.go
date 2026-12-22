package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

type reportVariant string

const (
	detourHappy         reportVariant = "delivery-detour"
	detourDailyRequired reportVariant = "delivery-detour-daily-required"
	detourRequired      reportVariant = "delivery-detour-required"
	detourLong          reportVariant = "delivery-detour-long"
	detourRestart       reportVariant = "delivery-detour-restart"
	detourRepairs       reportVariant = "delivery-detour-repairs"
	detourStalled       reportVariant = "delivery-stalled"
	detourStalledAll    reportVariant = "delivery-stalled-all"
)

func (v reportVariant) ledgerRequired() bool {
	return v == detourRequired || v == detourDailyRequired
}

type detour struct {
	reportVariant
	*delivery
	split atomic.Bool
}

// The two report writers overlap. Stagger their returns at the actual
// integration gate so a fast runner cannot combine two batches into one.
func deliveryDetour(v reportVariant) journeys.Scenario {
	w := &detour{reportVariant: v, delivery: v.project()}
	w.files[gateCheckScript] = strings.Replace(w.files[gateCheckScript], "exec go test", `
case "$(git log -1 --format=%s)" in
    "Merge T2 "*) echo T2 >"$HOME/report-gate" ;;
    "Merge T3 "*) echo T3 >"$HOME/report-gate" ;;
esac
exec go test`, 1)
	w.participant, w.finish = w.playReport, w.finishReports
	if v == detourRepairs {
		w.configure = recordGates
	}
	sc := w.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = string(v), false, v == detourRestart, []string{"repair", "detours"}
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		return unix.Mkfifo(findingHome+"/report-gate", 0600)
	}
	return w.checkReports(sc)
}

func (w *detour) playReport(ctx context.Context, t *turn) (string, error) {
	var err error
	switch {
	case t.role == "planner" && !w.planned.Swap(true):
		t.Structured, err = w.plan()
	case t.role == "planner" && !w.split.Swap(true):
		if !satisfiedNote.MatchString(t.Prompt) {
			return "", errors.New("reassessment missing its baseline receipt")
		}
		if err := w.confirmRecovery(ctx); err != nil {
			return "", err
		}
		if !reportProgress(t.Prompt) {
			t.Hold = true
			t.afterHold = func() { moveFact(t, "missing-recovery-progress", "") }
			return "", nil
		}
		moveFact(t, "report-recovery", satisfiedNote.FindStringSubmatch(t.Prompt)[1])
		t.Structured, err = w.splitPlan()
	case w.reportVariant == detourRepairs && t.role == "judge":
		t.Structured, err = w.triageRepair(t)
	case w.reportVariant == detourRepairs && t.role == "implementer" && strings.HasPrefix(t.Prompt, sentBack):
		t.Structured, err = w.nextRepair(ctx, t)
	case t.role == "implementer":
		t.Structured, err = w.writeReport(ctx, t)
	case t.role == "verifier" && ordinaryReviewPrompt(t.Prompt):
		if err := w.noPublication(ctx); err != nil {
			return "", err
		}
		p, parseErr := parseOrdinaryReview(t.Prompt)
		if parseErr != nil {
			return "", parseErr
		}
		t.Structured, err = reviewWithChanges(ctx, t, p, w.reportReview(t.rec.Snapshot()))
		if err == nil && w.reportVariant == detourLong &&
			strings.Contains(p.brief.BeforeAfter, "--- PASS: TestAccounting/AllHistories ") {
			moveFact(t, "all-histories", p.brief.Candidate)
		}
	case t.role == "director" && strings.Contains(t.Prompt, combinedPrompt):
		head, readErr := approvedCandidate(t.rec.Snapshot())
		if readErr != nil || w.judged.Load() {
			return "", errors.New("missing fresh review")
		}
		if err := w.admissions(t); err != nil {
			return "", err
		}
		t.beforeJudgment = func() error {
			counts, err := released.VerifyReports(ctx, findingHome, head)
			if err != nil {
				return err
			}
			data, err := json.Marshal(counts)
			if err != nil {
				return err
			}
			t.rec.Emit(
				journeys.Event{
					Source:  "observer",
					Kind:    journeys.Proof,
					Name:    "publication",
					Outcome: "ok",
					Data:    data,
				},
			)
			moveFact(t, "reports-verified", head)
			return nil
		}
		return w.ordinaryFulfill(ctx, t)
	case t.role == "director":
		return w.standard(ctx, t)
	default:
		moveFact(t, "unexpected-detour-wake", "")
		return "", errors.New("unexpected delivery turn")
	}
	return string(t.Structured), err
}

func (w *detour) finishReports(ctx context.Context, rec journeys.Recorder) error {
	pipe, err := os.OpenFile(findingHome+"/report-gate", os.O_RDWR|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	defer func() { pipe.Close(); <-done }()
	go func() {
		defer close(done)
		for _, id := range []string{"T2", "T3"} {
			var got string
			if _, err := fmt.Fscanln(pipe, &got); errors.Is(err, os.ErrClosed) {
				return
			} else if err != nil || got != id {
				rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Barrier, Name: "gate-order-failed"})
				return
			}
			rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Barrier, Name: "composed-" + id, Phase: "met"})
		}
	}()
	e, err := rec.Await(ctx, func(e journeys.Event) bool {
		return jointTurnFailed(e) || e.Name == "missing-recovery-progress" || e.Name == "gate-order-failed" ||
			e.Name == "combined" && e.Source == "director"
	})
	if err != nil || e.Name != "combined" {
		w.recordStop(ctx, rec)
		return errors.New("report delivery failed before fulfillment")
	}
	if err := w.rt.readTranscript(ctx, rec); err != nil {
		return err
	}
	r, err := owner.Read(ctx, w.rt.client, director.DesignID)
	if err != nil || !combinedReady(r) || fulfilledRevision(r) == "" ||
		fulfilledRevision(r) != movedHead(rec.Snapshot(), "reports-verified") {
		return errors.New("fulfillment does not cite the reviewed publication")
	}
	if err := w.observeBehaviors(ctx, rec, fulfilledRevision(r)); err != nil {
		return err
	}
	if w.reportVariant == detourRepairs {
		if err := w.observeRepairGates(rec); err != nil {
			return err
		}
	}
	return errors.Join(w.measurementHistory(ctx, rec), gateFacts(ctx, w.rt, rec))
}

func awaitReport(ctx context.Context, t *turn, name string) error {
	e, err := t.rec.Await(ctx, func(e journeys.Event) bool { return e.Name == name || jointTurnFailed(e) })
	if err != nil || e.Name != name {
		return fmt.Errorf("missing %s", name)
	}
	return nil
}

// Compare the prompt's blocked work with the owner's live projection.
func (w *detour) confirmRecovery(ctx context.Context) error {
	resp, err := w.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return err
	}
	tasks := resp.Msg.GetBuildTasks()
	if len(tasks) != 4 || tasks[0].GetId() != "T1" || tasks[0].GetStage() != "implement" ||
		tasks[0].GetTone() != "mine" {
		return errors.New("expected the passing baseline to park T1")
	}
	for i, task := range tasks[1:] {
		if task.GetId() != fmt.Sprintf("T%d", i+2) || task.GetStage() != "" || task.GetPlace() != "planned" {
			return errors.New("dependent progressed before recovery")
		}
	}
	return w.noPublication(ctx)
}

func (w *detour) tasks(ctx context.Context) ([]*v1.EpicBuildTask, error) {
	resp, err := w.rt.client.Epics.Get(ctx, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		return nil, err
	}
	tasks := resp.Msg.GetBuildTasks()
	if len(tasks) != 6 || tasks[0].GetStatus() != "split" {
		return nil, errors.New("missing split")
	}
	for i, task := range tasks {
		if task.GetId() != fmt.Sprintf("T%d", i+1) {
			return nil, errors.New("missing task")
		}
	}
	return tasks, nil
}

// reportBrief matches the writer to its assignment and checks that the failed
// capture it was given ran on the checkout it is about to edit.
func (w *detour) reportBrief(t *turn) (reportTask, string, error) {
	all := w.assignments()
	i := slices.IndexFunc(
		all,
		func(r reportTask) bool { return strings.Contains(t.Prompt, "You implement task "+r.id+" ") },
	)
	if i < 0 {
		return reportTask{}, "", errors.New("unexpected writer")
	}
	r := all[i]
	capture := "Capture: /usr/bin/env go test -overlay=" + r.file + "-overlay.json -count=1 -v -run '^" + r.test + "$' ."
	brief, err := readCaptureBrief(t.Prompt, capture, r.test)
	if err != nil {
		return reportTask{}, "", err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.base {
		return reportTask{}, "", errors.New("writer checkout differs from failed capture")
	}
	moveFact(t, "base-"+r.id, head)
	moveFact(t, "red-"+r.id, brief.receipt)
	return r, head, nil
}

func (w *detour) writeReport(ctx context.Context, t *turn) ([]byte, error) {
	r, head, err := w.reportBrief(t)
	if err != nil {
		return nil, err
	}
	if w.reportVariant == detourRepairs && r.id == accountingTask {
		return w.firstRepair(t, r)
	}
	if err := w.beforeWrite(ctx, t, r.id, head); err != nil {
		return nil, err
	}
	files := r.files()
	for i, body := range []string{"package main\n\n" + r.source + "\n", w.committedTest(r)} {
		if _, err := t.call([]byte(body), "tee", "--", files[i]); err != nil {
			return nil, err
		}
	}
	if _, err := fanoutGit(t, "add", "--", files[0], files[1]); err != nil {
		return nil, err
	}
	if _, err := fanoutGit(t, "commit", "-qm", r.goal); err != nil {
		return nil, err
	}
	commit, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	moveFact(t, "written-"+r.id, commit)
	waitFor := ""
	switch {
	case w.ledgerRequired() && r.id == "T4":
		waitFor = "composed-T3"
	case !w.ledgerRequired() && r.id == "T3":
		waitFor = "composed-T2"
	}
	if waitFor != "" {
		if err := awaitReport(ctx, t, waitFor); err != nil {
			return nil, err
		}
	}
	return []byte(`{"status":"done"}`), nil
}

// committedTest is the test the writer commits beside its source. The stalled
// repair commits a narrower test, so its own gate passes and only the
// controller's capture of the agreed witness can reject the work.
func (v reportVariant) committedTest(r reportTask) string {
	if (v == detourStalled || v == detourStalledAll) && r.id == "T6" {
		r.assertion = `if got := account([]string{"b", "b", "a"}); len(got) != 2 { t.Fatal("adjacent redelivery", got) }`
	}
	return r.testSource()
}

func (r reportTask) testSource() string {
	if r.id == "T4" {
		return r.witness() + fanoutExample
	}
	return r.witness()
}

func (w *detour) beforeWrite(ctx context.Context, t *turn, id, head string) error {
	switch id {
	case "T6":
		if !strings.Contains(t.Prompt, "duplicate delivery") {
			return errors.New("missing actual accounting failure")
		}
		if w.reportVariant == detourStalledAll {
			if err := w.recordSplitHead(t, "after-split"); err != nil {
				return err
			}
		}
		t.rec.Emit(
			journeys.Event{
				Source:  "peer",
				Kind:    journeys.Barrier,
				Name:    "repair-held",
				Role:    t.role,
				Attempt: t.Attempt,
				Phase:   "hold",
			},
		)
		if err := w.awaitConsumer(ctx, t, head); err != nil {
			return err
		}
		tasks, err := w.tasks(ctx)
		if err != nil || tasks[3].GetPlace() != "planned" || tasks[3].GetStage() != "" ||
			tasks[5].GetPlace() != "implement" {
			return errors.New("consumer advanced during accounting repair")
		}
		if w.ledgerRequired() && (tasks[2].GetStage() != "" || tasks[2].GetPlace() != "planned") {
			return errors.New("ledger consumer advanced before repair")
		}
		t.rec.Emit(
			journeys.Event{
				Source:  "peer",
				Kind:    journeys.Barrier,
				Name:    "repair-released",
				Role:    t.role,
				Attempt: t.Attempt,
				Phase:   "met",
			},
		)
		return nil
	case "T5":
		if err := awaitReport(ctx, t, "repair-held"); err != nil {
			return err
		}
		if w.reportVariant == detourRestart {
			return w.restartWithReceipts(ctx, t)
		}
		return nil
	}
	tasks, err := w.tasks(ctx)
	if err != nil {
		return err
	}
	deps := []string{"T5"}
	if id == "T4" || id == "T3" && w.ledgerRequired() {
		deps = append(deps, "T6")
	} else if tasks[5].GetPlace() != "implement" || tasks[3].GetPlace() != "planned" || tasks[3].GetStage() != "" {
		return errors.New("expected a held repair and untouched consumer")
	}
	for i, dep := range deps {
		commit := movedHead(t.rec.Snapshot(), "written-"+dep)
		if commit == "" || tasks[i+4].GetPlace() != "integrated" {
			return errors.New("missing integrated prerequisite")
		}
		if _, err := fanoutGit(t, "merge-base", "--is-ancestor", commit, head); err != nil {
			return err
		}
	}
	if id == "T4" && w.ledgerRequired() {
		ledger := movedHead(t.rec.Snapshot(), "written-T3")
		if ledger == "" || tasks[2].GetPlace() != "integrated" {
			return errors.New("missing revised ledger prerequisite")
		}
		if _, err := fanoutGit(t, "merge-base", "--is-ancestor", ledger, head); err != nil {
			return err
		}
	}
	moveFact(t, "writing-"+id, head)
	if w.ledgerRequired() || w.reportVariant == detourStalled || w.reportVariant == detourStalledAll {
		return nil
	}
	if id == "T2" {
		return awaitReport(ctx, t, "writing-T3")
	}
	if id == "T3" {
		return awaitReport(ctx, t, "writing-T2")
	}
	return nil
}

// Crash only the controller while both real holders have their red receipts.
// Neither writer has edited its tree. After restart, the reports must still
// start on T5 alone and the reviewer must match both original receipt IDs.
func (w *detour) restartWithReceipts(ctx context.Context, t *turn) error {
	for _, phase := range []string{"before-restart", "after-restart"} {
		if phase == "after-restart" {
			if err := w.rt.CrashDaemon(); err != nil {
				return err
			}
			if err := w.rt.Restart(ctx, "daemon"); err != nil {
				return err
			}
		}
		tasks, err := w.tasks(ctx)
		if err != nil {
			return err
		}
		for _, task := range tasks[1:4] {
			if task.GetPlace() != "planned" || task.GetStage() != "" {
				return errors.New("dependent advanced without interface")
			}
		}
		for _, task := range tasks[4:] {
			if task.GetPlace() != "implement" {
				return errors.New("lost writer during recovery")
			}
		}
		moveFact(t, phase, "")
	}
	return nil
}

// On failure only, take one bounded owner snapshot before the private
// controller is torn down. Commands alone cannot tell which Task is held.
func (w *detour) recordStop(ctx context.Context, rec journeys.Recorder) {
	read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	resp, err := w.rt.client.Epics.Get(read, connect.NewRequest(&v1.EpicsGetRequest{Id: director.ChangeID}))
	if err != nil {
		rec.Emit(
			journeys.Event{Source: "owner", Kind: journeys.Protocol, Name: "stopped-tasks", Outcome: "unavailable"},
		)
		return
	}
	for _, step := range resp.Msg.GetSteps() {
		rec.Emit(detourStepStop(step))
	}
	for _, task := range resp.Msg.GetBuildTasks() {
		rec.Emit(detourStop(task))
	}
}

func detourStop(task *v1.EpicBuildTask) journeys.Event {
	return journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: "stopped-" + task.GetId(),
		Outcome: strings.Join([]string{task.GetStatus(), task.GetPlace(), task.GetStage(), task.GetTone()}, "/"),
	}
}

func (w *detour) awaitConsumer(ctx context.Context, t *turn, head string) error {
	switch {
	case w.reportVariant == detourStalledAll:
		return w.awaitRenderer(ctx, t, head)
	case w.reportVariant == detourStalled:
		return awaitReport(ctx, t, "writing-T3")
	case w.ledgerRequired():
		return awaitReport(ctx, t, "composed-T2")
	default:
		return awaitReport(ctx, t, "composed-T3")
	}
}

// A step can finish its checks while the owning Task is still waiting for
// the builder. Keep both projections from one read, without step output.
func detourStepStop(step *v1.EpicStep) journeys.Event {
	passed := 0
	for _, check := range step.GetChecks() {
		if check.GetOk() {
			passed++
		}
	}
	return journeys.Event{
		Source: "owner", Kind: journeys.Protocol, Name: "stopped-step-" + step.GetTask(),
		Outcome: fmt.Sprintf("%s/%s/%s gate=%s passed=%d/%d held=%t limited=%t",
			step.GetAgent(), step.GetStage(), step.GetEnd(), step.GetGateName(),
			passed, len(step.GetChecks()), step.GetHeld(), step.GetLimited()),
	}
}
