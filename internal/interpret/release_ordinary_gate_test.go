package interpret

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
)

type mergeLedger struct {
	*releaseLedger
	spec proof.ActivationSpec
}

func (l *mergeLedger) MergeAgreement(ctx context.Context, epic store.ChangeRow) (proof.ActivationSpec, error) {
	if err := ctx.Err(); err != nil {
		return proof.ActivationSpec{}, err
	}
	spec := l.spec
	spec.ExecutionBase = epic.StoredBase
	return spec, nil
}

func newMergeGateWorld(t *testing.T) (conflictWorld, *mergeLedger) {
	t.Helper()
	w := newAlwaysWorld(t)
	return w, activateMerge(w.releaseWorld, w.tip)
}

// Give the release the proof pin and integrated revision its merge must preserve.
func activateMerge(w *releaseWorld, tip string) *mergeLedger {
	w.t.Helper()
	execStoreFile(w.t, w.path, "UPDATE epics SET stored_base = $1 WHERE id = $2", tip, runEpic)
	ledger := w.ledger
	epic := w.flowOf(runEpic).Epic
	rev := proof.AgreementRevision{Contract: "C1", Version: 1, Plan: 1}
	l := &mergeLedger{
		releaseLedger: ledger,
		spec: proof.ActivationSpec{
			Actor:         "director",
			Authority:     "reviewed",
			Design:        "D1",
			Change:        runEpic,
			Repository:    w.repo,
			Original:      rev,
			Effective:     rev,
			Authorized:    rev,
			Snapshot:      "snapshot",
			AgreementBase: epic.ProofPin.Base,
			ExecutionBase: tip,
			TargetRef:     "refs/heads/main",
		},
	}
	w.runner.proofStages = enginehost.NewProofStages(l)
	l.spec.DeclarationDigest, l.spec.PolicyDigest = epic.ProofPin.SHA256, epic.ProofStages.SHA256
	return l
}

// A selected gate must be admitted and completed before review or publication.
func (w *releaseWorld) passMergeGate(id, head string) {
	w.t.Helper()
	if log := w.pass(); log != "" {
		w.t.Fatal(log)
	}
	calls := w.fakes.checks.calls
	if len(calls) == 0 {
		w.t.Fatalf("missing merge gate on %s: %+v", head, w.flowOf(runEpic).Releases)
	}
	check := calls[len(calls)-1]
	if check.Gate != integrateDoneGate || check.Path != store.OrdinaryMergePath(id) || check.Revision != head {
		w.t.Fatalf("want lint for %s at %s, got %+v", id, head, check)
	}
	if err := w.s.SetNodeCheckGrant(w.t.Context(), check.ID, "grant-"+check.ID, "holder-"+check.ID); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.runner.releaseLaunch(w.t.Context(), check); err != nil {
		w.t.Fatal(err)
	}
	w.endCheck(check.ID, 0, "lint on "+head, "")
	if log := w.pass(); log != "" {
		w.t.Fatal(log)
	}
}

func TestReleaseSpecialistReceivesMergeGate(t *testing.T) {
	t.Parallel()
	w := newReleaseWorld(t, &recordingEnding{})
	remote := mergeRemote(t, w.repo)
	tip := nodeEpicBranch(t, w.repo, "epic.txt")
	mergeOriginCommit(t, remote, "origin.txt")
	roster := defaultReleaseReviewer(t, true)
	roster[0].GateOutput = true
	reviewer := &releaseReviewers{}
	w.runner.reviewers = reviewer
	w.createReviewedEpic(roster, tagStep())
	activateMerge(w, tip)
	w.pass()
	head := w.commitCleanMerge()
	id := w.integratorID()
	w.endStep(id, "done", "done", cleanReturn(head))
	w.passMergeGate(id, head)
	if len(reviewer.calls) != 1 || len(reviewer.calls[0].doneGates) != 1 ||
		reviewer.calls[0].doneGates[0].Stdout != "lint on "+head || w.releaseStepStarted(w.stepID(1)) {
		t.Fatalf("review must see the admitted merge result before publication: %+v", reviewer.calls)
	}
}

// While the gate is pending, the journal can contain only the Shipper's
// selection of this tip and an optional ready entry preceding it.
func requirePendingMergeJournal(t *testing.T, runs []store.ReleaseRun, tip string) {
	t.Helper()
	if len(runs) == 2 && runs[0].Part == store.ReleasePartShipping && runs[0].End == "ready" && !runs[0].Passed {
		runs = runs[1:]
	}
	if len(runs) != 1 || runs[0].Part != store.ReleasePartShipping || runs[0].End != store.ShippingSelected ||
		runs[0].Start != tip || runs[0].Passed {
		t.Fatalf("want only Shipper selection of %s before merge gate credit, got %+v", tip, runs)
	}
}

func TestOrdinaryMergeWaitsForAdmittedGate(t *testing.T) {
	for _, outcome := range []string{"failed", "unadmitted", "revoked", "owner stop", "passed"} {
		t.Run(outcome, func(t *testing.T) {
			w, ledger := newMergeGateWorld(t)
			w.pass()
			id := w.integratorID()
			head := w.commitMerge()
			claimed := doneReturn(head)
			claimed["checks"] = []map[string]any{{"command": "./bin/lint", "result": "passed"}}
			w.endStep(id, "done", "done", claimed)
			if log := w.pass(); log != "" {
				t.Fatal(log)
			}
			flow := w.flowOf(runEpic)
			requirePendingMergeJournal(t, flow.Releases, w.tip)
			if len(flow.Checks) != 1 {
				t.Fatalf("integrator claimed lint passed, want one pending engine check, got %+v", flow.Checks)
			}
			c := flow.Checks[0]
			if c.Gate != "lint" || c.Path != store.OrdinaryMergePath(id) || c.Step != "" || c.Revision != head ||
				!slices.Equal(c.Argv, []string{"./bin/lint"}) ||
				c.Limit != 60 ||
				c.State != store.NodeRunning {
				t.Fatalf("wrong merge check %+v", c)
			}
			w.pass()
			if len(w.fakes.checks.calls) != 1 {
				t.Fatal("queued the same gate twice")
			}
			if _, err := w.runner.releaseLaunch(t.Context(), c); err != nil {
				t.Fatalf("authorized launch: %v", err)
			}
			if outcome == "owner stop" {
				if _, err := w.s.StopEpic(
					t.Context(),
					runEpic,
					store.Maker{By: store.MakerOwner},
					runClock(),
				); err != nil {
					t.Fatal(err)
				}
				if _, err := w.runner.releaseLaunch(t.Context(), c); err == nil {
					t.Error("queued launch survived owner stop")
				}
			}
			if outcome == "revoked" {
				ledger.spec.Authorized.Plan++
				if _, err := w.runner.releaseLaunch(t.Context(), c); err == nil {
					t.Error("queued launch survived change of authorization")
				}
			}
			if outcome != "unadmitted" {
				if err := w.s.SetNodeCheckGrant(t.Context(), c.ID, "grant", "holder"); err != nil {
					t.Fatal(err)
				}
			}
			var end store.NodeCheckEnd
			if outcome == "failed" {
				end.Exit = 1
				end.Stdout = strings.Repeat("line\n", 900) + "--- FAIL: TestNeighbor"
				end.Stderr = "diagnostic"
			}
			if err := w.s.EndNodeCheck(t.Context(), c.ID, end, runClock()); err != nil {
				t.Fatal(err)
			}
			if _, err := w.runner.releaseLaunch(t.Context(), c); err == nil {
				t.Error("launch after final result allowed")
			}
			if log := w.pass(); log != "" {
				t.Fatal(log)
			}
			flow = w.flowOf(runEpic)
			if len(w.fakes.checks.calls) != 1 {
				t.Fatal("resubmitted an ended check")
			}
			passed := outcome == "passed"
			if !slices.ContainsFunc(
				flow.Releases,
				func(r store.ReleaseRun) bool { return r.Part == store.ReleasePartIntegrator && r.Passed == passed },
			) ||
				slices.ContainsFunc(flow.Releases, func(r store.ReleaseRun) bool {
					return r.Part == store.ReleasePartCandidate && r.Head == head && r.Passed
				}) != passed ||
				(!passed && flow.Epic.Phase != store.PhaseStopped) ||
				(!passed && !strings.Contains(flow.Epic.Parked, "Release stopped")) ||
				(outcome == "failed" && !strings.Contains(flow.Epic.Parked, "Done gate lint on merge "+head)) ||
				(outcome == "failed" && (!strings.Contains(flow.Epic.Parked, "TestNeighbor") || !strings.Contains(flow.Epic.Parked, "stdout tail:"))) {
				t.Fatalf("phase=%s park=%q releases=%+v", flow.Epic.Phase, flow.Epic.Parked, flow.Releases)
			}
		})
	}
}

func TestOrdinaryMergeAssignsGateOnlyToEngine(t *testing.T) {
	w := newAlwaysWorld(t)
	w.pass()
	start := w.started(w.integratorID())
	if !strings.Contains(start.Prompt, "Do not run Done gates") ||
		strings.Contains(start.Prompt, "It runs no Done gate") ||
		!strings.Contains(start.Schema, "request an engine check") {
		t.Fatal("integrator still instructed to run the gate too")
	}
	id := w.integratorID()
	head := w.commitMerge()
	if failures := w.checkReturn(id, doneReturn(head[:12])); !strings.Contains(strings.Join(failures, "\n"), head) {
		t.Fatalf("expected correction naming the full commit %s, got %v", head, failures)
	}
	if failures := w.checkReturn(id, doneReturn(head)); len(failures) != 0 {
		t.Fatalf("full commit rejected: %v", failures)
	}
}

func TestOrdinaryMergeRecoveryChecksAuthorityAndSelection(t *testing.T) {
	w, ledger := newMergeGateWorld(t)
	w.pass()
	id := w.integratorID()
	head := w.commitMerge()
	w.endStep(id, "done", "done", doneReturn(head))
	w.pass()
	c := w.flowOf(runEpic).Checks[0]

	db, err := store.Open(t.Context(), w.path, storetest.NoSync())
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	fakes := newNodeFakes(db)
	cfg := nodeConfig(db, fakes)
	cfg.StateDir, cfg.Getenv, cfg.Ending = w.state, releaseRoles(t), &recordingEnding{}
	runner := New(cfg)
	runner.proofStages = enginehost.NewProofStages(ledger)
	runner.passSettled(t.Context())
	requirePendingMergeJournal(t, w.flowOf(runEpic).Releases, w.tip)
	if len(fakes.checks.calls) != 0 {
		t.Fatal("restart resubmitted a pending gate")
	}
	if err = db.SetNodeCheckGrant(t.Context(), c.ID, "grant", "holder"); err != nil {
		t.Fatal(err)
	}
	if err = db.EndNodeCheck(t.Context(), c.ID, store.NodeCheckEnd{}, runClock()); err != nil {
		t.Fatal(err)
	}
	runner.passSettled(t.Context())
	flow := w.flowOf(runEpic)
	if len(fakes.checks.calls) != 0 || !slices.ContainsFunc(flow.Releases, func(r store.ReleaseRun) bool {
		return r.Part == store.ReleasePartCandidate && r.Head == head && r.Passed
	}) {
		t.Fatalf("lost or reran gate on restart: %+v", flow.Releases)
	}
	run := runAt(t, db, releaseNodePath)
	spec := ledger.spec
	spec.Candidate, spec.Node, spec.Attempt, spec.Round, spec.Generation = head, run.Path, run.Attempt, run.Round, run.Mark
	selection, err := flow.ReleaseSelection(run.Path, run.Attempt, run.Round, run.Mark)
	if err != nil {
		t.Fatal(err)
	}
	spec.InputDigest = selection.Digest
	hosts := hostexec.LocalHosts()
	got, err := MergeGateEvidence(t.Context(), hosts, flow, run, spec)
	if err != nil || len(got) != 1 || got[0].ID != c.ID {
		t.Fatalf("recovered credit: %+v %v", got, err)
	}
	t.Run("publication advances the checked merge", func(t *testing.T) {
		published := flow
		published.Releases = append(slices.Clone(flow.Releases), store.ReleaseRun{
			Part: store.ReleasePartStep, Position: 1, Attempt: run.Attempt,
			Start: head, Head: "published", Passed: true,
		})
		sel, readErr := published.ReleaseSelection(run.Path, run.Attempt, run.Round, run.Mark)
		if readErr != nil {
			t.Fatal(readErr)
		}
		after := spec
		after.Candidate, after.InputDigest = sel.Head, sel.Digest
		checks, gateErr := MergeGateEvidence(t.Context(), hosts, published, run, after)
		if gateErr != nil || len(checks) != 1 || checks[0].ID != c.ID || checks[0].Revision != head {
			t.Fatalf("lost the original merge receipt after publication: %+v %v", checks, gateErr)
		}
		if _, staleErr := MergeGateEvidence(t.Context(), hosts, published, run, spec); staleErr == nil {
			t.Fatal("accepted the old selection after publication")
		}
		published.Checks = nil
		if _, missingErr := MergeGateEvidence(t.Context(), hosts, published, run, after); missingErr == nil {
			t.Fatal("publication bypassed the merge gate")
		}
	})
	for _, update := range []string{
		"missing", "candidate", "authority", "policy", "snapshot", "plan", "target", "selection",
		"invocation", "gates", "schema", "step", "holder", "failed", "duplicate", "pin", "paused",
		"stage policy", "other epoch",
	} {
		t.Run(update, func(t *testing.T) {
			changed := flow
			changed.Checks = slices.Clone(flow.Checks)
			changed.Steps = slices.Clone(flow.Steps)
			other := spec
			switch update {
			case "missing":
				changed.Checks = nil
			case "candidate":
				changed.Checks[0].Revision = w.tip
			case "authority":
				other.Actor = "another"
			case "policy":
				other.PolicyDigest = "changed"
			case "pin":
				changed.Epic.ProofPin = nil
			case "paused":
				changed.Epic.Paused = true
			case "stage policy":
				changed.Epic.ProofStages = &proof.StagePin{SHA256: "changed"}
			case "other epoch":
				other.Generation++
			case "snapshot":
				other.Snapshot = "changed"
			case "plan":
				other.Authorized.Plan++
			case "target":
				other.TargetRef = "other"
			case "selection":
				other.InputDigest = "other"
			case "invocation":
				changed.Checks[0].Argv = []string{"true"}
			case "gates":
				changed.Epic.DoneGates = nil
			case "schema":
				changed.Steps[slices.IndexFunc(changed.Steps, func(row store.StepRow) bool { return row.ID == id })].Schema = "{}"
			case "step":
				changed.Steps = nil
			case "holder":
				changed.Checks[0].Holder = ""
			case "failed":
				changed.Checks[0].Exit = 1
			case "duplicate":
				changed.Checks = append(changed.Checks, c)
			}
			if _, err := MergeGateEvidence(t.Context(), hosts, changed, run, other); err == nil {
				t.Fatal("stale or absent evidence credited")
			}
		})
	}
}

func TestMergeRejectsChangedAssignment(t *testing.T) {
	w, _ := newMergeGateWorld(t)
	w.pass()
	id := w.integratorID()
	head := w.commitMerge()
	w.endStep(id, "done", "done", doneReturn(head))
	execStoreFile(t, w.path, "UPDATE steps SET output_schema = '{}' WHERE id = $1", id)
	w.pass()
	flow := w.flowOf(runEpic)
	if flow.Epic.Phase != store.PhaseStopped || len(flow.Checks) != 0 ||
		slices.ContainsFunc(flow.Releases, func(r store.ReleaseRun) bool { return r.Passed }) {
		t.Fatalf("changed assignment credited an unchecked merge in phase %s", flow.Epic.Phase)
	}
}

func TestOrdinaryMergeRemoteOnlyBeforeGrant(t *testing.T) {
	w, _ := newMergeGateWorld(t)
	w.pass()
	id := w.integratorID()
	head := w.commitMerge()
	w.endStep(id, "done", "done", doneReturn(head))
	flow := w.flowOf(runEpic)
	flow.Epic.Checks = "placement: remote-only"
	run := runAt(t, w.s, releaseNodePath)
	gates := w.runner.resolveDoneGates(t.Context(), flow.Epic)
	why, err := w.runner.checkMerge(t.Context(), flow, run, head, gates)
	if err != nil || !strings.Contains(why, "remote-only") || len(w.fakes.checks.calls) != 0 {
		t.Fatalf("expected refusal before asking for placement: %q, %v", why, err)
	}
}

func TestMergeGateEvidenceAfterReleaseResume(t *testing.T) {
	w, ledger := newMergeGateWorld(t)
	w.pass()
	id := w.integratorID()
	head := w.commitMerge()
	w.endStep(id, "done", "done", doneReturn(head))
	w.passMergeGate(id, head)
	ctx := t.Context()
	original := runAt(t, w.s, releaseNodePath)
	check := w.fakes.checks.calls[0]
	spec := ledger.spec
	spec.Node, spec.Round, spec.Generation = original.Path, original.Round, original.Mark
	spec.Candidate = head
	hosts := hostexec.LocalHosts()

	if err := w.s.StopRelease(
		ctx,
		runEpic,
		original.Path,
		original.Attempt,
		"publication interrupted",
		runClock(),
	); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{store.PhaseStopped, store.PhaseVerifying} {
		if phase == store.PhaseVerifying {
			if err := w.s.RecordRelease(ctx, runEpic, store.ReleaseRun{
				Part: store.ReleasePartStep, Attempt: spec.Attempt, Position: 1, Passed: true,
				Start: head, Head: "published", At: runClock(),
			}); err != nil {
				t.Fatal(err)
			}
			if err := w.s.VerifyRelease(ctx, runEpic, spec.Attempt, "await observation", runClock()); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.s.ReleaseEpic(ctx, runEpic, store.Maker{By: store.MakerOwner}, runClock()); err != nil {
			t.Fatal(err)
		}
		flow := w.flowOf(runEpic)
		run := runAt(t, w.s, original.Path)
		if run.Attempt <= original.Attempt || run.Result != "" || run.Revision != "" {
			t.Fatalf("expected a new attempt after %s, got %+v", phase, run)
		}
		sel, err := flow.ReleaseSelection(run.Path, run.Attempt, run.Round, run.Mark)
		if err != nil {
			t.Fatal(err)
		}
		spec.Attempt, spec.InputDigest, spec.Candidate = run.Attempt, sel.Digest, sel.Head
		got, err := MergeGateEvidence(ctx, hosts, flow, run, spec)
		if err != nil || len(got) != 1 || got[0].ID != check.ID || got[0].Revision != head ||
			got[0].Stdout != "lint on "+head {
			t.Errorf("resume from %s lost the admitted merge check: %+v, %v", phase, got, err)
		}
		for _, change := range []string{"old run", "old attempt", "node", "authority", "selection", "head", "missing receipt", "failed receipt", "changed prepare"} {
			stale, live, other := flow, run, spec
			switch change {
			case "old run":
				live = original
			case "old attempt":
				other.Attempt = original.Attempt
			case "node":
				other.Node = "other"
			case "authority":
				other.Authorized.Plan++
			case "selection":
				other.InputDigest = "other"
			case "head":
				other.Candidate = "other"
			case "missing receipt":
				stale.Checks = nil
			case "failed receipt":
				stale.Checks = slices.Clone(flow.Checks)
				stale.Checks[0].Exit = 1
			case "changed prepare":
				stale.Releases = slices.Clone(flow.Releases)
				for i := range stale.Releases {
					if stale.Releases[i].Part == store.ReleasePartCandidate {
						stale.Releases[i].Evidence += " "
					}
				}
				changed, err := stale.ReleaseSelection(run.Path, run.Attempt, run.Round, run.Mark)
				if err != nil {
					t.Fatal(err)
				}
				other.InputDigest = changed.Digest
			}
			if _, err := MergeGateEvidence(ctx, hosts, stale, live, other); err == nil {
				t.Errorf("resume from %s credited %s", phase, change)
			}
		}
	}
}
