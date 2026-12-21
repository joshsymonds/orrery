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

	"connectrpc.com/connect"
	"golang.org/x/sys/unix"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/owner"
	"github.com/joshsymonds/orrery/internal/journeys/released"
)

type detour struct {
	*delivery
	split atomic.Bool
}

// The two report writers overlap. Stagger their returns at the actual
// integration gate so a fast runner cannot combine two batches into one.
func deliveryDetour() journeys.Scenario {
	w := &detour{delivery: reportProject()}
	w.files[gateCheckScript] = strings.Replace(w.files[gateCheckScript], "exec go test", `
case "$(git log -1 --format=%s)" in
    "Merge T2 "*) echo T2 >"$HOME/report-gate" ;;
    "Merge T3 "*) echo T3 >"$HOME/report-gate" ;;
esac
exec go test`, 1)
	w.participant, w.finish = w.playReport, w.finishReports
	sc := w.scenario()
	sc.Name, sc.Smoke, sc.Groups = "delivery-detour", false, []string{"repair"}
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
		t.Structured, err = reportPlan()
	case t.role == "planner" && !w.split.Swap(true):
		if !reportProgress(t.Prompt) {
			t.Hold = true
			t.afterHold = func() { moveFact(t, "missing-recovery-progress", "") }
			return "", nil
		}
		moveFact(t, "report-recovery", satisfiedNote.FindStringSubmatch(t.Prompt)[1])
		t.Structured, err = reportSplit()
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
		t.Structured, err = reviewWithChanges(ctx, t, p, reportReview(t.rec.Snapshot()))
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
			t.rec.Emit(journeys.Event{Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok", Data: data})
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
		return jointTurnFailed(e) || e.Name == "missing-recovery-progress" || e.Name == "gate-order-failed" || e.Name == "combined" && e.Source == "director"
	})
	if err != nil || e.Name != "combined" {
		return errors.New("report delivery failed before fulfillment")
	}
	if err := w.rt.readTranscript(ctx, rec); err != nil {
		return err
	}
	r, err := owner.Read(ctx, w.rt.client, director.DesignID)
	if err != nil || !combinedReady(r) || fulfilledRevision(r) == "" || fulfilledRevision(r) != movedHead(rec.Snapshot(), "reports-verified") {
		return errors.New("fulfillment does not cite the reviewed publication")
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

func (w *detour) writeReport(ctx context.Context, t *turn) ([]byte, error) {
	all := reportTasks()
	i := slices.IndexFunc(all, func(r reportTask) bool { return strings.Contains(t.Prompt, "You implement task "+r.id+" ") })
	if i < 0 {
		return nil, errors.New("unexpected writer")
	}
	r := all[i]
	capture := "Capture: /usr/bin/env go test -overlay=" + r.file + "-overlay.json -count=1 -v -run '^" + r.test + "$' ."
	brief, err := readCaptureBrief(t.Prompt, capture, r.test)
	if err != nil {
		return nil, err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.base {
		return nil, errors.New("writer checkout differs from failed capture")
	}
	moveFact(t, "base-"+r.id, head)
	moveFact(t, "red-"+r.id, brief.receipt)
	if err := w.beforeWrite(ctx, t, r.id, head); err != nil {
		return nil, err
	}
	files := r.files()
	for i, body := range []string{"package main\n\n" + r.source + "\n", r.testSource()} {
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
	if r.id == "T3" {
		if err := awaitReport(ctx, t, "composed-T2"); err != nil {
			return nil, err
		}
	}
	return []byte(`{"status":"done"}`), nil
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
		t.rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Barrier, Name: "repair-held", Role: t.role, Attempt: t.Attempt, Phase: "hold"})
		if err := awaitReport(ctx, t, "composed-T3"); err != nil {
			return err
		}
		tasks, err := w.tasks(ctx)
		if err != nil || tasks[3].GetPlace() != "planned" || tasks[3].GetStage() != "" || tasks[5].GetPlace() != "implement" {
			return errors.New("consumer advanced during accounting repair")
		}
		t.rec.Emit(journeys.Event{Source: "peer", Kind: journeys.Barrier, Name: "repair-released", Role: t.role, Attempt: t.Attempt, Phase: "met"})
		return nil
	case "T5":
		return awaitReport(ctx, t, "repair-held")
	}
	tasks, err := w.tasks(ctx)
	if err != nil {
		return err
	}
	deps := []string{"T5"}
	if id == "T4" {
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
	moveFact(t, "writing-"+id, head)
	if id == "T2" {
		return awaitReport(ctx, t, "writing-T3")
	}
	if id == "T3" {
		return awaitReport(ctx, t, "writing-T2")
	}
	return nil
}
