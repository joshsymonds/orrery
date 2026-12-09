package interpret

import (
	"context"
	"testing"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// The judge-side interpret steps start under the role their name gives them in the role file: the gate triages, the
// verification step and the review verifier. A triage and the verification step fall back to the judge role only when
// their own role has no table in the file, so each test here writes the one table its scenario names.

// TestStepRoleJudgeTriageStartsUnderTheTriageRole: a role file with a triage table and no judge table starts a check's
// triage under the triage role, which is the only role it reads.
func TestStepRoleJudgeTriageStartsUnderTheTriageRole(t *testing.T) {
	t.Parallel()
	w := newIntegrateWorld(t)
	w.runner.getenv = roleFile(t, claudeRole(roleTriage))
	candidate := w.toGate()
	nodeEndCheck(t, w.s, workID(t, w.s, integrateBatch, "done 1"), 1, "lint failed")
	w.pass()
	if agent := w.triageAt(candidate).Agent; agent != roleTriage {
		t.Errorf("triage agent = %q, want the triage role %q", agent, roleTriage)
	}
}

// TestStepRoleJudgeTriageFallsBackToJudgeWhenNoTriageTable: a role file with a judge table and no triage table starts a
// check's triage under the judge role.
func TestStepRoleJudgeTriageFallsBackToJudgeWhenNoTriageTable(t *testing.T) {
	t.Parallel()
	w := newIntegrateWorld(t)
	w.runner.getenv = roleFile(t, claudeRole(roleJudge))
	candidate := w.toGate()
	nodeEndCheck(t, w.s, workID(t, w.s, integrateBatch, "done 1"), 1, "lint failed")
	w.pass()
	if agent := w.triageAt(candidate).Agent; agent != roleJudge {
		t.Errorf("triage agent = %q, want the judge role %q", agent, roleJudge)
	}
}

// TestStepRoleJudgeStepGateTriageStartsUnderTheTriageRole: a role file with a triage table and no judge table starts a
// failed gate's triage under the triage role.
func TestStepRoleJudgeStepGateTriageStartsUnderTheTriageRole(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleTriage)), "done", stepGateFlake)
	if _, err := rig.triage.TriageStepGate(context.Background(), rig.failure()); err != nil {
		t.Fatalf("TriageStepGate = %v, want the verdict its triage gave", err)
	}
	if agent := onlyStepGateStart(t, rig.steps).Agent; agent != roleTriage {
		t.Errorf("triage agent = %q, want the triage role %q", agent, roleTriage)
	}
}

// TestStepRoleJudgeStepGateTriageFallsBackToJudgeWhenNoTriageTable: a role file with a judge table and no triage table
// starts a failed gate's triage under the judge role.
func TestStepRoleJudgeStepGateTriageFallsBackToJudgeWhenNoTriageTable(t *testing.T) {
	t.Parallel()
	rig := newStepGateRig(t, roleFile(t, claudeRole(roleJudge)), "done", stepGateFlake)
	if _, err := rig.triage.TriageStepGate(context.Background(), rig.failure()); err != nil {
		t.Fatalf("TriageStepGate = %v, want the verdict its triage gave", err)
	}
	if agent := onlyStepGateStart(t, rig.steps).Agent; agent != roleJudge {
		t.Errorf("triage agent = %q, want the judge role %q", agent, roleJudge)
	}
}

// TestStepRoleJudgeVerifyStartsUnderTheVerifyRole: a role file with a verify table and no judge table starts a claimed
// batch's verification step under the verify role.
func TestStepRoleJudgeVerifyStartsUnderTheVerifyRole(t *testing.T) {
	t.Parallel()
	w := newVerifyWorld(t, claudeRole(roleVerify))
	id := kinds.VerifyID(runAt(t, w.s, integrateBatch), 0, 0)
	if agent := verifyStart(t, w, id).Agent; agent != roleVerify {
		t.Errorf("verification agent = %q, want the verify role %q", agent, roleVerify)
	}
}

// TestStepRoleJudgeVerifyFallsBackToJudgeWhenNoVerifyTable: a role file with a judge table and no verify table starts a
// claimed batch's verification step under the judge role.
func TestStepRoleJudgeVerifyFallsBackToJudgeWhenNoVerifyTable(t *testing.T) {
	t.Parallel()
	w := newVerifyWorld(t, claudeRole(roleJudge))
	id := kinds.VerifyID(runAt(t, w.s, integrateBatch), 0, 0)
	if agent := verifyStart(t, w, id).Agent; agent != roleJudge {
		t.Errorf("verification agent = %q, want the judge role %q", agent, roleJudge)
	}
}

// TestStepRoleJudgeReviewVerifierStartsUnderTheVerifierRole: a review run's verifier unit starts its step under the
// verifier role, the role its file gives the verifier steps, and not under any other.
func TestStepRoleJudgeReviewVerifierStartsUnderTheVerifierRole(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openRunStore(t)
	createRunEpic(t, s, store.EpicWorkflow{})
	run := reviewWorkFrozenRun(t, s)
	epic := epicOf(t, s)
	steps := &reviewWorkSteps{fakeSteps: fakeSteps{store: s}}
	runner := reviewWorkRunner(s, steps, &reviewWorkReviewers{}, roleFile(t, claudeRole(reviewVerifierRole)))
	verifyID := workID(t, s, "review", "verify 1 1")
	const raisedBy = "4123456789abcdef0123456789abcdef"
	act := Action{
		Kind: ActWork, Work: kinds.ActStart, Path: "review", NodeKind: reviewNodeKind, Run: run,
		IDs: []string{verifyID},
		Units: []kinds.Unit{
			{ID: verifyID, Part: "verify 1 1", Reviewer: "security", RaisedBy: raisedBy, Finding: runnerLedger()[0]},
		},
	}
	if err := runner.work(ctx, epic, act, runClock()); err != nil {
		t.Fatalf("work: %v", err)
	}
	if len(steps.calls) != 1 {
		t.Fatalf("step starts = %d, want the verifier's one", len(steps.calls))
	}
	if agent := steps.calls[0].Agent; agent != reviewVerifierRole {
		t.Errorf("verifier agent = %q, want the verifier role %q", agent, reviewVerifierRole)
	}
}
