//go:build proofreplay

package integration_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

type witnessReplay struct {
	conflict, weak, resolved bool
	records                  []*proof.Record
}

func (w *witnessReplay) AppendProofs(_ context.Context, in proof.Append) (proof.Receipt, error) {
	for _, r := range in.Records {
		data, err := proof.Encode(r)
		if err != nil {
			return proof.Receipt{}, err
		}
		saved, err := proof.Decode(data)
		if err != nil {
			return proof.Receipt{}, err
		}
		w.records = append(w.records, saved)
	}
	return proof.Receipt{Sequence: in.Previous + 1}, nil
}

func (w *witnessReplay) Review(_ context.Context, in proof.ReviewInput) (*proof.ReviewReturn, error) {
	a := in.Assertions[0]
	o := a.Observations[0]
	verdict := func(state v1.ProofRecord_Outcome, reason string) *v1.ProofRecord_Verdict {
		return &v1.ProofRecord_Verdict{
			Outcome:        state,
			Reason:         reason,
			Members:        []string{a.Expectation.Member},
			ObservationIds: []string{o.Observation.Id},
			ExpectationIds: []string{a.ExpectationID},
		}
	}
	execution := verdict(witnessPass, "command completed")
	if o.Observation.GetObservation().ExitCode == nil {
		execution = verdict(v1.ProofRecord_OUTCOME_UNKNOWN, "no terminal exit reported")
	} else if o.Observation.GetObservation().GetExitCode() != 0 {
		execution = verdict(witnessFail, "command failed")
	}
	pair := &v1.ProofRecord_Verdicts{
		Receiver:  a.Receiver,
		Execution: execution,
		Assertion: verdict(witnessPass, "compared named value against pinned target"),
	}
	f := &proof.Finding{
		Relevant:   true,
		Unweakened: !w.weak,
		TestOnly:   true,
		Observed:   in.Witness.Expected,
		Resolved:   w.resolved,
	}
	if in.Witness.Baseline == nil {
		switch in.Witness.Basis {
		case proof.Defect:
			f.Observed = "retries=0"
		case proof.Direct:
			f.Observed = "format=v1"
		case proof.Absence, proof.AlreadySatisfied, proof.Preservation:
		}
	}
	reply := &proof.ReviewReturn{Verdicts: []*v1.ProofRecord_Verdicts{pair}, Finding: f}
	if w.conflict {
		pair.Assertion = verdict(witnessConflict, "prior report disagrees about retries")
		reply.Recovery = []*v1.ProofRecord_Recovery{
			{
				AttemptId:      o.Attempt.Id,
				Generation:     1,
				Consumers:      []*v1.ProofRecord_Consumer{a.Receiver},
				ObservationIds: pair.Assertion.ObservationIds,
				Interruption:   "obtain a fresh isolated observation before credit",
			},
		}
	}
	if w.resolved && in.Witness.Previous != nil {
		pair.Assertion.Reason = "fresh isolated attempt resolves stale retry count"
	}
	return reply, nil
}

func (w *witnessReplay) review(t *testing.T, slots ...proof.WitnessSlot) proof.Assessment {
	t.Helper()
	scope := proto.CloneOf(slots[0].Receiver.Scope)
	scope.Candidate = slots[0].Inventory.Candidate
	batch := proof.WitnessBatch{
		Slots: slots,
		Judge: w,
		Store: w,
		Write: proof.Append{Actor: "replay", Scope: scope, WriteID: t.Name()},
	}
	a, err := batch.ReviewIntegration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range a.Results {
		pair := result.GetResult().GetReview()
		idx := slices.IndexFunc(w.records, func(r *proof.Record) bool { return r.Id == result.Id })
		if idx < 2 || !proto.Equal(w.records[idx], result) ||
			!proto.Equal(w.records[idx-1].GetDecision().GetReview(), pair) ||
			w.records[idx-2].GetRequest().GetReview() == nil {
			t.Fatal(w.records)
		}
		t.Logf(
			"result=%s phase=%s slot=%d expectation=%v observation=%v member=%v execution=%s assertion=%s reason=%s baselineReady=%t green=%t",
			result.Id,
			pair.Receiver.Phase,
			pair.Receiver.GetSlot(),
			pair.Assertion.ExpectationIds,
			pair.Assertion.ObservationIds,
			pair.Assertion.Members,
			pair.Execution.Outcome,
			pair.Assertion.Outcome,
			pair.Assertion.Reason,
			a.BaselineReady,
			a.Green,
		)
	}
	return a
}

func TestProofWitness(t *testing.T) {
	t.Log(
		"Rulings T11 check 2e00645c3e1795320310bda3815253d0 at 84f526701f9f. Historical git ls-tree at 84f526701f9f and f15f5b5df returned no cmd/orreryd/fleet_recovery_test.go. git grep -n ControllerRecovery f15f5b5df -- internal/enginehost/fleet_combination_test.go found TestFleetR6_ControllerRecovery at line 701. Synthetic reconstruction follows.",
	)
	repo := newWitnessRepo(t)
	for _, tc := range []struct {
		name, path, member, selector, marker string
		exit                                 int32
	}{
		{"rulings_unchanged_tree", absentPath, recoveryTest, ".", "PASS: TestSmoke", 0},
		{"passing_siblings", siblingPath, recoveryTest, ".", "PASS: TestFleetR6_Peer", 0},
		{"zero_matches", recoveryPath, recoveryTest, "^Missing$", "no tests to run", 0},
		{"skipped_subtest", "internal/enginehost/skip_test.go", "TestParent/Child", "TestParent", "SKIP: TestParent/Child", 0},
		{"stale_report", recoveryPath, recoveryTest, recoveryTest, "retries=0", 1},
		{"truncated_report", recoveryPath, recoveryTest, recoveryTest, "retries=0", 1},
		{"unrelated_build_failure", "internal/enginehost/build_test.go", recoveryTest, ".", "undefined: unrelatedMissingDependency", 1},
		{"timeout", recoveryPath, recoveryTest, recoveryTest, "retries=0", 1},
		{"weakened_assertion", "internal/enginehost/weak_test.go", "TestWeak", "TestWeak", "retries=0", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := repo.inventory(t, tc.path)
			slot := repo.slot(t, inv, proof.Defect, 1, tc.member, "retries=1", tc.selector)
			r := &slot.Baseline
			m, o := r.Manifest.GetManifest(), r.Observation.GetObservation()
			if !strings.Contains(string(r.Report), tc.marker) || o.GetExitCode() != tc.exit ||
				m.RequestedOverlays[0].Path != tc.path ||
				len(m.ActualOverlays) != 1 ||
				r.Attempt.GetAttempt().ManifestId != r.Manifest.Id {
				t.Fatal(m, o)
			}
			w := new(witnessReplay)
			switch tc.name {
			case "rulings_unchanged_tree":
				if m.Tree != inv.BaseTree || m.ActualOverlays[0].Operation != "absent" || len(o.Members) != 1 {
					t.Fatal(m, o)
				}
			case "passing_siblings":
				if m.Tree == inv.BaseTree || len(o.Members) != 3 || !strings.Contains(string(r.Report), controlTest) ||
					strings.Contains(string(r.Report), recoveryTest) {
					t.Fatal(m, o)
				}
			case "zero_matches", "unrelated_build_failure":
				if len(o.Members) != 0 {
					t.Fatal(o)
				}
			case "skipped_subtest":
				if !slices.ContainsFunc(o.Members, func(part *v1.ProofRecord_Member) bool {
					return part.Name == tc.member && part.State == v1.ProofRecord_OUTCOME_SKIPPED
				}) {
					t.Fatal(o)
				}
			case "stale_report":
				r.Current = false
			case "truncated_report":
				o.Truncated = true
			case "timeout":
				r.Complete = false
				o.ExitCode = nil
				r.Observation.Reason = "runner reported timeout with partial output"
			case "weakened_assertion":
				if !strings.Contains(inv.Diff, "retries<1") {
					t.Fatal(inv.Diff)
				}
				w.weak = true
			}
			a := w.review(t, slot)
			pair := a.Results[0].GetResult().GetReview()
			if tc.name == "timeout" && pair.Execution.Outcome != v1.ProofRecord_OUTCOME_UNKNOWN {
				t.Fatal(pair)
			}
			if a.BaselineReady || a.Green || pair.Assertion.Outcome != v1.ProofRecord_OUTCOME_MISSING ||
				(tc.exit == 0) != (pair.Execution.Outcome == witnessPass) {
				t.Fatal(a)
			}
		})
	}
	t.Run("passing_control", func(t *testing.T) {
		inv := repo.inventory(t, siblingPath, recoveryPath)
		control := repo.slot(t, inv, proof.Preservation, 0, controlTest, "stable=yes", "^"+controlTest+"$")
		delta := repo.slot(t, inv, proof.Defect, 1, recoveryTest, "retries=1", recoveryTest)
		control.DeltaExpectationID = delta.Baseline.Expectation.Id
		repo.candidate(t, &control)
		repo.candidate(t, &delta)
		if new(witnessReplay).review(t, control).BaselineReady {
			t.Fatal("control alone advanced")
		}
		a := new(witnessReplay).review(t, control, delta)
		if !a.Green || len(a.Results) != 4 || a.Results[1].GetResult().GetReview().Execution.Outcome != witnessFail {
			t.Fatal(a)
		}
	})
	t.Run("already_satisfied", func(t *testing.T) {
		slot := repo.slot(
			t,
			repo.inventory(t, siblingPath),
			proof.AlreadySatisfied,
			0,
			controlTest,
			"stable=yes",
			controlTest,
		)
		repo.candidate(t, &slot)
		if !new(witnessReplay).review(t, slot).Green {
			t.Fatal("positive observation lost")
		}
	})
	t.Run("defect_red_green", func(t *testing.T) {
		slot := repo.slot(t, repo.inventory(t, recoveryPath), proof.Defect, 0, recoveryTest, "retries=1", recoveryTest)
		repo.candidate(t, &slot)
		a := new(witnessReplay).review(t, slot)
		if !a.Green || a.Results[0].GetResult().GetReview().Execution.Outcome != witnessFail ||
			a.Results[1].GetResult().GetReview().Execution.Outcome != witnessPass ||
			!strings.Contains(a.Results[0].Reason, "observed retries=0") ||
			!strings.Contains(a.Results[1].Reason, "observed retries=1") {
			t.Fatal(a)
		}
		red, green := a.Results[0].Scope.Candidate, a.Results[1].Scope.Candidate
		if red == green || red != slot.Inventory.Base || green != slot.Inventory.Candidate {
			t.Fatal(red, green)
		}
		t.Logf("red_candidate=%s green_candidate=%s", red, green)
	})
	t.Run("direct_evidence", func(t *testing.T) {
		inv := repo.inventory(t)
		direct := repo.slot(t, inv, proof.Direct, 0, "policy", "format=v2", "")
		absence := repo.slot(t, inv, proof.Absence, 1, "obsolete", "obsolete=absent", "")
		repo.candidate(t, &direct)
		repo.candidate(t, &absence)
		a := new(witnessReplay).review(t, direct, absence)
		if !a.Green || !strings.Contains(a.Results[0].Reason, "format=v1") ||
			!strings.Contains(a.Results[1].Reason, "obsolete=absent") {
			t.Fatal(a)
		}
		absence.Basis = proof.Defect
		if new(witnessReplay).review(t, absence).Green {
			t.Fatal("absence credited as behavior")
		}
	})
	t.Run("contradiction_recovery", func(t *testing.T) {
		inv := repo.inventory(t, recoveryPath)
		slot := repo.slot(t, inv, proof.Defect, 0, recoveryTest, "retries=1", recoveryTest)
		repo.candidate(t, &slot)
		w := &witnessReplay{conflict: true}
		first := w.review(t, slot)
		if first.BaselineReady || len(first.Results) != 1 || first.Results[0].State != witnessConflict ||
			len(first.Recovery) != 1 {
			t.Fatal(first)
		}
		t.Run("fresh", func(t *testing.T) {
			slot.Baseline = repo.record(t, slot, "red", recoveryTest, slot.Baseline.Manifest.GetManifest().Argv)
			slot.Baseline.Previous = first.Results[0]
			w.conflict = false
			w.resolved = true
			next := w.review(t, slot)
			if !next.Green || !slices.Equal(next.Results[0].SupersedesIds, []string{first.Results[0].Id}) {
				t.Fatal(next)
			}
		})
	})
}
