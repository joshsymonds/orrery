package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/evidence"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// pairedAssignment is one submission of two accepted Requirements and a supporting control, with a passing receipt
// for each position.
func pairedAssignment() (store.ChangeTask, []string, []proof.RecipeClaim, []store.NodeCheck) {
	items := make([]evidence.Item, 3)
	claims := make([]proof.RecipeClaim, 3)
	receipts := make([]store.NodeCheck, 3)
	for i, name := range []string{"greeting", "farewell", "control"} {
		items[i] = evidence.Item{Conclusion: name + " holds", Capture: []string{"make", name}, Limit: 30}
		claims[i] = proof.RecipeClaim{Basis: proof.Defect, Structured: &proof.ClaimExpectation{Tests: []string{name}}}
		receipts[i] = store.NodeCheck{ID: name + "-green"}
	}
	claims[2].Basis = proof.Preservation
	task := store.ChangeTask{
		Seq: 1, Requirements: []string{"R1", "R2"}, Evidence: items[0], AdditionalEvidence: items[1:],
	}
	return task, []string{"R1", "R2", ""}, claims, receipts
}

func claimReceiver(requirement string) proof.InputRequest {
	return proof.InputRequest{Receiver: &v1.ProofRecord_Consumer{
		Scope: &v1.ProofRecord_Scope{Effective: &v1.ProofRecord_Agreement{Contract: "c"}}, Phase: "claim",
		Requirement: requirement,
	}}
}

// Each accepted claim carries its own receipt, command and tests. A receiver of one Requirement never sees another's.
func TestReceiptsKeepTheirRequirement(t *testing.T) {
	t.Parallel()
	for receiver, want := range map[string][]string{
		"":   {"R1 greeting-green greeting", "R2 farewell-green farewell", " control-green control"},
		"R1": {"R1 greeting-green greeting", " control-green control"},
		"R2": {"R2 farewell-green farewell", " control-green control"},
	} {
		task, subjects, claims, receipts := pairedAssignment()
		got, limit, err := receiptClaims(task, subjects, claims, receipts, claimReceiver(receiver))
		if err != nil {
			t.Errorf("receiver %q: %v", receiver, err)
			continue
		}
		rows := make([]string, 0, len(got))
		for _, c := range got {
			rows = append(rows, c.Requirement+" "+c.Run+" "+strings.Join(c.Witnesses, ","))
			if c.Task != "T1" || c.Phase != "claim" || c.Agreement.GetContract() != "c" ||
				c.Conclusion != c.Witnesses[0]+" holds" || !slices.Equal(c.Argv, []string{"make", c.Witnesses[0]}) {
				t.Errorf("receiver %q: claim %+v mixes items", receiver, c)
			}
		}
		if !slices.Equal(rows, want) || limit != 30 {
			t.Errorf("receiver %q: claims %q within %d, want %q", receiver, rows, limit, want)
		}
	}
}

func TestReceiptsRefuseGapsInAnySubject(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		edit func(subjects *[]string, claims *[]proof.RecipeClaim, receipts []store.NodeCheck)
		want error
	}{
		"missing receipt": {func(_ *[]string, _ *[]proof.RecipeClaim, receipts []store.NodeCheck) {
			receipts[1] = store.NodeCheck{}
		}, proof.ErrMissingProgress},
		"missing identity": {func(_ *[]string, claims *[]proof.RecipeClaim, _ []store.NodeCheck) {
			*claims = (*claims)[:2]
		}, proof.ErrStale},
		"missing subject": {func(subjects *[]string, _ *[]proof.RecipeClaim, _ []store.NodeCheck) {
			*subjects = (*subjects)[:2]
		}, proof.ErrStale},
		// R1's change says nothing about R2, whose own evidence only shows that something was kept.
		"another Requirement's change": {func(_ *[]string, claims *[]proof.RecipeClaim, _ []store.NodeCheck) {
			(*claims)[1].Basis = proof.Preservation
		}, enginehost.ErrMissingDelta},
		"control without a change": {func(_ *[]string, claims *[]proof.RecipeClaim, _ []store.NodeCheck) {
			(*claims)[0].Basis, (*claims)[1].Basis = proof.AlreadySatisfied, proof.AlreadySatisfied
		}, enginehost.ErrMissingDelta},
	} {
		// A gap in one Requirement refuses every receiver of the submission.
		for _, receiver := range []string{"", "R1", "R2"} {
			task, subjects, claims, receipts := pairedAssignment()
			tc.edit(&subjects, &claims, receipts)
			got, _, err := receiptClaims(task, subjects, claims, receipts, claimReceiver(receiver))
			if !errors.Is(err, tc.want) || got != nil {
				t.Errorf("%s for %q: claims %v, %v; want %v", name, receiver, got, err, tc.want)
			}
		}
	}
}

// A supporting control needs a change in the assignment, and stands for no Requirement.
func TestSupportingControlBesideSatisfiedRequirement(t *testing.T) {
	t.Parallel()
	task, subjects, claims, receipts := pairedAssignment()
	claims[1].Basis = proof.AlreadySatisfied
	got, _, err := receiptClaims(task, subjects, claims, receipts, claimReceiver("R2"))
	if err != nil || len(got) != 2 || got[1].Requirement != "" {
		t.Fatalf("claims = %+v, %v; want R2 and the unattributed control", got, err)
	}
	// The support showing a change must not pay for a Requirement that shows none.
	claims[1].Basis, claims[2].Basis = proof.Preservation, proof.Defect
	if _, _, err = receiptClaims(task, subjects, claims, receipts, claimReceiver("")); !errors.Is(
		err, enginehost.ErrMissingDelta) {
		t.Errorf("support covered R2's control: %v", err)
	}
}

// Pairs are labelled with the subject each was accepted for, and cite separate captures.
func TestComparisonPairsNameTheirRequirement(t *testing.T) {
	t.Parallel()
	_, subjects, claims, receipts := pairedAssignment()
	pairs := make([]enginehost.ReleaseComparison, len(receipts))
	for i, after := range receipts {
		pairs[i] = enginehost.ReleaseComparison{
			Task: "T1", Slot: i, Before: store.NodeCheck{ID: after.ID + "-before"}, After: after,
		}
	}
	if err := bindPairs(pairs, claims, subjects); err != nil {
		t.Fatal(err)
	}
	for i, pair := range pairs {
		if pair.Requirement != subjects[i] || pair.Claim != claims[i].Structured || pair.After.ID != receipts[i].ID {
			t.Errorf("pair %d = %+v, want subject %q", i, pair, subjects[i])
		}
	}
	if err := bindPairs(pairs[:2], claims, subjects); !errors.Is(err, proof.ErrStale) {
		t.Errorf("a missing pair gave %v", err)
	}
}

func TestAssignmentQuestionNamesEachItem(t *testing.T) {
	t.Parallel()
	texts := map[string]string{"R1": "Greets.", "R2": "Says goodbye."}
	// One Requirement keeps its original question, so its stored answer still serves it.
	if got := assignmentQuestion([]string{"R1", "R1"}, texts); got != "R1 Greets." {
		t.Errorf("one Requirement asks %q", got)
	}
	want := "R1 Greets.\nR2 Says goodbye.\nItem 1 is the accepted evidence for R1.\n" +
		"Item 2 is the accepted evidence for R2.\nItem 3 supports the assignment."
	if got := assignmentQuestion([]string{"R1", "R2", ""}, texts); got != want {
		t.Errorf("two Requirements ask %q, want %q", got, want)
	}
}
