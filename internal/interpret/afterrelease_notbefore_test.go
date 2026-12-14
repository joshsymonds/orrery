package interpret

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hostexec/hostexectest"
	"github.com/joshsymonds/orrery/internal/store"
)

// The names the batch walk gives its two hosts. The epic lives on notBeforeEpicHost, which is not the controller's.
const (
	notBeforeController = "controller"
	notBeforeEpicHost   = "b"
)

// notBeforeRequirement returns the Requirement id, with the text given, whose evidence item is marked read after release
// when marked is set. Its item captures a script and holds when its judge passes.
func notBeforeRequirement(id, text string, marked bool) store.ChangeRequirement {
	return store.ChangeRequirement{
		ID:       id,
		Text:     text,
		Kind:     "test",
		Evidence: "a judge reads the run",
		Item: evidence.Item{
			Capture: []string{"scripts/check"}, Limit: 60, Artifacts: []string{}, Supplied: []string{},
			Conclusion: text, Judge: "a judge", AfterRelease: marked,
		},
	}
}

// notBeforeTask returns a task of the walk, titled title and on file, that claims requirement and carries its evidence
// item.
func notBeforeTask(title, file string, requirement store.ChangeRequirement) store.EpicTaskInput {
	return store.EpicTaskInput{
		Title: title, Deliverable: "the runner", Files: []string{file}, Requirements: []string{requirement.ID},
		Gate: "check", Evidence: requirement.Item,
	}
}

// newHostedWalkWorld returns an integrate world whose epic lives on notBeforeEpicHost, not on the controller's host. Its
// Requirements are R1, unmarked, and R2, marked read after release. Its runner resolves each host name to a recorder over
// a local host, and the recorders of the controller's host and of the epic's are returned.
func newHostedWalkWorld(t *testing.T) (*integrateWorld, *hostexectest.Recorder, *hostexectest.Recorder) {
	t.Helper()
	s, path := openNodeStore(t)
	marked := notBeforeRequirement("R2", "the release lands", true)
	marked.Item.Kind = evidence.KindTest
	marked.Item.Tests = []string{"release_test.go"}
	repo, base := nodeRepo(t)
	nodeGit(t, repo, "update-ref", integrateBranch, base)
	if err := s.CreateEpic(context.Background(), store.ChangeRow{
		ID: runEpic, Host: notBeforeEpicHost, Repository: repo, Base: base, Title: "Integrate the marked batch",
		Phase: runPhase, Created: runClock(), Changed: runClock(), Gates: nodeGates(),
		DoneGates: []string{integrateDoneGate}, Requirements: []store.ChangeRequirement{
			notBeforeRequirement("R1", "the runner runs", false),
			marked,
		},
	}); err != nil {
		t.Fatalf("CreateEpic: %v", err)
	}
	controller := hostexectest.NewRecorder(hostexec.NewLocal())
	epicHost := hostexectest.NewRecorder(hostexec.NewLocal())
	fakes := newNodeFakes(s)
	cfg := nodeConfig(s, fakes)
	cfg.Hosts = hostexec.Map{notBeforeController: controller, notBeforeEpicHost: epicHost}
	cfg.Controller = notBeforeController
	runner := New(cfg)
	fakes.steps.wake = runner.Wake
	logs := &bytes.Buffer{}
	runner.logger = slog.New(slog.NewTextHandler(logs, nil))
	return &integrateWorld{
		t: t, s: s, path: path, repo: repo, base: base, fakes: fakes, runner: runner, logs: logs,
	}, controller, epicHost
}

// TestAfterReleaseNotBeforePromptTellsTheStep: the verification prompt of a batch whose Requirements include one marked
// read after release gives that Requirement a line saying the release's last step reads it, so no verification captures
// it before release, and a choice naming it captures nothing. The unmarked Requirement gets no such line, and the role
// text says the same in its own sentence.
func TestAfterReleaseNotBeforePromptTellsTheStep(t *testing.T) {
	t.Parallel()
	marked := notBeforeRequirement("R2", "the release lands", true)
	unmarked := notBeforeRequirement("R1", "the runner runs", false)
	prompt, err := verifyPrompt(verifyFacts{
		what: "the candidate of " + integrateBatch, base: "base-1", head: "head-1",
		requirements: []store.ChangeRequirement{unmarked, marked},
	})
	if err != nil {
		t.Fatalf("verifyPrompt: %v", err)
	}
	unmarkedItem, errUnmarked := json.Marshal(unmarked.Item)
	markedItem, errMarked := json.Marshal(marked.Item)
	if errUnmarked != nil || errMarked != nil {
		t.Fatalf("encode items: %v, %v", errUnmarked, errMarked)
	}
	want := "\n## Requirements\n" +
		"- R1: the runner runs\n  evidence: a judge reads the run\n  kind: test\n" +
		"  evidence item: " + string(unmarkedItem) + "\n" +
		"- R2: the release lands\n  evidence: a judge reads the run\n  kind: test\n" +
		"  evidence item: " + string(markedItem) + "\n" +
		afterReleaseLine + "\n" +
		"\n## Captured whatever you choose\n"
	if !strings.Contains(prompt, want) {
		t.Errorf("prompt lacks the Requirements section %q:\n%s", want, prompt)
	}
	const sentence = "A Requirement whose evidence item is marked read after release is read by the release's last step"
	if !strings.Contains(verifyRole, sentence) {
		t.Errorf("role text lacks %q:\n%s", sentence, verifyRole)
	}
}

// walkHostedBatch walks the batch of w, a hosted world with task 1 claiming the marked R2 and task 2 the unmarked R1, to
// passed: both tasks are planned and accepted, the batch's Done gate passes, R1's capture passes, and the pass that advances
// the branch runs. It returns the batch's candidate.
func walkHostedBatch(t *testing.T, w *integrateWorld) string {
	t.Helper()
	first := w.commit(w.base, "internal/a/x.go", "one\n")
	second := w.commit(w.base, "b.go", "two\n")
	w.pass()
	completeTurn(t, w.s, store.PlannerTurnResult{
		Decisions: []string{}, Tasks: []store.EpicTaskInput{
			notBeforeTask("first", "internal/a/x.go", notBeforeRequirement("R2", "the release lands", true)),
			notBeforeTask("second", "b.go", notBeforeRequirement("R1", "the runner runs", false)),
		},
		Outline: "two tasks", Outcome: "complete",
	})
	w.pass()
	w.accept(1, w.base, first)
	w.accept(2, w.base, second)
	w.pass()
	candidate := w.candidate(integrateBatch)
	w.endGate(integrateBatch, 0, "")
	w.pass()
	w.endCapture(integrateBatch)
	w.pass()
	return candidate
}

// TestAfterReleaseNotBeforeOffControllerBatch: an epic stored on a host other than the controller's, with R2 marked read
// after release and R1 unmarked, and a task claiming R2, walks its integrate batch to passed with no pass error, starts no
// run of R2 before its landing, captures R1 at the candidate as before, and never has the controller's host resolve the
// candidate while the epic's host does. Each claim is a subtest on a world of its own.
func TestAfterReleaseNotBeforeOffControllerBatch(t *testing.T) {
	t.Parallel()
	t.Run("walks to passed with no pass error and the epic not landed", func(t *testing.T) {
		t.Parallel()
		w, _, _ := newHostedWalkWorld(t)
		candidate := walkHostedBatch(t, w)
		if epic := epicOf(t, w.s); epic.Host != notBeforeEpicHost {
			t.Fatalf("epic host = %q, want %q", epic.Host, notBeforeEpicHost)
		}
		if run := runAt(t, w.s, integrateBatch); run.State != store.NodeEnded || run.Outcome != "passed" {
			t.Errorf("batch = %+v, want ended passed", run)
		}
		if epic := epicOf(t, w.s); epic.StoredBase != candidate || !epic.Landing.IsZero() {
			t.Errorf("stored base %q and landing %v, want %q and no landing", epic.StoredBase, epic.Landing, candidate)
		}
	})
	t.Run("starts no run of the marked Requirement before its landing", func(t *testing.T) {
		t.Parallel()
		w, _, _ := newHostedWalkWorld(t)
		walkHostedBatch(t, w)
		checks, err := w.s.NodeChecks(t.Context(), runEpic)
		if err != nil {
			t.Fatal(err)
		}
		for _, check := range checks {
			if check.ID == workID(t, w.s, integrateBatch, "repro R2") {
				t.Fatal(check)
			}
		}
		for _, call := range w.fakes.evidence.calls {
			if call.item == "R2" {
				t.Errorf("evidence run %+v of R2 started before the epic landed", call)
			}
		}
	})
	t.Run("captures the unmarked Requirement at the candidate as before", func(t *testing.T) {
		t.Parallel()
		w, _, _ := newHostedWalkWorld(t)
		candidate := walkHostedBatch(t, w)
		want := []evidenceCall{{
			id: workID(t, w.s, integrateBatch, "capture R1"), epic: runEpic, item: "R1", revision: candidate,
			phase: evidence.PhaseGreen,
		}}
		if !reflect.DeepEqual(w.fakes.evidence.calls, want) {
			t.Errorf("evidence runs = %+v, want %+v", w.fakes.evidence.calls, want)
		}
	})
	t.Run("never asks the controller's host to resolve the candidate, which the epic's host does", func(t *testing.T) {
		t.Parallel()
		w, controller, epicHost := newHostedWalkWorld(t)
		candidate := walkHostedBatch(t, w)
		for _, call := range controller.Calls() {
			if slices.Contains(call.Args, candidate) {
				t.Errorf("controller's host was asked %v for the candidate %s", call.Args, candidate)
			}
		}
		if !slices.ContainsFunc(epicHost.Calls(), func(call hostexectest.Call) bool {
			return slices.Contains(call.Args, candidate)
		}) {
			t.Errorf("epic's host resolved no call to the candidate %s", candidate)
		}
	})
}

// TestAfterReleaseNotBeforeCheckRunsAfterRelease: a release of an epic with a Requirement marked read after release starts
// no run of it while its steps and judge are under way. Once the judge passes, the after-release check starts that run at
// the released commit, and the check's holding records it after release, which ends the epic released.
func TestAfterReleaseNotBeforeCheckRunsAfterRelease(t *testing.T) {
	t.Parallel()
	w := newCheckWorld(t, true)
	w.pass()
	w.finishStep(1, "tagged main")
	w.pass()
	if calls := w.fakes.evidence.calls; len(calls) != 0 {
		t.Fatalf("evidence runs while the release's judge is under way = %+v, want none", calls)
	}

	w.judgeReleased()
	candidate := w.started(w.stepID(1)).Revision
	checkID := w.afterReleaseCheckID()
	calls := w.fakes.evidence.calls
	if len(calls) != 1 || calls[0].id != checkID || calls[0].item != "R1" || calls[0].revision != candidate ||
		calls[0].phase != evidence.PhaseGreen {
		t.Fatalf("evidence runs = %+v, want the after-release check %s of R1 at %s", calls, checkID, candidate)
	}

	nodeEndEvidence(t, w.s, checkID)
	w.pass()
	flow := w.flowOf(runEpic)
	records := releaseRunsOf(flow.Releases, store.ReleasePartAfterRelease)
	if flow.Epic.Phase != phaseReleased || len(records) != 1 || !records[0].Passed ||
		records[0].Evidence != checkID || records[0].Head != candidate {
		t.Errorf("phase %q, after-release records %+v; want released, with one passed record of %s at %s",
			flow.Epic.Phase, records, checkID, candidate)
	}
}
