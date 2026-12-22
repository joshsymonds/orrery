package suite

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/inotify"
	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/director"
	"github.com/joshsymonds/orrery/internal/journeys/released"
	"github.com/joshsymonds/orrery/internal/planner"
)

const (
	siblingCase     = "delivery-sibling"
	siblingConflict = "delivery-sibling-conflict"
	// siblingQuestion is what the weekly writer reports once accounting lands beside it.
	siblingQuestion = "Weekly counts a retried Friday once only with T6's account. T6 is integrated but absent from this checkout. My edit is committed. Refresh the base."
	siblingRuling   = "T6 is composed on the Change branch and absent from T3's base. Move the committed weekly report onto it."
	// clearedQuestion is its second request, after giving up its overlapping repair.
	clearedQuestion = "Weekly no longer edits accounting. T6's version now applies cleanly. Refresh the base again."
	overlapRuling   = "Git refused the move because T3 also rewrote account. T6 owns that repair. Restore accounting.go to the task base, keep the weekly report and ask for the refresh again."
)

// sibling splits the prerequisite without noticing that weekly counts retries.
// Its writer therefore starts beside accounting, commits the right report and
// stays live while accounting lands. The same edit can pass only on the new
// base, so credit from the old checkout cannot be mistaken for progress.
//
// With conflict, that writer first repairs accounting itself. Git refuses to
// move its commit, and both versions must survive until a writer resolves it.
type sibling struct {
	*detour
	conflict bool
}

func deliverySibling(conflict bool) journeys.Scenario {
	w := &sibling{
		conflict: conflict,
		detour:   &detour{reportVariant: detourRequired, delivery: detourRequired.project()},
	}
	w.files[gateCheckScript] = strings.Replace(w.files[gateCheckScript], "exec go test", `
case "$(git log -1 --format=%s)" in
    "Merge T2 "*) echo T2 >"$HOME/report-gate" ;;
    "Merge T3 "*) echo T3 >"$HOME/report-gate" ;;
esac
exec go test`, 1)
	w.participant, w.finish = w.playSibling, w.finishReports
	sc := w.scenario()
	sc.Name, sc.Smoke, sc.Sad, sc.Groups = siblingCase, false, conflict, []string{"repair", "detours"}
	if conflict {
		sc.Name = siblingConflict
	}
	setup := sc.Setup
	sc.Setup = func(ctx context.Context, rec journeys.Recorder) error {
		if err := setup(ctx, rec); err != nil {
			return err
		}
		if err := installRefHook(w.rt.Repo, siblingHook); err != nil {
			return err
		}
		return unix.Mkfifo(findingHome+"/report-gate", 0o600)
	}
	return w.checkSibling(sc)
}

func (w *sibling) playSibling(ctx context.Context, t *turn) (string, error) {
	var err error
	switch {
	case w.blockedTurn(t):
		return w.playBlocked(t)
	case findingHeldTo(t, build.OrchestratorSchema):
		t.Structured, err = w.selectBase(t)
	case t.role == "planner" && w.planned.Load() && !w.split.Swap(true):
		t.Structured, err = w.splitEarly(ctx, t)
	case t.role == "implementer" && strings.Contains(t.Prompt, "You implement task T6 "):
		t.Structured, err = w.landAccounting(ctx, t)
	case t.role == "implementer" && strings.Contains(t.Prompt, "You implement task T3 "):
		events := t.rec.Snapshot()
		switch {
		case movedHead(events, "retained-T3") == "":
			t.Structured, err = w.retainWeekly(ctx, t)
		case w.conflict && movedHead(events, "cleared-T3") == "":
			t.Structured, err = w.clearOverlap(t)
		default:
			t.Structured, err = w.resumeWeekly(t)
		}
	case t.role == "director" && strings.Contains(t.Prompt, combinedPrompt):
		return w.fulfill(ctx, t)
	default:
		return w.playReport(ctx, t)
	}
	return string(t.Structured), err
}

func (w *sibling) splitEarly(ctx context.Context, t *turn) ([]byte, error) {
	receipt := blockedReceipt(t.rec.Snapshot())
	if !reportProgress(t.Prompt, receipt) {
		return nil, errors.New("recovery missing its blockage or progress")
	}
	if err := w.confirmRecovery(ctx); err != nil {
		return nil, err
	}
	moveFact(t, blockageSplit, receipt)
	return siblingSplit()
}

// siblingSplit frees weekly after the renderer alone, as the happy detour does.
// Greeting still waits for the ledger helper weekly provides.
func siblingSplit() ([]byte, error) {
	raw, err := detourHappy.splitPlan()
	if err != nil {
		return nil, err
	}
	var ret map[string]json.RawMessage
	if err := json.Unmarshal(raw, &ret); err != nil {
		return nil, err
	}
	actions := make([]planner.EngineAction, 0, 1)
	if err := json.Unmarshal(ret["actions"], &actions); err != nil {
		return nil, err
	}
	actions = append(actions, planner.EngineAction{
		Kind: "revise_dependencies", Args: `{"task":4,"depends_on":[3]}`,
		Reason: "T3 provides the ledger helper for greeting. T2 does not need it.",
	})
	if ret["actions"], err = json.Marshal(actions); err != nil {
		return nil, err
	}
	return json.Marshal(ret)
}

// commit writes the task's agreed source and test and commits them.
func (w *sibling) commit(t *turn, r reportTask, name string) error {
	if _, err := t.call([]byte(r.testSource()), "tee", "--", r.files()[1]); err != nil {
		return err
	}
	_, err := commitRepair(t, r, r.source, name)
	return err
}

// landAccounting holds the repair until weekly's edit is committed beside it.
func (w *sibling) landAccounting(ctx context.Context, t *turn) ([]byte, error) {
	r, _, err := w.reportBrief(t)
	if err != nil {
		return nil, err
	}
	hold := journeys.Event{
		Source: "peer", Kind: journeys.Barrier, Name: "repair-held", Role: t.role, Attempt: t.Attempt, Phase: "hold",
	}
	t.rec.Emit(hold)
	for _, name := range []string{"composed-T2", "retained-T3"} {
		if err := awaitReport(ctx, t, name); err != nil {
			return nil, err
		}
	}
	tasks, err := w.tasks(ctx)
	if err != nil {
		return nil, err
	}
	if tasks[2].GetPlace() != "implement" || tasks[5].GetPlace() != "implement" || tasks[3].GetPlace() != "planned" {
		return nil, errors.New("expected weekly and accounting live and greeting waiting")
	}
	hold.Name, hold.Phase = "repair-released", "met"
	t.rec.Emit(hold)
	if err := w.commit(t, r, "written-T6"); err != nil {
		return nil, err
	}
	return []byte(`{"status":"done"}`), nil
}

// weeklyBrief reads the engine's failed baseline without claiming which base
// the task will finally land on.
func (w *sibling) weeklyBrief(t *turn) (reportTask, ordinaryWriterBrief, error) {
	r := w.assignments()[1]
	capture := "Capture: /usr/bin/env go test -overlay=" + r.file + "-overlay.json -count=1 -v -run '^" + r.test + "$' ."
	brief, err := readCaptureBrief(t.Prompt, capture, r.test)
	return r, brief, err
}

// retainWeekly commits the report, outlives accounting's integration, and hands
// off. Everything it reads of its own checkout must still be the old base.
func (w *sibling) retainWeekly(ctx context.Context, t *turn) ([]byte, error) {
	r, brief, err := w.weeklyBrief(t)
	if err != nil {
		return nil, err
	}
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil || head != brief.base {
		return nil, errors.New("weekly did not start on its measured base")
	}
	moveFact(t, "early-base-T3", head)
	moveFact(t, "early-red-T3", brief.receipt)
	// The sibling's files must stay out of this checkout. The conflicting
	// writer has its own accounting.go, so only the test can show that.
	foreign := []string{"accounting.go", "accounting_test.go"}
	if w.conflict {
		own := "package main\n\n" + rejectedRepairs()[0].source + "\n"
		if _, err = t.call([]byte(own), "tee", "--", foreign[0]); err != nil {
			return nil, err
		}
		if _, err = fanoutGit(t, "add", "--", foreign[0]); err != nil {
			return nil, err
		}
		foreign = foreign[1:]
	}
	if err := w.commit(t, r, "retained-T3"); err != nil {
		return nil, err
	}
	if err := awaitReport(ctx, t, "written-T6"); err != nil {
		return nil, err
	}
	landed, err := w.awaitLanded(ctx, movedHead(t.rec.Snapshot(), "written-T6"))
	if err != nil {
		return nil, err
	}
	moveFact(t, "sibling-landed", landed)
	if head, err = fanoutGit(t, "rev-parse", "HEAD"); err != nil {
		return nil, err
	}
	dirty, err := fanoutGit(t, "status", "--porcelain")
	if err != nil || dirty != "" {
		return nil, errors.New("the live checkout changed under its writer")
	}
	if _, err = fanoutGit(t, append([]string{"diff", "--quiet", brief.base, "--"}, foreign...)...); err != nil {
		return nil, errors.New("accounting reached the live checkout")
	}
	moveFact(t, "stable-T3", head)
	return json.Marshal(map[string]string{"status": "needs_context", "question": siblingQuestion})
}

// Loose refs may disappear when Git packs them. A committed transaction
// signals the observer even when the directory of loose refs is absent.
// The controller still owns every ref and Git itself answers the ancestry query.
const siblingHook = `#!/usr/bin/env bash
set -eu
[[ $1 == committed ]] || exit 0
while read -r old new ref; do
    if [[ $ref == CHANGE_REF ]]; then
        printf '%s\n' "$new" >"$(dirname "$0")/sibling-tip"
    fi
done
`

// awaitLanded returns the Change branch once it contains commit. Subscribe
// before the first read so an integration between the two is not missed.
func (w *sibling) awaitLanded(ctx context.Context, commit string) (landed string, err error) {
	if commit == "" {
		return "", errors.New("missing the sibling's commit")
	}
	ref := w.changeRef()
	watch, err := inotify.New()
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, watch.Close()) }()
	if _, err = watch.Add(filepath.Join(w.rt.Repo, ".git", "hooks"), unix.IN_CLOSE_WRITE); err != nil {
		return "", err
	}
	name := strings.TrimPrefix(ref, filepath.Join(w.rt.Repo, ".git")+"/")
	for {
		out, gitErr := findingGitHost().Git(ctx, hostexec.GitCall{
			Dir: w.rt.Repo, Args: []string{"for-each-ref", "--contains=" + commit, "--format=%(objectname)", name},
		})
		if gitErr != nil {
			return "", errors.New("cannot read the Change branch")
		}
		if landed = strings.TrimSpace(string(out)); landed != "" {
			return landed, nil
		}
		moved := make(chan error, 1)
		go func() { moved <- rendererMoved(watch, "sibling-tip") }()
		select {
		case err = <-moved:
			if err != nil {
				return "", err
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// clearOverlap is the writer after the refused move. Its checkout must still be
// its own commit on the base its brief names, with that commit kept by name.
func (w *sibling) clearOverlap(t *turn) ([]byte, error) {
	_, brief, err := w.weeklyBrief(t)
	if err != nil {
		return nil, err
	}
	events := t.rec.Snapshot()
	retained := movedHead(events, "retained-T3")
	head, err := fanoutGit(t, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	ref := build.CarryRef(director.ChangeID, 3, 2)
	if !strings.Contains(t.Prompt, ref) || brief.base != movedHead(events, "early-base-T3") || head != retained {
		return nil, errors.New("the refused move lost the writer's commit, its base or its kept ref")
	}
	kept, err := fanoutGit(t, "rev-parse", "--verify", ref)
	if err != nil {
		return nil, err
	}
	if _, err = fanoutGit(t, "merge-base", "--is-ancestor", retained, kept); err != nil {
		return nil, errors.New("the kept ref does not hold the retained commit")
	}
	moveFact(t, "kept-T3", kept)
	repair := w.assignments()[4]
	if _, err = t.call([]byte("package main\n\n"+repair.base+"\n"), "tee", "--", repair.files()[0]); err != nil {
		return nil, err
	}
	if _, err = fanoutGit(t, "commit", "-qm", "Leave accounting to its own task", "--", repair.files()[0]); err != nil {
		return nil, err
	}
	if head, err = fanoutGit(t, "rev-parse", "HEAD"); err != nil {
		return nil, err
	}
	moveFact(t, "cleared-T3", head)
	return json.Marshal(map[string]string{"status": "needs_context", "question": clearedQuestion})
}

// selectBase names the composed sibling when a writer asks for it. When git
// refuses that move, the ruling says which edit to give up instead.
func (w *sibling) selectBase(t *turn) ([]byte, error) {
	events := t.rec.Snapshot()
	first := jointOne(events, jointNamed("base-selected")) < 0
	refused := "T3 could not move onto the new base " + movedHead(events, "sibling-landed")
	fact, ruling := "", map[string]any{
		"status":      "done",
		"decision":    "rerun",
		"writer":      "implementer",
		"after_tasks": []int{6},
		"reason":      siblingRuling,
	}
	switch {
	case first && movedHead(events, "stable-T3") != "" && strings.Contains(t.Prompt, siblingQuestion):
		fact = "base-selected"
	case w.conflict && !first && movedHead(events, "cleared-T3") != "" && strings.Contains(t.Prompt, clearedQuestion):
		fact = "base-reselected"
	case w.conflict && !first && strings.Contains(t.Prompt, refused):
		fact, ruling["reason"] = "move-refused", overlapRuling
		delete(ruling, "after_tasks")
	}
	if fact == "" || jointOne(events, jointNamed(fact)) >= 0 {
		return nil, errors.New("unexpected ruling")
	}
	moveFact(t, fact, "")
	return json.Marshal(ruling)
}

// resumeWeekly checks what the next writer actually received. The retained
// edit needs no correction, so it returns the controller's own merge.
func (w *sibling) resumeWeekly(t *turn) ([]byte, error) {
	r, brief, err := w.weeklyBrief(t)
	if err != nil {
		return nil, err
	}
	moveFact(t, "base-T3", brief.base)
	moveFact(t, "red-T3", brief.receipt)
	events := t.rec.Snapshot()
	if brief.base != movedHead(events, "sibling-landed") {
		return nil, errors.New("the handoff kept a stale base")
	}
	parents, err := fanoutGit(t, "rev-parse", "HEAD", "HEAD^1")
	if err != nil {
		return nil, err
	}
	head, parent, _ := strings.Cut(parents, "\n")
	if parent != brief.base {
		return nil, errors.New("the next checkout is not on the selected base")
	}
	retained := movedHead(events, "retained-T3")
	if _, err = fanoutGit(t, "merge-base", "--is-ancestor", retained, "HEAD"); err != nil {
		return nil, errors.New("the next checkout lost the retained commit")
	}
	files := r.files()
	if _, err = fanoutGit(t, "diff", "--quiet", retained, "--", files[0], files[1]); err != nil {
		return nil, errors.New("the retained edit changed in the move")
	}
	// Nothing but weekly may differ from the new base, committed or not.
	changed, err := fanoutGit(t, "diff", "--name-only", brief.base)
	if err != nil || changed != strings.Join(files, "\n") {
		return nil, errors.New("the next checkout does not match the new base")
	}
	moveFact(t, "writing-T3", brief.base)
	moveFact(t, "written-T3", head)
	return []byte(`{"status":"done"}`), nil
}

func (w *sibling) fulfill(ctx context.Context, t *turn) (string, error) {
	head, err := approvedCandidate(t.rec.Snapshot())
	if err != nil || w.judged.Load() {
		return "", errors.New("missing fresh review")
	}
	if err := w.siblingAdmissions(t); err != nil {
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
		t.rec.Emit(journeys.Event{
			Source: "observer", Kind: journeys.Proof, Name: "publication", Outcome: "ok", Data: data,
		})
		moveFact(t, "reports-verified", head)
		return nil
	}
	return w.ordinaryFulfill(ctx, t)
}

// siblingAdmissions expects one extra weekly capture, its baseline on the new base.
func (w *sibling) siblingAdmissions(t *turn) error {
	if err := w.checkGrants(t, "gate", []string{gateCheckScript}, w.gates()); err != nil {
		return err
	}
	if err := w.checkGrants(t, "reproduction", fanoutArgv("TestGreeting"), 5); err != nil {
		return err
	}
	if err := w.checkGrants(t, "baseline", fanoutArgv("TestAccounting"), 1); err != nil {
		return err
	}
	want := siblingCommands()
	for _, r := range w.assignments() {
		if err := w.checkGrants(t, r.file, r.assignment().Evidence.Capture, want[r.file+"-capture"]); err != nil {
			return err
		}
	}
	moveFact(t, "reports-admitted", "")
	return nil
}
