package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/build"
	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/gates"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/interpret"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/reviewers"
	"github.com/joshsymonds/orrery/internal/store"
)

// Kept gate tails a gate_output reviewer reads. Each names where it ran, so a brief that carries one carries that run.
const (
	candidateGateTail   = "test-budget: cost . 0.042 cpu-s on the integrated candidate"
	candidateGateStderr = "check selected 2 packages on the integrated candidate"
	integrationGateTail = "test-budget: cost . 0.042 cpu-s on the original integration"
	mergeGateTail       = "test-budget: cost . 0.051 cpu-s on the release integrator merge"
	baseCostTail        = "test-budget: cost . 0.040 cpu-s at the epic base"
	specialistStep      = "specialist-review-step"
)

// Use the real declaration under both its original and an unrelated name.
func gateOutputRoster(t *testing.T, name string) []reviewers.Reviewer {
	t.Helper()
	project := orreryProjectReviewers(t)
	i := slices.IndexFunc(project, func(e reviewers.Entry) bool { return e.Name == orreryParsimony })
	if i < 0 {
		t.Fatalf("fixture: the project file declares no %s reviewer", orreryParsimony)
	}
	project[i].Name = name
	roster, err := reviewers.Merge(reviewers.Defaults(), project, privateReviewerLayer())
	if err != nil {
		t.Fatalf("fixture: merge: %v", err)
	}
	epic := reviewers.ForStage(roster, reviewers.StageEpic)
	if !slices.ContainsFunc(epic, func(r reviewers.Reviewer) bool { return r.Name == name && r.GateOutput }) {
		t.Fatalf("fixture: %s is not an enabled epic-stage gate_output reviewer", name)
	}
	return epic
}

// withIntegration gives facts the passed integration of its stored base that the brief's witness requires: a selected
// test reproduction, the Done gate check that ran on that revision with gateTail, and the epic's base cost run. The
// Change's pinned roster is roster.
func withIntegration(t *testing.T, f *releaseFactsFake, roster []reviewers.Reviewer, gateTail, gateStderr string) {
	t.Helper()
	revision := f.attempt.Epic.StoredBase
	capture := []string{"go", "test", "-run", "TestGreeting", "./..."}
	f.attempt.Epic.Reviewers = slices.Clone(roster)
	f.attempt.Epic.Base = "base"
	f.attempt.Epic.DoneGates = []string{"check"}
	f.attempt.Epic.Requirements = append(f.attempt.Epic.Requirements, store.ChangeRequirement{
		ID: "R1", Text: "The CLI prints the greeting.",
		Item: evidence.Item{
			Kind: evidence.KindTest, Capture: capture, Limit: 60, Tests: []string{"greeting_test.go"},
			Conclusion: "The greeting test passes.",
		},
	})
	result, err := json.Marshal(map[string]any{"verification": kinds.Verification{
		Step: "planner", Turn: 1,
		Gates: []kinds.GateChoice{{Gate: "check", Run: true, Reason: "The CLI changed."}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	run := store.NodeRun{
		Path: "integrate", ID: "integrate-run", Kind: "integrate", State: store.NodeEnded, Outcome: "passed",
		Attempt: 1, Revision: revision, Result: string(result),
	}
	f.attempt.Runs = append(f.attempt.Runs, run)
	f.attempt.Checks = append(f.attempt.Checks,
		store.NodeCheck{
			ID: store.NodeWorkID(run.ID, run.Attempt, "repro R1"), Revision: "overlay", Argv: capture, Limit: 60,
			State: store.NodeEnded, Exit: 1, Stdout: "--- FAIL: TestGreeting",
		},
		store.NodeCheck{
			ID: store.NodeWorkID(
				run.ID,
				run.Attempt,
				"done 1",
			),
			Epic:     f.attempt.Epic.ID,
			Path:     run.Path,
			Revision: revision,
			Gate:     "check",
			Argv:     []string{"scripts/check"},
			Limit:    437,
			State:    store.NodeEnded,
			Stdout:   gateTail,
			Stderr:   gateStderr,
		},
		store.NodeCheck{
			ID:       "base-cost",
			Epic:     f.attempt.Epic.ID,
			Path:     "cost",
			Revision: "base",
			Gate:     "check",
			Argv:     []string{"scripts/check"},
			Limit:    437,
			State:    store.NodeEnded,
			Exit:     1,
			Stdout:   baseCostTail,
		},
	)
	name := reviewers.ForStage(roster, reviewers.StageEpic)[0].Name
	start, err := (interpret.EpicReviewers{}).Start(t.Context(), f.attempt.Epic, name, "base", revision,
		f.attempt.Checks[1:2], f.attempt.Checks[2:])
	if err != nil {
		t.Fatal(err)
	}
	f.attempt.Steps = append(f.attempt.Steps, store.StepRow{
		ID: specialistStep, Epic: f.attempt.Epic.ID, Task: "review", End: "done", ReadOnly: start.ReadOnly,
		GateName: start.AgentGate.Name, Revision: start.Revision, Role: start.Role,
		Agent: start.AgentGate.Agent, Agents: start.Agents, Prompt: gates.Prompt(*start.AgentGate, start.Prompt),
	})
	f.attempt.Epic.Tasks = []store.ChangeTask{{
		Seq: 1, Status: "done", Evidence: f.attempt.Epic.Requirements[0].Item,
		Build: store.TaskBuild{Base: "base", Revision: revision},
	}}
	for phase, rev := range map[string]string{"red": "base", "green": revision} {
		f.attempt.Checks = append(f.attempt.Checks, store.NodeCheck{
			ID: phase, State: store.NodeEnded, Revision: rev, Argv: capture, Limit: 60,
			Path: store.OrdinaryReceiptPath(1, 0, phase, 0),
		})
	}
}

// briefOf reads the brief the integrated release reviewer would be given, and its encoding, which is what the
// reviewer's prompt carries.
func briefOf(t *testing.T, r *releaseReview, spec proof.ActivationSpec) (enginehost.ReleaseBrief, string) {
	t.Helper()
	brief, err := r.brief(t.Context(), spec)
	if err != nil {
		t.Fatalf("fixture: brief: %v", err)
	}
	data, err := json.Marshal(brief)
	if err != nil {
		t.Fatal(err)
	}
	return brief, string(data)
}

func hasDuty(duties []enginehost.ReleaseDuty, name string) bool {
	return slices.ContainsFunc(duties, func(d enginehost.ReleaseDuty) bool { return d.Name == name })
}

// A gate_output reviewer's duty reaches the integrated release reviewer once, with the evidence it needs. When that
// reviewer's own epic review held on the exact candidate under review, which the specialist judged with its gate
// output, the integrated review does not take the duty again: its brief names the specialist step that covers it, and
// every duty of the integrated review's own stays. When no such verdict exists for this candidate (none, a gap, one
// on an earlier revision, or another reviewer's), the integrated review carries the duty and its brief carries the
// kept gate output of the candidate's own Done gate runs and the epic's base cost run, as the specialist would read
// them. The same holds for the project's test_parsimony and for the same declaration under another name.
func TestReleaseBriefCarriesAGateOutputDutyOnceWithTheCandidateGates(t *testing.T) {
	t.Parallel()
	spec := proof.ActivationSpec{
		Actor: "director", Change: "c", Node: "release", Candidate: "tip", Attempt: 1,
		Effective: proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
	}
	verdict := func(reviewer, at, outcome string) store.Review {
		return store.Review{Frozen: at, Clean: "tip", Verdicts: []store.ReviewVerdict{{
			Position: 1, Reviewer: reviewer, Step: specialistStep, Verdict: outcome,
			Reason: "Each must_not holds against the kept gate output.",
		}}}
	}
	for _, name := range []string{orreryParsimony, "budget_watch"} {
		roster := gateOutputRoster(t, name)
		for _, tc := range []struct {
			situation string
			review    store.Review
			credited  bool
			edit      func(*store.EpicFlow)
		}{
			{situation: "held on the candidate", review: verdict(name, "tip", "holds"), credited: true},
			{situation: "held on an earlier revision", review: verdict(name, "older", "holds")},
			{situation: "left a gap on the candidate", review: verdict(name, "tip", "gap")},
			{situation: "another reviewer held", review: verdict("conformance", "tip", "holds")},
			{situation: "no epic review"},
			{situation: "stale rerun", review: verdict(name, "tip", "holds"), edit: func(f *store.EpicFlow) {
				f.Steps[0].Revision = "older"
			}},
			{situation: "step without the gate evidence", review: verdict(name, "tip", "holds"), edit: func(f *store.EpicFlow) {
				f.Steps[0].Prompt = "earlier review without gate output"
			}},
			{situation: "missing reviewer step", review: verdict(name, "tip", "holds"), edit: func(f *store.EpicFlow) {
				f.Steps = nil
			}},
			{situation: "different assertions", review: verdict(name, "tip", "holds"), edit: func(f *store.EpicFlow) {
				f.Epic.Reviewers[0].MustNot = []string{"A new obligation."}
			}},
			{situation: "different role", review: verdict(name, "tip", "holds"), edit: func(f *store.EpicFlow) {
				f.Epic.Reviewers[0].Prompt = "A new scope for this specialist."
			}},
			{situation: "also due at release", review: verdict(name, "tip", "holds"), edit: func(f *store.EpicFlow) {
				f.Epic.Reviewers[0].Stage = []string{reviewers.StageEpic, reviewers.StageRelease}
			}},
		} {
			t.Run(name+"/"+tc.situation, func(t *testing.T) {
				t.Parallel()
				facts := newReleaseFacts()
				facts.attempt.Epic.ID = "c"
				withIntegration(t, facts, roster, candidateGateTail, candidateGateStderr)
				facts.attempt.Review = tc.review
				if tc.edit != nil {
					tc.edit(&facts.attempt)
				}
				other := facts.attempt.Checks[1]
				other.ID = store.NodeWorkID("integrate-run", 2, "done 1")
				other.Stdout, other.Stderr = "unrelated attempt", ""
				stale := facts.attempt.Checks[2]
				stale.ID, stale.Revision, stale.Stdout = "old-cost", "unrelated", "stale base"
				facts.attempt.Checks = append(facts.attempt.Checks, other, stale)
				brief, data := briefOf(t, &releaseReview{stages: &productionStages{}, facts: facts}, spec)
				if strings.Contains(data, other.Stdout) || strings.Contains(data, stale.Stdout) {
					t.Error("the brief includes a check from another attempt at the same revision")
				}
				if tc.credited {
					if strings.Contains(data, candidateGateTail) || strings.Contains(data, baseCostTail) {
						t.Error("repeated the specialist's gate output")
					}
					if hasDuty(brief.Duties, name) {
						t.Errorf("the integrated review takes %s again after its specialist held on candidate tip: %v",
							name, dutyNames(brief.Duties))
					}
					want := enginehost.ReleaseEpicReview{
						Name:     name,
						Step:     specialistStep,
						Revision: "tip",
						Verdict:  "holds",
					}
					if !slices.Equal(brief.EpicReviews, []enginehost.ReleaseEpicReview{want}) {
						t.Errorf("specialist coverage %v, want %v", brief.EpicReviews, want)
					}
					for _, own := range dutyNames(integratedDuties()) {
						if !hasDuty(brief.Duties, own) {
							t.Errorf("the integrated review lost its own %s duty: %v", own, dutyNames(brief.Duties))
						}
					}
					return
				}
				if len(brief.EpicReviews) != 0 || !hasDuty(brief.Duties, name) {
					t.Fatalf("no review covers %s on candidate tip: %v", name, dutyNames(brief.Duties))
				}
				for what, tail := range map[string]string{
					"candidate Done gate stdout": candidateGateTail,
					"candidate Done gate stderr": candidateGateStderr,
					"epic base cost run":         baseCostTail,
				} {
					if strings.Count(data, tail) != 1 {
						t.Errorf("the integrated review carries %s without the %s it needs (%q)", name, what, tail)
					}
				}
			})
		}
	}
}

// admittedMergeCheck is the admitted receipt of the Done gate check the release integrator's merge requested, as
// interpret.MergeGateEvidence rederives it for the release of f under spec, with its kept stdout.
func admittedMergeCheck(t *testing.T, f *releaseFactsFake, spec proof.ActivationSpec, stdout string) store.NodeCheck {
	t.Helper()
	epic, run := f.attempt.Epic, f.flow.Run
	host, err := hostexec.LocalHosts().Host(epic.Host)
	if err != nil {
		t.Fatalf("fixture: gate host: %v", err)
	}
	gate, err := build.ResolveGate(t.Context(), host, epic, "check")
	if err != nil {
		t.Fatalf("fixture: resolve gate: %v", err)
	}
	step := kinds.IntegratorStepID(run, f.attempt.Releases)
	scope, err := json.Marshal([]any{
		"merge-gate-v1", epic.ID, epic.Host, epic.Repository, epic.Base, epic.StoredBase,
		run.Path, run.Round, run.Mark, run.Result, spec.Candidate, "check", gate,
		spec.Design, spec.Snapshot, spec.Actor, spec.Authority, spec.Original, spec.Effective, spec.Authorized,
		spec.AgreementBase, spec.TargetRef, spec.DeclarationDigest, spec.PolicyDigest,
	})
	if err != nil {
		t.Fatal(err)
	}
	return store.NodeCheck{
		ID: store.NodeWorkID(step, run.Attempt, string(scope)), Epic: epic.ID, Path: store.OrdinaryMergePath(step),
		Revision: spec.Candidate, Gate: "check", Argv: gate.Argv, Limit: int64(gate.Limit / time.Second),
		Needs: []store.EpicGateNeed{{Pool: gates.DefaultPool, Count: 1}},
		State: store.NodeEnded, Ended: time.Unix(1, 0), Grant: "grant", Holder: "holder", Stdout: stdout,
	}
}

// A neighbor moved origin's main, so the release candidate is the release integrator's merge, not the integrated head
// test_parsimony held on. That verdict is no credit for the merge: the integrated review carries the duty, and its
// brief carries the kept output of the Done gate admitted on the merge itself, with the epic's base cost run.
func TestReleaseBriefGivesTheIntegratorMergeItsOwnGateOutput(t *testing.T) {
	t.Parallel()
	facts, spec := newRemergedRelease(t)
	epic := &facts.attempt.Epic
	epic.DoneGates = []string{"check"}
	epic.Gates = []store.EpicGate{{Name: "check", Always: true, Argv: []string{"scripts/check"}, Limit: 437}}
	facts.attempt.Steps[0].Result = releaseMergeAnswer(`{"gate":"check","run":true,"reason":"passed"}`)
	withIntegration(t, facts, gateOutputRoster(t, orreryParsimony), integrationGateTail, "")
	facts.attempt.Review = store.Review{Frozen: "integrated", Clean: "integrated", Verdicts: []store.ReviewVerdict{{
		Position: 1, Reviewer: orreryParsimony, Step: specialistStep, Verdict: "holds",
		Reason: "Each must_not holds against the kept gate output.",
	}}}
	facts.attempt.Checks = append(facts.attempt.Checks, admittedMergeCheck(t, facts, spec, mergeGateTail))
	r := &releaseReview{stages: &productionStages{hosts: hostexec.LocalHosts()}, facts: facts}
	if now, err := r.live(t.Context(), spec); err != nil || now.merge == nil || len(now.merge.checks) != 1 ||
		now.merge.checks[0].Stdout != mergeGateTail {
		t.Fatalf("fixture: the merge's admitted gate is not read: %+v %v", now.merge, err)
	}
	brief, data := briefOf(t, r, spec)
	if strings.Contains(data, integrationGateTail) || strings.Contains(data, specialistStep) {
		t.Error("the merge inherited the original integration's specialist review or gate output")
	}
	if !hasDuty(brief.Duties, orreryParsimony) {
		t.Fatalf("the specialist's verdict on integrated head covered merge candidate %s: %v",
			spec.Candidate, dutyNames(brief.Duties))
	}
	for what, tail := range map[string]string{
		"merge's admitted Done gate stdout": mergeGateTail,
		"epic base cost run":                baseCostTail,
	} {
		if strings.Count(data, tail) != 1 {
			t.Errorf("the integrated review carries %s on the merge without the %s (%q)",
				orreryParsimony, what, tail)
		}
	}
}

func TestReleaseReviewRejectsWithdrawnSpecialistVerdict(t *testing.T) {
	t.Parallel()
	facts := newReleaseFacts()
	facts.attempt.Epic.ID = "c"
	withIntegration(t, facts, gateOutputRoster(t, orreryParsimony), candidateGateTail, candidateGateStderr)
	facts.attempt.Review = store.Review{Frozen: "tip", Clean: "tip", Verdicts: []store.ReviewVerdict{{
		Position: 1, Reviewer: orreryParsimony, Step: specialistStep, Verdict: "holds",
	}}}
	spec := proof.ActivationSpec{
		Actor: "director", Change: "c", Node: "release", Candidate: "tip", Attempt: 1,
		Effective: proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
	}
	r := &releaseReview{stages: &productionStages{}, facts: facts}
	brief, _ := briefOf(t, r, spec)
	review := func(context.Context, enginehost.ReleaseBrief, []enginehost.ReleaseClaim) ([]enginehost.ReleaseVerdict, error) {
		facts.attempt.Review.Verdicts[0].Verdict = "gap"
		return []enginehost.ReleaseVerdict{{Decision: &proof.Record{Id: "decision"}}}, nil
	}
	if got, err := r.judge(t.Context(), spec, brief, nil, review); !errors.Is(err, proof.ErrStale) || got != nil {
		t.Fatalf("review survived a withdrawn specialist verdict: %v, %v", got, err)
	}
}

func TestReleaseBriefRefusesMissingSelectedGate(t *testing.T) {
	t.Parallel()
	facts := newReleaseFacts()
	facts.attempt.Epic.ID = "c"
	withIntegration(t, facts, gateOutputRoster(t, orreryParsimony), candidateGateTail, candidateGateStderr)
	facts.attempt.Checks[1].Revision = "old"
	spec := proof.ActivationSpec{
		Actor: "director", Change: "c", Node: "release", Candidate: "tip", Attempt: 1,
		Effective: proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
	}
	r := &releaseReview{stages: &productionStages{}, facts: facts}
	if _, err := r.brief(t.Context(), spec); !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("selected gate at a different revision supplied a review brief: %v", err)
	}
}

func TestReleaseBriefRequiresReceiptsInTheIntegrationSnapshot(t *testing.T) {
	t.Parallel()
	facts := newReleaseFacts()
	withIntegration(t, facts, gateOutputRoster(t, orreryParsimony), candidateGateTail, candidateGateStderr)
	facts.attempt.Epic.Tasks = nil
	r := &releaseReview{facts: facts}
	spec := proof.ActivationSpec{
		Actor: "director", Change: "c", Node: "release", Candidate: "tip", Attempt: 1,
		Effective: proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
	}
	if _, err := r.brief(t.Context(), spec); err == nil || !strings.Contains(err.Error(), "no task was delivered") {
		t.Fatalf("missing task in the selected integration: %v", err)
	}
}

func TestReleaseReviewRejectsWithdrawnOverlay(t *testing.T) {
	t.Parallel()
	facts := newReleaseFacts()
	facts.attempt.Epic.ID = "c"
	withIntegration(t, facts, gateOutputRoster(t, orreryParsimony), candidateGateTail, candidateGateStderr)
	spec := proof.ActivationSpec{
		Actor: "director", Change: "c", Node: "release", Candidate: "tip", Attempt: 1,
		Effective: proof.AgreementRevision{Contract: "C1", Version: 2, Plan: 3},
	}
	r := &releaseReview{stages: &productionStages{}, facts: facts}
	brief, _ := briefOf(t, r, spec)
	review := func(context.Context, enginehost.ReleaseBrief, []enginehost.ReleaseClaim) ([]enginehost.ReleaseVerdict, error) {
		facts.attempt.Checks[0].Stopped = "withdrawn"
		return []enginehost.ReleaseVerdict{{Decision: &proof.Record{Id: "decision"}}}, nil
	}
	if got, err := r.judge(t.Context(), spec, brief, nil, review); !errors.Is(err, proof.ErrStale) || got != nil {
		t.Fatalf("credited a withdrawn reproduction on an unchanged candidate: %v %v", got, err)
	}
}
