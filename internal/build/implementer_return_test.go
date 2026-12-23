package build

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/store"
)

func TestEngineerIngressAndReadoption(t *testing.T) {
	t.Parallel()
	start := newImplementerFixture(t).lastStart()
	if !start.Unjudged || start.Schema != ImplementerSchema {
		t.Fatal("writer must keep its own checks and independent review")
	}
	restore := ReadoptCheck(nil, nil, nil)
	check, err := restore(t.Context(), store.StepRow{Role: start.Role, Schema: start.Schema})
	if err != nil {
		t.Fatal(err)
	}
	if other, err := restore(
		t.Context(),
		store.StepRow{Role: "other", Schema: start.Schema},
	); err != nil ||
		other != nil {
		t.Fatal("a matching schema alone must not change another role's judge route")
	}
	old := store.StepRow{Role: start.Role, Schema: previousImplementerSchema}
	if previous, err := restore(t.Context(), old); err != nil || previous != nil || !implementerStep(old) {
		t.Fatal("previous dispatch must retain its schema and no branch check")
	}
	goodReturns := []string{
		`{"status":"done"}`,
		`{"status":"done","reason":""}`,
		`{"status":"done","reason":"The regression failed on the base and passed on the candidate."}`,
		`{"status":"needs_context","question":"Which version?","declared_files":[{"path":"other.go","reason":"shared binding"}]}`,
		`{"status":"blocked","reason":"No compatible target"}`,
		`{"status":"done","declared_files":[{"path":"a.go","reason":"wire the caller"}],"gate_changes":[{"path":"a.go","reason":"build needs it"}]}`,
	}
	for _, good := range goodReturns {
		if err := implementerReturnError(t, good); err != nil {
			t.Errorf("%s: %v", good, err)
		}
	}
	for _, bad := range []string{`{"status":"done","summary":"old"}`, `{"status":"done","commit":"HEAD"}`,
		`{"status":"done","question":null}`, `{"status":"done","gate_changes":[{"path":"a.go"}]}`} {
		if implementerReturnError(t, bad) == nil {
			t.Errorf("schema accepted %s", bad)
		}
	}
	for i, validate := range []func(context.Context, json.RawMessage) []string{start.ReturnCheck, check} {
		if validate == nil {
			t.Errorf("missing return check %d", i)
			continue
		}
		for _, good := range goodReturns {
			if lines := validate(t.Context(), json.RawMessage(good)); len(lines) != 0 {
				t.Errorf("check %d refused %s: %v", i, good, lines)
			}
		}
		for _, bad := range []string{
			`{"status":"done","declared_files":[{"path":"a","reason":"one"},{"path":"a","reason":"two"}]}`,
			`{"status":"done","gate_changes":[{"path":"../a","reason":"invalid"}]}`,
			`{"status":"done","question":"what?"}`,
			`{"status":"needs_context"}`, `{"status":"needs_context","question":" \n "}`,
			`{"status":"needs_context","question":"Which?","reason":"also"}`,
			`{"status":"blocked"}`, `{"status":"blocked","reason":" \t "}`,
			`{"status":"blocked","reason":"No access","question":""}`,
			`{"status":"done","declared_files":[{"path":"a.go","reason":" "}]}`,
			`{"status":"done","gate_changes":[{"path":" ","reason":"broken"}]}`,
		} {
			if len(validate(t.Context(), json.RawMessage(bad))) == 0 {
				t.Errorf("check %d accepted %s", i, bad)
			}
		}
	}
}

func TestEngineerCheckedHead(t *testing.T) {
	t.Parallel()
	t.Run("plain", func(t *testing.T) {
		t.Parallel()
		checkEngineerHead(t, `{"status":"done"}`)
	})
	t.Run("with note", func(t *testing.T) {
		t.Parallel()
		checkEngineerHead(t, `{"status":"done","reason":"The browser check passed."}`)
	})
}

func checkEngineerHead(t *testing.T, result string) {
	t.Helper()
	view := needsFilesView(statusDone, result)
	view.Step.End, view.Step.Schema, view.Step.LoopRound = endDone, ImplementerSchema, 2
	view.Step.Revision = view.Task.Build.Base
	view.Step.Gate = []string{"check"}
	view.Step.Checks = []store.StepCheck{
		{Round: 1, Name: "head", OK: true, Revision: "stale"},
		{Round: 2, Name: "head", OK: true, Revision: "candidate"},
		{Round: 2, Name: "gate", OK: true},
	}
	view.Head = "candidate"
	if action := Decide(view); action.Kind != ActGuard || action.Next.Revision != view.Head {
		t.Fatalf("retained candidate: %+v", action)
	}
	for _, head := range []string{"", view.Task.Build.Base, "stale", "moved"} {
		view.Head = head
		if action := Decide(view); action.Kind == ActGuard {
			t.Errorf("guarded unchecked HEAD %q", head)
		}
	}
	view.Head = "candidate"
	view.Step.Checks = view.Step.Checks[:2]
	if action := Decide(view); action.Kind == ActGuard {
		t.Error("guarded without required gate")
	}
}

func TestEngineerHandoff(t *testing.T) {
	t.Parallel()
	for _, row := range []store.StepRow{
		{ID: "request", End: endReturned, Status: statusNeedsContext, Result: `{"status":"needs_context","question":"Which binding?"}`},
		{ID: "stop", End: endReturned, Status: statusBlocked, Result: `{"status":"blocked","reason":"Missing binding"}`},
	} {
		detail := "Which binding?"
		if row.Status == statusBlocked {
			detail = "Missing binding"
		}
		row.Checks = []store.StepCheck{{Round: 1, Name: gateCheck, Detail: "fix the failing capture"}}
		cause := requestFallback(View{Returned: &row}).Reason
		if got := previousReturn(row, cause); got != "Last gate diagnosis: fix the failing capture" {
			t.Errorf("lost diagnosis or duplicated retry cause: %q", got)
		}
		for _, handoff := range []string{previousReturn(row, ""), requestFallback(View{Returned: &row}).Reason,
			strings.Join(returnLines(&row), "\n")} {
			if strings.Count(handoff, detail) != 1 || strings.Contains(handoff, "Kept return:") {
				t.Errorf("expected one actionable detail in %q", handoff)
			}
		}
	}
}

func TestEngineerBriefBranches(t *testing.T) {
	t.Parallel()
	task := briefTask()
	task.Deliverable = "Keep the literal Finding.Observed in the fixture"
	for _, brief := range []string{
		OrdinaryBrief(briefEpic(), task, briefGate(), nil, "", PreviousAttempt{}),
		Brief(briefEpic(), task, briefGate(), store.EvidenceRun{}, nil, nil, ""),
	} {
		for _, obsolete := range []string{"summary", "anything you doubt", "commit set to", "whatever your status", "change only these"} {
			if strings.Contains(brief, obsolete) {
				t.Errorf("obsolete instruction %q", obsolete)
			}
		}
		for _, want := range []string{task.Deliverable, `{"status":"done"}`, `"needs_context","question"`, `"blocked","reason"`, "material limitation", "empty commit", "declared_files", "gate_changes"} {
			if !strings.Contains(brief, want) {
				t.Errorf("missing instruction %q", want)
			}
		}
	}
}

func TestEngineerGuardRechecksWorkspaceAndDeclarations(t *testing.T) {
	t.Parallel()
	for _, tc := range []string{"dirty", "unchanged path", "unchanged gate change", "valid exceptions"} {
		t.Run(tc, func(t *testing.T) {
			t.Parallel()
			f := newGuardFixture(t)
			guardStartImplementer(f)
			id := passStep(StageImplement, 1, 0)
			dir := f.addTaskWorktree(id)
			commit := guardCommitFiles(t, dir, map[string]string{"extra.go": "package thing\n"})
			result := `{"status":"done","declared_files":[{"path":"extra.go","reason":"shared type"}],"gate_changes":[{"path":"extra.go","reason":"fix build"}]}`
			switch tc {
			case "dirty":
				writeFile(t, filepath.Join(dir, "other"), "dirty")
			case "unchanged path":
				result = strings.Replace(result, "extra.go", "untouched.go", 1)
			case "unchanged gate change":
				result = strings.Replace(
					result,
					`"extra.go","reason":"fix build"`,
					`"untouched.go","reason":"fix build"`,
					1,
				)
			}
			f.steps.rows[id] = store.StepRow{ID: id, Schema: ImplementerSchema, End: endDone, Status: statusDone,
				Workspace: dir, Revision: f.base, LoopRound: 1, Result: result,
				Checks: []store.StepCheck{{Name: "head", Round: 1, OK: true, Revision: commit}}}
			f.pass()
			task := f.task()
			if tc == "valid exceptions" {
				f.expectGreenAt(commit)
				if len(task.DeclaredFiles) != 1 || len(task.GateChanges) != 1 {
					t.Fatal("lost declaration or gate change")
				}
			} else if task.Build.Stage == StageGreen || len(task.DeclaredFiles)+len(task.GateChanges) != 0 {
				t.Errorf("accepted %s: %+v", tc, task.Build)
			}
		})
	}
}

func TestEngineerReviewUsesOnlyCandidateReceipt(t *testing.T) {
	t.Parallel()
	task := briefTask()
	task.Build = store.TaskBuild{Stage: StageReview, Base: "base1", Revision: "rev1"}
	for _, change := range []string{"missing", "failed", "older round", "moved"} {
		row := gateStep("stale")
		switch change {
		case "missing":
			row.Checks = nil
		case "failed":
			row.Checks[len(row.Checks)-1].OK = false
		case "older round":
			row.LoopRound++
		case "moved":
			task.Build.Revision = "rev2"
		}
		runner := New(Config{Store: reviewCostStore{steps: []store.StepRow{gateStep("earlier"), row}}})
		if receipt := runner.passedGate(t.Context(), "epic", task); receipt.Name != "" {
			t.Errorf("review received %s receipt: %+v", change, receipt)
		}
	}
}
