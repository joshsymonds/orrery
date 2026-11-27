package store

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/evidence"
	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// amendEpic is the epic the amendment tests amend, and amendBase its base, where each amendment's red run runs.
const (
	amendEpic = "orrery-1a2b3c4/epic-amend"
	amendBase = "base-amend"
)

// amendAt returns the second the amendment tests ask for and settle an amendment at.
func amendAt() time.Time {
	return time.Unix(1700002000, 0)
}

// amendItem returns a test item with conclusion, whose capture runs one Go test in pkg.
func amendItem(pkg, conclusion string) evidence.Item {
	return evidence.Item{
		Capture:    []string{"/usr/bin/go", "test", "-run", "QuietStepRestart", pkg},
		Limit:      600,
		Conclusion: conclusion,
		Judge:      "haiku-high-ro",
		Kind:       evidence.KindTest,
		Tests:      []string{pkg + "/quiet_test.go"},
	}
}

// amendConclusion is the conclusion of R1 of the amended epic, and amendedConclusion the conclusion the owner gives it.
const (
	amendConclusion   = "a quiet step survives a restart"
	amendedConclusion = "a quiet step restarts quietly"
)

// oldAmendItem is the item R1 of the amended epic is created with. newAmendItem is the item the owner amends it to: its
// conclusion changes, which is a change of what R1 claims, so its red runs at the base. captureAmendItem is the item a
// change of how R1 is shown asks for: the same conclusion and kind, its test moved to another package.
func oldAmendItem() evidence.Item     { return amendItem("internal/enginehost", amendConclusion) }
func newAmendItem() evidence.Item     { return amendItem("cmd/orreryd", amendedConclusion) }
func captureAmendItem() evidence.Item { return amendItem("cmd/orreryd", amendConclusion) }

// createAmendEpic stores the amended epic at its base, with R1 naming oldAmendItem and R3 naming a capture item.
func createAmendEpic(t *testing.T, s *Store) {
	t.Helper()
	row := fullEpic(amendEpic)
	row.Base = amendBase
	row.Requirements = []EpicRequirement{
		{ID: "R1", Text: "quiet steps restart", Item: oldAmendItem()},
		{ID: "R3", Text: "the store keeps runs", Item: runItem()},
	}
	row.Requirements[1].Item.Kind = evidence.KindCapture
	createEpic(t, s, row)
}

// amendOwner asks, as the owner, for R1 of the amended epic to hold item, and fails the test on an error.
func amendOwner(t *testing.T, s *Store, item evidence.Item) EvidenceAmendment {
	t.Helper()
	amended, err := s.AmendEvidence(context.Background(), amendEpic, Amendment{
		Requirement: "R1", Item: item, Reason: "the conclusion is sharpened and the test moved to cmd/orreryd",
	}, Maker{By: MakerOwner}, amendAt())
	if err != nil {
		t.Fatalf("AmendEvidence: %v", err)
	}
	return amended
}

// r1Item returns the item R1 of the amended epic holds.
func r1Item(t *testing.T, s *Store) evidence.Item {
	t.Helper()
	for _, requirement := range closeRow(t, s, amendEpic).Requirements {
		if requirement.ID == "R1" {
			return requirement.Item
		}
	}
	t.Fatalf("epic %s has no Requirement R1", amendEpic)
	return evidence.Item{}
}

// storedAmendment returns amendment seq of the amended epic as the epic reads it back.
func storedAmendment(t *testing.T, s *Store, seq int64) EvidenceAmendment {
	t.Helper()
	for _, amended := range closeRow(t, s, amendEpic).Amendments {
		if amended.Seq == seq {
			return amended
		}
	}
	t.Fatalf("epic %s has no amendment %d", amendEpic, seq)
	return EvidenceAmendment{}
}

// judgedRun stores run id of the new item of R1 in phase at revision, captured with exit and judged verdict, as the
// evidence runner leaves a run it has judged. passed is what evidence.Passed gives for the phase and verdict.
func judgedRun(t *testing.T, s *Store, id, phase, revision string, exit int, verdict string) {
	t.Helper()
	judgedSpecRun(t, s, newAmendItem(), id, phase, revision, exit, verdict)
}

// judgedSpecRun stores run id of spec, an item asked for R1, as judgedRun stores a run of the new item.
func judgedSpecRun(t *testing.T, s *Store, spec evidence.Item, id, phase, revision string, exit int, verdict string) {
	t.Helper()
	ctx := context.Background()
	if err := s.AddEvidenceRun(ctx, EvidenceRun{
		ID: id, Epic: amendEpic, Item: "R1", Revision: revision, Phase: phase, Source: evidence.SourceCaptured,
		Spec: spec, Created: amendAt(),
	}); err != nil {
		t.Fatalf("AddEvidenceRun %s: %v", id, err)
	}
	if err := s.RecordEvidenceCapture(ctx, id, EvidenceCapture{Exit: exit, LogHash: "log", At: amendAt()}); err != nil {
		t.Fatalf("RecordEvidenceCapture %s: %v", id, err)
	}
	if err := s.SetEvidenceJudge(ctx, id, "judge-"+id); err != nil {
		t.Fatalf("SetEvidenceJudge %s: %v", id, err)
	}
	if err := s.RecordEvidenceVerdict(ctx, id, EvidenceVerdict{
		Verdict: verdict, Reason: "the judge read the log", Passed: evidence.Passed(phase, "", exit, verdict),
		At: amendAt(),
	}); err != nil {
		t.Fatalf("RecordEvidenceVerdict %s: %v", id, err)
	}
}

// uncapturedRun stores run id of the new item of R1 at the base as a red run that captured nothing, for notCaptured.
func uncapturedRun(t *testing.T, s *Store, id, notCaptured string) {
	t.Helper()
	ctx := context.Background()
	if err := s.AddEvidenceRun(ctx, EvidenceRun{
		ID: id, Epic: amendEpic, Item: "R1", Revision: amendBase, Phase: evidence.PhaseRed,
		Source: evidence.SourceCaptured, Spec: newAmendItem(), Created: amendAt(),
	}); err != nil {
		t.Fatalf("AddEvidenceRun %s: %v", id, err)
	}
	if err := s.RecordEvidenceCapture(ctx, id, EvidenceCapture{NotCaptured: notCaptured, At: amendAt()}); err != nil {
		t.Fatalf("RecordEvidenceCapture %s: %v", id, err)
	}
}

// amendTells returns the texts of the tells of the amended epic, in seq order, as EpicHistory reads them.
func amendTells(t *testing.T, s *Store) []string {
	t.Helper()
	history, err := s.EpicHistory(context.Background(), amendEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	texts := make([]string, 0, len(history.Tells))
	for _, tell := range history.Tells {
		texts = append(texts, tell.Text)
	}
	return texts
}

// settle settles amendment A1 of the amended epic at amendAt and fails the test on an error.
func settle(t *testing.T, s *Store) {
	t.Helper()
	if err := s.SettleAmendment(context.Background(), amendEpic, 1, amendAt()); err != nil {
		t.Fatalf("SettleAmendment: %v", err)
	}
}

// moveStoredBase stores stored-2 as the stored base of the amended epic, as a passed batch moves it.
func moveStoredBase(t *testing.T, s *Store) {
	t.Helper()
	if _, err := s.fixtureExec(context.Background(), `UPDATE epics SET stored_base = 'stored-2' WHERE id = ?`,
		amendEpic); err != nil {
		t.Fatalf("move stored base: %v", err)
	}
}

func TestAmendEvidenceStartsCheckingAndKeepsTheItem(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)

	got := amendOwner(t, s, newAmendItem())
	want := EvidenceAmendment{
		Epic:        amendEpic,
		Seq:         1,
		Requirement: "R1",
		Amender:     AmenderOwner,
		Prior:       oldAmendItem(),
		Item:        newAmendItem(),
		Reason:      "the conclusion is sharpened and the test moved to cmd/orreryd",
		Base:        amendBase,
		State:       AmendmentChecking,
		RedRun:      AmendmentWorkID(amendEpic, 1, AmendmentRed, 0),
		Created:     amendAt(),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("AmendEvidence = %+v, want %+v", got, want)
	}
	if stored := storedAmendment(t, s, 1); !reflect.DeepEqual(stored, want) {
		t.Errorf("Epic amendment 1 = %+v, want %+v", stored, want)
	}
	if item := r1Item(t, s); !reflect.DeepEqual(item, oldAmendItem()) {
		t.Errorf("R1 item while checking = %+v, want the old item %+v", item, oldAmendItem())
	}
	open, err := s.OpenAmendments(context.Background())
	if err != nil {
		t.Fatalf("OpenAmendments: %v", err)
	}
	if len(open) != 1 || open[0].Seq != 1 {
		t.Errorf("OpenAmendments = %+v, want amendment 1 alone", open)
	}
}

func TestAmendmentWorkIDIsStablePerPartAndAttempt(t *testing.T) {
	t.Parallel()
	first := AmendmentWorkID(amendEpic, 1, AmendmentRed, 0)
	if again := AmendmentWorkID(amendEpic, 1, AmendmentRed, 0); again != first {
		t.Errorf("AmendmentWorkID twice = %s and %s, want the same id", first, again)
	}
	others := []string{
		AmendmentWorkID(amendEpic, 1, AmendmentRed, 1), AmendmentWorkID(amendEpic, 2, AmendmentRed, 0),
		AmendmentWorkID(amendEpic, 1, AmendmentGreen, 0), AmendmentWorkID("other", 1, AmendmentRed, 0),
	}
	for _, other := range others {
		if other == first {
			t.Errorf("AmendmentWorkID %s repeats for other inputs", other)
		}
	}
	if len(first) != nodeIDLength {
		t.Errorf("AmendmentWorkID length = %d, want %d", len(first), nodeIDLength)
	}
}

func TestAmendEvidenceRefusals(t *testing.T) {
	t.Parallel()
	changed := newAmendItem()
	changed.Conclusion = "a quiet step is quiet"
	noKind := newAmendItem()
	noKind.Kind = ""
	cases := []struct {
		name    string
		amend   Amendment
		prepare func(t *testing.T, s *Store)
		want    string
	}{
		{
			name:  "a Requirement the epic does not hold",
			amend: Amendment{Requirement: "R9", Item: newAmendItem()},
			want:  `epic orrery-1a2b3c4/epic-amend has no Requirement "R9"`,
		},
		{
			name:  "an item evidence.Check refuses",
			amend: Amendment{Requirement: "R1", Item: noKind},
			want:  "item: kind: none, name test, capture or supplied",
		},
		{
			name:  "the item the Requirement holds",
			amend: Amendment{Requirement: "R1", Item: oldAmendItem()},
			want:  "R1 already holds this item",
		},
		{
			name: "the item the Requirement holds, its empty lists given as []",
			amend: Amendment{Requirement: "R1", Item: func() evidence.Item {
				item := oldAmendItem()
				item.Artifacts, item.Supplied = []string{}, []string{}
				return item
			}()},
			want: "R1 already holds this item",
		},
		{
			name:    "a second amendment while one is checking",
			amend:   Amendment{Requirement: "R1", Item: changed},
			prepare: func(t *testing.T, s *Store) { t.Helper(); amendOwner(t, s, newAmendItem()) },
			want:    "R1 has an amendment that is not settled yet",
		},
		{
			name:  "a Requirement dropped as met at the base",
			amend: Amendment{Requirement: "R1", Item: newAmendItem()},
			prepare: func(t *testing.T, s *Store) {
				t.Helper()
				if _, err := s.fixtureExec(context.Background(),
					`UPDATE epic_requirements SET dropped_by = 2 WHERE epic = ? AND id = 'R1'`, amendEpic); err != nil {
					t.Fatalf("drop R1: %v", err)
				}
			},
			want: "R1 was dropped as already met at the epic's base by decision 2",
		},
		{
			name:  "an epic in an ended phase",
			amend: Amendment{Requirement: "R1", Item: newAmendItem()},
			prepare: func(t *testing.T, s *Store) {
				t.Helper()
				if _, err := s.fixtureExec(context.Background(),
					`UPDATE epics SET phase = 'released' WHERE id = ?`, amendEpic); err != nil {
					t.Fatalf("release epic: %v", err)
				}
			},
			want: "epic orrery-1a2b3c4/epic-amend is released, an ended phase, and takes no evidence amendment",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openEpicStore(t)
			createAmendEpic(t, s)
			if tc.prepare != nil {
				tc.prepare(t, s)
			}
			before := len(closeRow(t, s, amendEpic).Amendments)
			_, err := s.AmendEvidence(context.Background(), amendEpic, tc.amend, Maker{By: MakerOwner}, amendAt())
			var refusal RefusalError
			if !errors.As(err, &refusal) || refusal.Error() != tc.want {
				t.Fatalf("AmendEvidence = %v, want the refusal %q", err, tc.want)
			}
			if after := len(closeRow(t, s, amendEpic).Amendments); after != before {
				t.Errorf("amendments after the refusal = %d, want %d: a refusal stores nothing", after, before)
			}
			if item := r1Item(t, s); !reflect.DeepEqual(item, oldAmendItem()) {
				t.Errorf("R1 item after the refusal = %+v, want the old item", item)
			}
		})
	}
}

func TestAmendEvidenceOfAnUnknownEpicIsErrNoEpic(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	amend := Amendment{Requirement: "R1", Item: newAmendItem()}
	if _, err := s.AmendEvidence(
		context.Background(),
		"no-such-epic",
		amend,
		Maker{By: MakerOwner},
		amendAt(),
	); !errors.Is(
		err,
		ErrNoEpic,
	) {
		t.Errorf("AmendEvidence of an unknown epic = %v, want ErrNoEpic", err)
	}
}

func TestOwnerMayChangeTheConclusion(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	changed := oldAmendItem()
	changed.Conclusion = amendedConclusion
	if got := amendOwner(t, s, changed); got.State != AmendmentChecking || got.Item.Conclusion != changed.Conclusion {
		t.Errorf("owner AmendEvidence with a new conclusion = %+v, want checking with that conclusion", got)
	}
}

// TestAmendShownOwnerCaptureAppliesOnceStored checks that a change of how R1 is shown, with the conclusion and kind kept,
// is applied with its reason once stored: no red run at the base is needed, so the amendment is not left checking.
func TestAmendShownOwnerCaptureAppliesOnceStored(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)

	amended, err := s.AmendEvidence(ctx, amendEpic, Amendment{
		Requirement: "R1", Item: captureAmendItem(), Reason: "the test moved to cmd/orreryd",
	}, Maker{By: MakerOwner}, amendAt())
	if err != nil {
		t.Fatalf("AmendEvidence: %v", err)
	}
	if amended.State != AmendmentApplied || amended.Settled != amendAt() {
		t.Fatalf("AmendEvidence of how R1 is shown = %s settled %v, want applied at %v with no red run",
			amended.State, amended.Settled, amendAt())
	}
	if item := r1Item(t, s); !reflect.DeepEqual(item, captureAmendItem()) {
		t.Errorf("R1 item after the amendment = %+v, want the capture item %+v", item, captureAmendItem())
	}
	text := decisionNamed(t, s, amendEpic, "amend-1").Text
	for _, want := range []string{
		"owner amended the evidence of R1 (A1): the test moved to cmd/orreryd.",
		"It keeps the conclusion and kind, so it needs no red run at the epic's base.",
		itemsText(oldAmendItem(), captureAmendItem()),
	} {
		if !strings.Contains(text, want) {
			t.Errorf("decision amend-1 = %q, want it to hold %q", text, want)
		}
	}
	state, cause := triggerRow(t, s, amendEpic, "amend-1")
	wantCause := "evidence of R1 amended by the owner (A1): the next integrate captures the new item at its candidate"
	if state != triggerPending || cause != wantCause {
		t.Errorf("trigger amend-1 = %s %q, want pending %q", state, cause, wantCause)
	}
	if open, err := s.OpenAmendments(ctx); err != nil || len(open) != 0 {
		t.Errorf("OpenAmendments after the amendment = %v, %v, want none", open, err)
	}
}

// TestAmendShownCaptureCapturesGreenAtAMovedStoredBase checks that a change of how R1 is shown is applied at once, with
// its green run captured at the moved stored base and no red run at the base.
func TestAmendShownCaptureCapturesGreenAtAMovedStoredBase(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	moveStoredBase(t, s)

	amended := amendOwner(t, s, captureAmendItem())

	green := AmendmentWorkID(amendEpic, 1, AmendmentGreen, 0)
	if amended.State != AmendmentCapturing || amended.StoredBase != "stored-2" || amended.GreenRun != green {
		t.Fatalf("capture at a moved stored base = %s at %q under %q, want capturing at stored-2 under %s",
			amended.State, amended.StoredBase, amended.GreenRun, green)
	}
	if item := r1Item(t, s); !reflect.DeepEqual(item, captureAmendItem()) {
		t.Errorf("R1 item while capturing = %+v, want the capture item applied", item)
	}
}

// TestAmendShownOwnerClaimChangeStillChecks checks that a change of the kind, which is what R1 claims, is still checking
// with the old item kept, so its red run at the base decides it.
func TestAmendShownOwnerClaimChangeStillChecks(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	kind := captureAmendItem()
	kind.Kind, kind.Tests = evidence.KindCapture, nil

	if got := amendOwner(t, s, kind); got.State != AmendmentChecking {
		t.Errorf("owner AmendEvidence with a new kind = %s, want checking", got.State)
	}
	if item := r1Item(t, s); !reflect.DeepEqual(item, oldAmendItem()) {
		t.Errorf("R1 item while checking = %+v, want the old item", item)
	}
}

// amendWaitsForWork is the refusal of an amendment that changes how R1 is shown while evidence work is under way.
const amendWaitsForWork = "R1 keeps its conclusion and kind, so it applies at once, which waits for the evidence, " +
	"integrate or sync run under way to end"

// integrateUnderWay starts an integrate run of the amended epic with its revision, which captures R1 under its own ids,
// and returns it.
func integrateUnderWay(t *testing.T, s *Store) NodeRun {
	t.Helper()
	ctx := context.Background()
	run := NodeRun{Path: "plan/S1/integrate", ID: "integrate-run", Node: "integrate", Kind: "integrate"}
	if err := s.StartNodes(ctx, amendEpic, []NodeRun{run}, nil, amendAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	if err := s.PrepareNode(ctx, amendEpic, run.Path, 0, "candidate-1", "refs"); err != nil {
		t.Fatalf("PrepareNode: %v", err)
	}
	return run
}

// TestAmendShownCaptureWaitsForEvidenceWorkUnderWay checks that a change of how R1 is shown is refused while an integrate
// run that captures R1 is under way, since applying it would leave that run's stored runs stale, and that the same
// amendment applies once the run has ended.
func TestAmendShownCaptureWaitsForEvidenceWorkUnderWay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	run := integrateUnderWay(t, s)
	capture := Amendment{Requirement: "R1", Item: captureAmendItem(), Reason: "the test moved to cmd/orreryd"}

	_, err := s.AmendEvidence(ctx, amendEpic, capture, Maker{By: MakerOwner}, amendAt())
	var refusal RefusalError
	if !errors.As(err, &refusal) || refusal.Error() != amendWaitsForWork {
		t.Fatalf("AmendEvidence under way = %v, want the refusal %q", err, amendWaitsForWork)
	}
	if amendments := closeRow(t, s, amendEpic).Amendments; len(amendments) != 0 {
		t.Errorf("amendments after the refusal = %+v, want none stored", amendments)
	}

	if err = s.EndNodes(ctx, amendEpic, []NodeEnd{{Path: run.Path, Outcome: "passed"}}, amendAt()); err != nil {
		t.Fatalf("EndNodes: %v", err)
	}
	amended, err := s.AmendEvidence(ctx, amendEpic, capture, Maker{By: MakerOwner}, amendAt())
	if err != nil {
		t.Fatalf("AmendEvidence once the run ended: %v", err)
	}
	if amended.State != AmendmentApplied {
		t.Errorf("amendment once the run ended = %s, want applied", amended.State)
	}
}

func TestSettleAmendmentAppliesARedThatFailsAtTheBase(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	amended := amendOwner(t, s, newAmendItem())

	settle(t, s)
	if stored := storedAmendment(t, s, 1); stored.State != AmendmentChecking {
		t.Fatalf("amendment with no red run = %s, want checking: a settle with no work writes nothing", stored.State)
	}

	judgedRun(t, s, amended.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)
	settle(t, s)

	stored := storedAmendment(t, s, 1)
	if stored.State != AmendmentApplied || stored.Settled != amendAt() {
		t.Errorf("amendment after a red that fails = %s settled %v, want applied at %v", stored.State, stored.Settled,
			amendAt())
	}
	if item := r1Item(t, s); !reflect.DeepEqual(item, newAmendItem()) {
		t.Errorf("R1 item after the amendment = %+v, want the new item %+v", item, newAmendItem())
	}
	text := decisionNamed(t, s, amendEpic, "amend-1").Text
	for _, want := range []string{
		"owner amended the evidence of R1 (A1): the conclusion is sharpened and the test moved to cmd/orreryd.",
		"The red run " + amended.RedRun + " of the new item at the epic's base " + amendBase + " was judged fails.",
		"Prior item: " + itemJSON(oldAmendItem()) + ".", "New item: " + itemJSON(newAmendItem()) + ".",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("decision amend-1 = %q, want it to hold %q", text, want)
		}
	}
	state, cause := triggerRow(t, s, amendEpic, "amend-1")
	wantCause := "evidence of R1 amended by the owner (A1): the next integrate captures the new item at its candidate"
	if state != triggerPending || cause != wantCause {
		t.Errorf("trigger amend-1 = %s %q, want pending %q", state, cause, wantCause)
	}
	if tells := amendTells(t, s); len(tells) != 1 || tells[0] != capitalized(wantCause) {
		t.Errorf("tells = %q, want the owner told %q", tells, capitalized(wantCause))
	}

	// The settle is done: a repeat changes nothing.
	settle(t, s)
	if got := storedAmendment(t, s, 1); !reflect.DeepEqual(got, stored) {
		t.Errorf("amendment after a second settle = %+v, want it unchanged %+v", got, stored)
	}
}

func TestSettleAmendmentRefusesARedThatHoldsAtTheBase(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	amended := amendOwner(t, s, newAmendItem())
	judgedRun(t, s, amended.RedRun, evidence.PhaseRed, amendBase, 0, evidence.VerdictHolds)

	settle(t, s)

	refusal := "the red run " + amended.RedRun + " of the new item at the epic's base " + amendBase +
		" was judged holds, so the new item does not fail at the base: the judge read the log"
	stored := storedAmendment(t, s, 1)
	if stored.State != AmendmentRefused || stored.Refusal != refusal {
		t.Errorf("amendment after a red that holds = %s %q, want refused %q", stored.State, stored.Refusal, refusal)
	}
	if item := r1Item(t, s); !reflect.DeepEqual(item, oldAmendItem()) {
		t.Errorf("R1 item after the refusal = %+v, want the old item kept", item)
	}
	text := decisionNamed(t, s, amendEpic, "amend-1-refused").Text
	want := "owner amendment A1 of the evidence of R1 refused: " + refusal + ". Its reason: the conclusion is " +
		"sharpened and the test moved to cmd/orreryd." + itemsText(oldAmendItem(), newAmendItem())
	if text != want {
		t.Errorf("decision amend-1-refused = %q, want %q", text, want)
	}
	tell := "Evidence amendment A1 of R1 refused: " + refusal
	if tells := amendTells(t, s); len(tells) != 1 || tells[0] != tell {
		t.Errorf("tells = %q, want %q", tells, tell)
	}
	if open, err := s.OpenAmendments(context.Background()); err != nil || len(open) != 0 {
		t.Errorf("OpenAmendments after the refusal = %v, %v, want none", open, err)
	}
}

func TestSettleAmendmentRefusesARedWithNoVerdict(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	amended := amendOwner(t, s, newAmendItem())
	uncapturedRun(t, s, amended.RedRun, "could not start: no grant")

	settle(t, s)

	want := "the red run " + amended.RedRun + " of the new item at the epic's base " + amendBase +
		" captured nothing: could not start: no grant"
	if stored := storedAmendment(t, s, 1); stored.State != AmendmentRefused || stored.Refusal != want {
		t.Errorf("amendment after a red that captured nothing = %s %q, want refused %q", stored.State, stored.Refusal,
			want)
	}
}

// environmentRun stores an evidence run id of the amended Requirement, of phase at revision with spec, whose capture
// exited EnvironmentExit with stderr, which its reason quotes, as a capture's end records it.
func environmentRun(t *testing.T, s *Store, spec evidence.Item, id, phase, revision, stderr string) {
	t.Helper()
	ctx := context.Background()
	if err := s.AddEvidenceRun(ctx, EvidenceRun{
		ID: id, Epic: amendEpic, Item: "R1", Revision: revision, Phase: phase,
		Source: evidence.SourceCaptured, Spec: spec, Created: amendAt(),
	}); err != nil {
		t.Fatalf("AddEvidenceRun %s: %v", id, err)
	}
	if err := s.RecordEvidenceCapture(ctx, id, EvidenceCapture{
		Exit: EnvironmentExit, NotCaptured: EnvironmentNotCaptured("", stderr), At: amendAt(),
	}); err != nil {
		t.Fatalf("RecordEvidenceCapture %s: %v", id, err)
	}
}

// TestSettleAmendmentRerunsARedLostAtARestart: a red run that a restart lost is run again under the next attempt, with
// no count, while a run between losses got further, here one that exited 75; a red lost at a restart just as the red
// of the attempt before it was is not run again, since it may be what takes orreryd down, so the amendment is refused
// with that fact, which its amender reads.
func TestSettleAmendmentRerunsARedLostAtARestart(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	amendOwner(t, s, newAmendItem())
	red := func(attempt int64) string { return AmendmentWorkID(amendEpic, 1, AmendmentRed, attempt) }

	uncapturedRun(t, s, red(0), LostAtRestart)
	settle(t, s)
	environmentRun(t, s, newAmendItem(), red(1), evidence.PhaseRed, amendBase, noSlotStderr)
	settle(t, s)
	uncapturedRun(t, s, red(2), LostAtRestart)
	settle(t, s)
	if stored := storedAmendment(t, s, 1); stored.State != AmendmentChecking || stored.RedAttempt != 3 {
		t.Fatalf("amendment after a loss, an exit 75 and a loss = %s at attempt %d, want checking at 3", stored.State,
			stored.RedAttempt)
	}

	uncapturedRun(t, s, red(3), LostAtRestart)
	settle(t, s)
	stored := storedAmendment(t, s, 1)
	want := "; it was lost at a restart as the run " + red(2) + " of the attempt before it was, at the same commit, " +
		"so it may be what takes orreryd down and it was not run again"
	if stored.State != AmendmentRefused || stored.RedAttempt != 3 || !strings.HasSuffix(stored.Refusal, want) {
		t.Fatalf("amendment after two losses in a row = %s at %d %q, want refused at 3 ending %q", stored.State,
			stored.RedAttempt, stored.Refusal, want)
	}
}

// TestSettleAmendmentRerunsAnEnvironmentRedThatChanged: a red run whose capture exited EnvironmentExit is run again
// while each run's stderr differs from every earlier run's, past the two reruns it used to be held to.
func TestSettleAmendmentRerunsAnEnvironmentRedThatChanged(t *testing.T) {
	t.Parallel()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	amendOwner(t, s, newAmendItem())

	stderrs := []string{
		noSlotStderr,
		boxGoneStderr,
		"gate-remote: ssh to i-0abc1234 refused, so nothing ran (exit 75)\n",
		"gate-remote: the run was killed on the box after 30s (exit 75)\n",
	}
	for attempt, stderr := range stderrs {
		at := int64(attempt)
		environmentRun(t, s, newAmendItem(), AmendmentWorkID(amendEpic, 1, AmendmentRed, at), evidence.PhaseRed,
			amendBase, stderr)
		settle(t, s)
		if stored := storedAmendment(t, s, 1); stored.State != AmendmentChecking || stored.RedAttempt != at+1 {
			t.Fatalf("amendment after red attempt %d exited 75 = %s at attempt %d, want checking at %d",
				attempt, stored.State, stored.RedAttempt, at+1)
		}
	}
}

// TestSettleAmendmentRefusesARedThatRepeatsItsEnvironmentExit: a red run whose capture exited EnvironmentExit the same
// way as an earlier red run, its stderr the same but for its timings, load figures and ids, is not run again: nothing
// changed between the runs, so the amendment is refused with that fact and the stderr, which its amender reads, and no
// further run starts. The earlier run need not be the one just before it: a failure that comes back after another one
// is caught too.
func TestSettleAmendmentRefusesARedThatRepeatsItsEnvironmentExit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		stderrs []string
		earlier int64
	}{
		{"the run before it", []string{noSlotStderr, noSlotAgain}, 0},
		{"a run before the one before it", []string{noSlotStderr, boxGoneStderr, noSlotAgain}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openEpicStore(t)
			createAmendEpic(t, s)
			amendOwner(t, s, newAmendItem())
			for attempt, stderr := range tc.stderrs {
				id := AmendmentWorkID(amendEpic, 1, AmendmentRed, int64(attempt))
				environmentRun(t, s, newAmendItem(), id, evidence.PhaseRed, amendBase, stderr)
				settle(t, s)
			}

			last := int64(len(tc.stderrs) - 1)
			want := fmt.Sprintf("the red run %s of the new item at the epic's base %s captured nothing: %s; it exited "+
				"75, its gate's word that its environment failed it, as the earlier run %s did at the same commit "+
				"with the same stderr, so nothing changed between the runs and it was not run again",
				AmendmentWorkID(amendEpic, 1, AmendmentRed, last), amendBase,
				EnvironmentNotCaptured("", tc.stderrs[last]), AmendmentWorkID(amendEpic, 1, AmendmentRed, tc.earlier))
			stored := storedAmendment(t, s, 1)
			if stored.State != AmendmentRefused || stored.Refusal != want || stored.RedAttempt != last {
				t.Errorf("amendment after a repeated exit 75 = %s at %d %q, want refused at %d %q", stored.State,
					stored.RedAttempt, stored.Refusal, last, want)
			}
		})
	}
}

// TestSettleAmendmentWaitsForEvidenceWorkUnderWay checks that an amendment whose red passed is not applied while a node
// run that captures the Requirement under its own ids is under way: an integrate run with its revision. It is applied once
// that run has ended.
func TestSettleAmendmentWaitsForEvidenceWorkUnderWay(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		run      NodeRun
		revision string
	}{
		{
			name:     "an integrate run with its revision",
			run:      NodeRun{Path: "plan/S1/integrate", ID: "integrate-run", Node: "integrate", Kind: "integrate"},
			revision: "candidate-1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			s := openEpicStore(t)
			createAmendEpic(t, s)
			amended := amendOwner(t, s, newAmendItem())
			judgedRun(t, s, amended.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)
			if err := s.StartNodes(ctx, amendEpic, []NodeRun{tc.run}, nil, amendAt()); err != nil {
				t.Fatalf("StartNodes: %v", err)
			}
			if tc.revision != "" {
				if err := s.PrepareNode(ctx, amendEpic, tc.run.Path, 0, tc.revision, "refs"); err != nil {
					t.Fatalf("PrepareNode: %v", err)
				}
			}

			err := s.SettleAmendment(ctx, amendEpic, 1, amendAt())
			if !errors.Is(err, ErrAmendmentDeferred) {
				t.Fatalf("SettleAmendment with %s under way = %v, want ErrAmendmentDeferred", tc.name, err)
			}
			if stored := storedAmendment(t, s, 1); stored.State != AmendmentChecking {
				t.Errorf("deferred amendment = %s, want checking", stored.State)
			}
			if item := r1Item(t, s); !reflect.DeepEqual(item, oldAmendItem()) {
				t.Errorf("R1 item while deferred = %+v, want the old item", item)
			}

			if err = s.EndNodes(
				ctx,
				amendEpic,
				[]NodeEnd{{Path: tc.run.Path, Outcome: "passed"}},
				amendAt(),
			); err != nil {
				t.Fatalf("EndNodes: %v", err)
			}
			settle(t, s)
			if stored := storedAmendment(t, s, 1); stored.State != AmendmentApplied {
				t.Errorf("amendment once the run ended = %s, want applied", stored.State)
			}
		})
	}
}

// amendRelease is the running release node run of the amended epic in the release tests, at its first attempt.
func amendRelease() NodeRun {
	return NodeRun{Path: "release", ID: "release-run", Node: "release", Kind: "release"}
}

// releaseAmendEpic stores the amended epic in phase with its release node run running, the release runs runs recorded
// at its first attempt, and the runs under the release running, then asks for A1 and stores its red as judged fails at
// the base, so that only the release can hold the amendment back.
func releaseAmendEpic(t *testing.T, s *Store, phase string, runs []ReleaseRun, under ...NodeRun) {
	t.Helper()
	ctx := context.Background()
	createAmendEpic(t, s)
	if _, err := s.fixtureExec(ctx, `UPDATE epics SET phase = ? WHERE id = ?`, phase, amendEpic); err != nil {
		t.Fatalf("set phase %s: %v", phase, err)
	}
	if err := s.StartNodes(ctx, amendEpic, append([]NodeRun{amendRelease()}, under...), nil, amendAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}
	for _, run := range runs {
		run.At = amendAt()
		var err error
		if run.Part == ReleasePartCandidate {
			err = s.RecordCandidate(ctx, amendEpic, run)
		} else {
			err = s.RecordRelease(ctx, amendEpic, run)
		}
		if err != nil {
			t.Fatalf("record release run %s %d: %v", run.Part, run.Position, err)
		}
	}
	amended := amendOwner(t, s, newAmendItem())
	judgedRun(t, s, amended.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)
}

// mergedRound returns round position of the release integrator at the first attempt, which passed with the merge head,
// and failedRound one that returned blocked.
func mergedRound(position int64, head string) ReleaseRun {
	return ReleaseRun{
		Part: ReleasePartIntegrator, Position: position, Step: "integrator", Start: "tip-1", Head: head, Passed: true,
	}
}

func failedRound(position int64) ReleaseRun {
	return ReleaseRun{
		Part: ReleasePartIntegrator, Position: position, Step: "integrator", Start: "tip-1", End: "returned",
		Reason: "blocked on R3's wording",
	}
}

// candidateRun returns the candidate of the first attempt, passed at head.
func candidateRun(head string) ReleaseRun {
	return ReleaseRun{Part: ReleasePartCandidate, Start: "tip-1", Head: head, Passed: true}
}

// TestSettleAmendmentDoesNotWaitForAReleaseThatCapturesNothing checks that a running release run captures nothing, and
// so holds no amendment back, whatever it is doing: its release integrator runs no Done gate or capture on the merge it
// makes, so a merge not yet its candidate holds nothing back either. The first case is the release a replan sent back to
// planning: its fix plan runs under it and waits for the amendment to settle, so a release that held the amendment back
// would never move again.
func TestSettleAmendmentDoesNotWaitForAReleaseThatCapturesNothing(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		phase string
		runs  []ReleaseRun
		under []NodeRun
	}{
		{
			name:  "a release replanned, with its fix plan running under it",
			phase: "correcting",
			runs: []ReleaseRun{
				mergedRound(1, "merge-1"), failedRound(2),
				{Part: ReleasePartReplan, Step: "replan", Start: "tip-1", Reason: "blocked on R3's wording"},
			},
			under: []NodeRun{{Path: "release/A0/fix", ID: "fix-run", Node: "fix", Kind: "plan"}},
		},
		{
			name:  "a releasing release with no merge of its integrator",
			phase: PhaseReleasing,
		},
		{
			name:  "a releasing release whose integrator's merge is not yet its candidate",
			phase: PhaseReleasing,
			runs:  []ReleaseRun{mergedRound(1, "merge-1")},
		},
		{
			name:  "a releasing release whose candidate was prepared again, with the new merge not yet its candidate",
			phase: PhaseReleasing,
			runs: []ReleaseRun{
				mergedRound(1, "merge-1"), candidateRun("merge-1"),
				{Part: ReleasePartVerify, Head: "merge-1", Reason: "origin's main moved"}, mergedRound(4, "merge-2"),
			},
		},
		{
			name:  "a releasing release whose merge is its candidate",
			phase: PhaseReleasing,
			runs:  []ReleaseRun{mergedRound(1, "merge-1"), candidateRun("merge-1")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := openEpicStore(t)
			releaseAmendEpic(t, s, tc.phase, tc.runs, tc.under...)

			settle(t, s)

			if stored := storedAmendment(t, s, 1); stored.State != AmendmentApplied {
				t.Errorf("amendment beside %s = %s, want applied", tc.name, stored.State)
			}
			if item := r1Item(t, s); !reflect.DeepEqual(item, newAmendItem()) {
				t.Errorf("R1 item beside %s = %+v, want the new item", tc.name, item)
			}
		})
	}
}

// TestSettleAmendmentDoesNotWaitForAnIntegrateWithNoRevision checks that an integrate run that has not prepared its
// batch, which captures nothing yet, does not hold an amendment back: the batch it prepares later captures the new item.
func TestSettleAmendmentDoesNotWaitForAnIntegrateWithNoRevision(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	amended := amendOwner(t, s, newAmendItem())
	judgedRun(t, s, amended.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)
	run := NodeRun{Path: "plan/S1/integrate", ID: "integrate-run", Node: "integrate", Kind: "integrate"}
	if err := s.StartNodes(ctx, amendEpic, []NodeRun{run}, nil, amendAt()); err != nil {
		t.Fatalf("StartNodes: %v", err)
	}

	settle(t, s)

	if stored := storedAmendment(t, s, 1); stored.State != AmendmentApplied {
		t.Errorf("amendment beside an unprepared integrate = %s, want applied", stored.State)
	}
}

func TestSettleAmendmentCapturesGreenAtAMovedStoredBase(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	moveStoredBase(t, s)
	amended := amendOwner(t, s, newAmendItem())
	judgedRun(t, s, amended.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)

	settle(t, s)

	green := AmendmentWorkID(amendEpic, 1, AmendmentGreen, 0)
	repro := AmendmentWorkID(amendEpic, 1, AmendmentRepro, 0)
	stored := storedAmendment(t, s, 1)
	if stored.State != AmendmentCapturing || stored.StoredBase != "stored-2" || stored.GreenRun != green ||
		stored.ReproCheck != repro {
		t.Fatalf("amendment at a moved stored base = %+v, want capturing at stored-2 under %s and %s", stored, green,
			repro)
	}
	if item := r1Item(t, s); !reflect.DeepEqual(item, newAmendItem()) {
		t.Errorf("R1 item while capturing = %+v, want the new item applied", item)
	}
	history, err := s.EpicHistory(ctx, amendEpic)
	if err != nil {
		t.Fatalf("EpicHistory: %v", err)
	}
	for _, trigger := range history.Triggers {
		if trigger.ID == "amend-1" {
			t.Fatalf("trigger amend-1 while capturing, want none until green has run")
		}
	}

	judgedRun(t, s, green, evidence.PhaseGreen, "stored-2", 0, evidence.VerdictHolds)
	settle(t, s)
	if got := storedAmendment(t, s, 1); got.State != AmendmentCapturing {
		t.Fatalf("amendment with its reproduction not stored = %s, want capturing", got.State)
	}
	check := NodeCheck{ID: repro, Epic: amendEpic, Path: "amendment A1", Revision: "overlay", Argv: []string{"x/y"}}
	if err = s.AddNodeCheck(ctx, check, amendAt()); err != nil {
		t.Fatalf("AddNodeCheck: %v", err)
	}
	if err = s.EndNodeCheck(ctx, repro, NodeCheckEnd{Exit: 1}, amendAt()); err != nil {
		t.Fatalf("EndNodeCheck: %v", err)
	}
	settle(t, s)

	if got := storedAmendment(t, s, 1); got.State != AmendmentApplied {
		t.Errorf("amendment once green and its reproduction ended = %s, want applied", got.State)
	}
	_, cause := triggerRow(t, s, amendEpic, "amend-1")
	want := "evidence of R1 amended by the owner (A1): the green run " + green + " at the stored base stored-2 " +
		"passed; its reproduction " + repro + " at the epic's base exited 1"
	if cause != want {
		t.Errorf("trigger amend-1 cause = %q, want %q", cause, want)
	}
}

func TestSettleAmendmentRerunsAGreenLostAtARestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	moveStoredBase(t, s)
	capture := newAmendItem()
	capture.Kind, capture.Tests = evidence.KindCapture, nil
	amended, err := s.AmendEvidence(ctx, amendEpic, Amendment{
		Requirement: "R1", Item: capture, Reason: "a capture shows it",
	}, Maker{By: MakerOwner}, amendAt())
	if err != nil {
		t.Fatalf("AmendEvidence: %v", err)
	}
	judgedSpecRun(t, s, capture, amended.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)
	settle(t, s)
	green := AmendmentWorkID(amendEpic, 1, AmendmentGreen, 0)
	if stored := storedAmendment(t, s, 1); stored.GreenRun != green || stored.ReproCheck != "" {
		t.Fatalf("capturing amendment of a capture item = green %s repro %q, want %s and no reproduction",
			stored.GreenRun, stored.ReproCheck, green)
	}
	if err = s.AddEvidenceRun(ctx, EvidenceRun{
		ID: green, Epic: amendEpic, Item: "R1", Revision: "stored-2", Phase: evidence.PhaseGreen,
		Source: evidence.SourceCaptured, Spec: capture, Created: amendAt(),
	}); err != nil {
		t.Fatalf("AddEvidenceRun: %v", err)
	}
	if err = s.RecordEvidenceCapture(
		ctx,
		green,
		EvidenceCapture{NotCaptured: LostAtRestart, At: amendAt()},
	); err != nil {
		t.Fatalf("RecordEvidenceCapture: %v", err)
	}

	settle(t, s)

	stored := storedAmendment(t, s, 1)
	next := AmendmentWorkID(amendEpic, 1, AmendmentGreen, 1)
	if stored.State != AmendmentCapturing || stored.GreenAttempt != 1 || stored.GreenRun != next {
		t.Errorf("amendment after its green was lost = %s attempt %d run %s, want capturing at 1 under %s",
			stored.State, stored.GreenAttempt, stored.GreenRun, next)
	}
}

// TestSettleAmendmentAppliesAGreenLostTwiceInARow: a green run lost at a restart just as the green of the attempt
// before it was is not run again, since it may be what takes orreryd down: the amendment is applied, and its trigger,
// which wakes the planner, says so.
func TestSettleAmendmentAppliesAGreenLostTwiceInARow(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	moveStoredBase(t, s)
	capture := newAmendItem()
	capture.Kind, capture.Tests = evidence.KindCapture, nil
	amended, err := s.AmendEvidence(ctx, amendEpic, Amendment{
		Requirement: "R1", Item: capture, Reason: "a capture shows it",
	}, Maker{By: MakerOwner}, amendAt())
	if err != nil {
		t.Fatalf("AmendEvidence: %v", err)
	}
	judgedSpecRun(t, s, capture, amended.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)
	settle(t, s)
	for attempt := range int64(2) {
		green := AmendmentWorkID(amendEpic, 1, AmendmentGreen, attempt)
		if err = s.AddEvidenceRun(ctx, EvidenceRun{
			ID: green, Epic: amendEpic, Item: "R1", Revision: "stored-2", Phase: evidence.PhaseGreen,
			Source: evidence.SourceCaptured, Spec: capture, Created: amendAt(),
		}); err != nil {
			t.Fatalf("AddEvidenceRun: %v", err)
		}
		if err = s.RecordEvidenceCapture(
			ctx,
			green,
			EvidenceCapture{NotCaptured: LostAtRestart, At: amendAt()},
		); err != nil {
			t.Fatalf("RecordEvidenceCapture: %v", err)
		}
		settle(t, s)
	}

	if stored := storedAmendment(t, s, 1); stored.State != AmendmentApplied || stored.GreenAttempt != 1 {
		t.Fatalf("amendment after two lost greens = %s at %d, want applied at 1", stored.State, stored.GreenAttempt)
	}
	_, cause := triggerRow(t, s, amendEpic, "amend-1")
	want := "; it was lost at a restart as the run " + AmendmentWorkID(amendEpic, 1, AmendmentGreen, 0) +
		" of the attempt before it was, at the same commit, so it may be what takes orreryd down and it was not run again"
	if !strings.HasSuffix(cause, want) {
		t.Errorf("trigger amend-1 cause = %q, want it to end %q", cause, want)
	}
}

// TestSettleAmendmentAppliesAGreenThatRepeatsItsEnvironmentExit: a green run at the stored base whose capture exited
// EnvironmentExit the same way as an earlier green run, here the one before the one before it, is not run again: the
// amendment is applied, and its trigger, which wakes the planner, carries that fact and the stderr. A green whose
// stderr differs from every earlier one is run again first.
func TestSettleAmendmentAppliesAGreenThatRepeatsItsEnvironmentExit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	moveStoredBase(t, s)
	capture := newAmendItem()
	capture.Kind, capture.Tests = evidence.KindCapture, nil
	amended, err := s.AmendEvidence(ctx, amendEpic, Amendment{
		Requirement: "R1", Item: capture, Reason: "a capture shows it",
	}, Maker{By: MakerOwner}, amendAt())
	if err != nil {
		t.Fatalf("AmendEvidence: %v", err)
	}
	judgedSpecRun(t, s, capture, amended.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)
	settle(t, s)
	runs := []string{
		AmendmentWorkID(amendEpic, 1, AmendmentGreen, 0), AmendmentWorkID(amendEpic, 1, AmendmentGreen, 1),
		AmendmentWorkID(amendEpic, 1, AmendmentGreen, 2),
	}
	stderrs := []string{noSlotStderr, boxGoneStderr, noSlotAgain}
	for attempt, stderr := range stderrs {
		environmentRun(t, s, capture, runs[attempt], evidence.PhaseGreen, "stored-2", stderr)
		settle(t, s)
	}

	stored := storedAmendment(t, s, 1)
	if stored.State != AmendmentApplied || stored.GreenAttempt != 2 {
		t.Fatalf("amendment after a repeated green exit 75 = %s at %d, want applied at 2", stored.State,
			stored.GreenAttempt)
	}
	_, cause := triggerRow(t, s, amendEpic, "amend-1")
	want := "evidence of R1 amended by the owner (A1): the green run " + runs[2] + " at the stored base stored-2 " +
		"captured nothing: " + EnvironmentNotCaptured("", noSlotAgain) + "; it exited 75, its gate's word that its " +
		"environment failed it, as the earlier run " + runs[0] + " did at the same commit with the same stderr, so " +
		"nothing changed between the runs and it was not run again"
	if cause != want {
		t.Errorf("trigger amend-1 cause = %q, want %q", cause, want)
	}
}

func TestStopAmendment(t *testing.T) {
	t.Parallel()
	t.Run("a checking amendment is refused", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createAmendEpic(t, s)
		amended := amendOwner(t, s, newAmendItem())
		if err := s.StopAmendment(
			context.Background(),
			amendEpic,
			1,
			"revision does not resolve",
			amendAt(),
		); err != nil {
			t.Fatalf("StopAmendment: %v", err)
		}
		want := "the red run " + amended.RedRun + " of the new item at the epic's base " + amendBase +
			" could not start: revision does not resolve"
		if stored := storedAmendment(t, s, 1); stored.State != AmendmentRefused || stored.Refusal != want {
			t.Errorf("stopped checking amendment = %s %q, want refused %q", stored.State, stored.Refusal, want)
		}
	})
	t.Run("a capturing amendment is applied", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createAmendEpic(t, s)
		moveStoredBase(t, s)
		amended := amendOwner(t, s, newAmendItem())
		judgedRun(t, s, amended.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)
		settle(t, s)
		if err := s.StopAmendment(context.Background(), amendEpic, 1, "no such revision", amendAt()); err != nil {
			t.Fatalf("StopAmendment: %v", err)
		}
		if stored := storedAmendment(t, s, 1); stored.State != AmendmentApplied {
			t.Errorf("stopped capturing amendment = %s, want applied", stored.State)
		}
		_, cause := triggerRow(t, s, amendEpic, "amend-1")
		want := "evidence of R1 amended by the owner (A1): the green run " +
			AmendmentWorkID(amendEpic, 1, AmendmentGreen, 0) + " at the stored base stored-2 could not start: " +
			"no such revision"
		if cause != want {
			t.Errorf("trigger amend-1 cause = %q, want %q", cause, want)
		}
	})
}

// amendAction is an amend_evidence action that asks for R1 to hold item.
func amendAction(item evidence.Item) EpicActionInput {
	return EpicActionInput{
		Kind: ActionAmendEvidence, Requirement: "R1", Item: item, Reason: "R1's test now lives in cmd/orreryd",
	}
}

// actionState returns the state and refusal of action as planner_actions stores them.
func actionState(t *testing.T, s *Store, action PlannerAction) (state, refusal string) {
	t.Helper()
	if err := s.db.QueryRowContext(context.Background(),
		`SELECT state, refusal FROM planner_actions WHERE epic = ? AND turn = ? AND position = ?`,
		action.Epic, action.Turn, action.Position).Scan(&state, &refusal); err != nil {
		t.Fatalf("read action %d of epic %s: %v", action.Position, action.Epic, err)
	}
	return state, refusal
}

// TestAmendShownPlannerActionIsTakenAtOnce checks that an amend_evidence action that changes how R1 is shown is carried
// out once: its amendment is applied with the planner's reason in the same write, so the action is taken and no red run
// is awaited.
func TestAmendShownPlannerActionIsTakenAtOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	action := storeActionsOf(t, s, amendAction(captureAmendItem()))[0]
	if action.Requirement != "R1" || !reflect.DeepEqual(action.Item, captureAmendItem()) {
		t.Fatalf("stored action = %+v, want R1 and the new item read back", action)
	}

	for range 2 {
		if stop, err := s.CarryOutAction(ctx, action, amendAt()); err != nil || stop != nil {
			t.Fatalf("CarryOutAction = %v, %v, want no steps and no error", stop, err)
		}
	}
	amendments := closeRow(t, s, amendEpic).Amendments
	if len(amendments) != 1 {
		t.Fatalf("amendments after carrying the action out twice = %d, want 1", len(amendments))
	}
	amended := amendments[0]
	if amended.Amender != AmenderPlanner || amended.Turn != 1 || amended.Position != 1 ||
		amended.State != AmendmentApplied {
		t.Errorf("planned amendment = %+v, want the planner's, of action 1 of turn 1, applied", amended)
	}
	if state, _ := actionState(t, s, action); state != "taken" {
		t.Errorf("action once its amendment applied = %s, want taken", state)
	}
	if item := r1Item(t, s); !reflect.DeepEqual(item, captureAmendItem()) {
		t.Errorf("R1 item after the planner's amendment = %+v, want the capture item", item)
	}
	text := decisionNamed(t, s, amendEpic, "action-1-1").Text
	if !strings.HasPrefix(text, "planner amended the evidence of R1 (A1): R1's test now lives in cmd/orreryd.") ||
		!strings.Contains(text, itemsText(oldAmendItem(), captureAmendItem())) {
		t.Errorf("decision action-1-1 = %q, want the planner's amendment with both items", text)
	}
	if state, _ := triggerRow(t, s, amendEpic, "amend-1"); state != triggerPending {
		t.Errorf("trigger amend-1 = %s, want pending", state)
	}
	if tells := amendTells(t, s); len(tells) != 0 {
		t.Errorf("tells of a planner amendment = %q, want none", tells)
	}
	if pending := pendingActionsOf(t, s, amendEpic); len(pending) != 0 {
		t.Errorf("pending actions once the amendment applied = %+v, want none", pending)
	}
}

// TestAmendShownPlannerActionIsRefusedWhileEvidenceWorkIsUnderWay checks that an amend_evidence action that changes how R1
// is shown is refused, with the planner's reason and both items on record, while evidence work captures R1 under way.
func TestAmendShownPlannerActionIsRefusedWhileEvidenceWorkIsUnderWay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	integrateUnderWay(t, s)
	action := storeActionsOf(t, s, amendAction(captureAmendItem()))[0]

	if _, err := s.CarryOutAction(ctx, action, amendAt()); err != nil {
		t.Fatalf("CarryOutAction: %v", err)
	}

	requireRefusedAmendAction(t, s, action, amendWaitsForWork)
	if amendments := closeRow(t, s, amendEpic).Amendments; len(amendments) != 0 {
		t.Errorf("amendments after a refused action = %+v, want none stored", amendments)
	}
}

// requireRefusedAmendAction fails unless action, an amend_evidence action of R1 asking for an item, is recorded as refused
// with refusal: its row holds the refusal, its decision holds the refusal, the planner's reason and both items, and a
// pending trigger names the action and the refusal.
func requireRefusedAmendAction(t *testing.T, s *Store, action PlannerAction, refusal string) {
	t.Helper()
	if state, stored := actionState(t, s, action); state != "refused" || stored != refusal {
		t.Errorf("action = %s %q, want refused %q", state, stored, refusal)
	}
	id := fmt.Sprintf("action-%d-%d-refused", action.Turn, action.Position)
	want := "planner amend evidence of R1 refused: " + refusal + ". Its reason: " + action.Reason + "." +
		itemsText(oldAmendItem(), action.Item)
	if got := decisionNamed(t, s, amendEpic, id).Text; got != want {
		t.Errorf("decision %s = %q, want %q", id, got, want)
	}
	if state, cause := triggerRow(t, s, amendEpic, id); state != triggerPending ||
		cause != "planner amend evidence of R1 refused: "+refusal {
		t.Errorf("trigger %s = %s %q, want pending with the refusal", id, state, cause)
	}
}

// storeActionsOf stores actions as the pending actions of turn 1 of the amended epic, as storeActions does.
func storeActionsOf(t *testing.T, s *Store, actions ...EpicActionInput) []PlannerAction {
	t.Helper()
	return storeActions(t, s, amendEpic, actions...)
}

// storeLegacyAmendment stores amendment seq of the amended epic for action, a planner's amend_evidence action, as checking
// with prior as the item it holds, as the store stored a planner's amendment before a change of how a Requirement is
// shown applied at once. Its red run is named for attempt 0, as a checking amendment's is.
func storeLegacyAmendment(t *testing.T, s *Store, seq int64, action PlannerAction, prior evidence.Item) {
	t.Helper()
	priorItem, err := encodeItem(prior)
	if err != nil {
		t.Fatalf("encode prior item: %v", err)
	}
	item, err := encodeItem(action.Item)
	if err != nil {
		t.Fatalf("encode item: %v", err)
	}
	ctx := context.Background()
	err = s.write(ctx, func(queries *sqlcgen.Queries) error {
		return queries.InsertEpicAmendment(ctx, sqlcgen.InsertEpicAmendmentParams{
			Epic: action.Epic, Seq: seq, Requirement: action.Requirement, Amender: AmenderPlanner, Turn: action.Turn,
			Position: action.Position, PriorItem: priorItem, Item: item, Reason: action.Reason, Base: amendBase,
			RedRun: AmendmentWorkID(action.Epic, seq, AmendmentRed, 0), Created: amendAt().Unix(),
		})
	})
	if err != nil {
		t.Fatalf("store legacy amendment %d: %v", seq, err)
	}
}

// TestSettleAmendmentSettlesAPlannerAmendmentStoredChecking checks that a planner amendment stored checking, before a
// change of how a Requirement is shown applied at once, settles by its red run at the base: a red that fails applies the
// item and takes the action, and a red that holds refuses both.
func TestSettleAmendmentSettlesAPlannerAmendmentStoredChecking(t *testing.T) {
	t.Parallel()
	t.Run("a red that fails applies the item and takes the action", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createAmendEpic(t, s)
		action := storeActionsOf(t, s, amendAction(captureAmendItem()))[0]
		storeLegacyAmendment(t, s, 1, action, oldAmendItem())
		judgedSpecRun(t, s, captureAmendItem(), AmendmentWorkID(amendEpic, 1, AmendmentRed, 0), evidence.PhaseRed,
			amendBase, 1, evidence.VerdictFails)

		settle(t, s)

		if stored := storedAmendment(t, s, 1); stored.State != AmendmentApplied {
			t.Errorf("amendment after a red that fails = %s, want applied", stored.State)
		}
		if item := r1Item(t, s); !reflect.DeepEqual(item, captureAmendItem()) {
			t.Errorf("R1 item after the amendment = %+v, want the capture item", item)
		}
		if state, _ := actionState(t, s, action); state != "taken" {
			t.Errorf("action after the amendment applied = %s, want taken", state)
		}
	})
	t.Run("a red that holds refuses the item and the action", func(t *testing.T) {
		t.Parallel()
		s := openEpicStore(t)
		createAmendEpic(t, s)
		action := storeActionsOf(t, s, amendAction(captureAmendItem()))[0]
		storeLegacyAmendment(t, s, 1, action, oldAmendItem())
		judgedSpecRun(t, s, captureAmendItem(), AmendmentWorkID(amendEpic, 1, AmendmentRed, 0), evidence.PhaseRed,
			amendBase, 0, evidence.VerdictHolds)

		settle(t, s)

		stored := storedAmendment(t, s, 1)
		if stored.State != AmendmentRefused {
			t.Fatalf("amendment after a red that holds = %s, want refused", stored.State)
		}
		requireRefusedAmendAction(t, s, action, stored.Refusal)
		if item := r1Item(t, s); !reflect.DeepEqual(item, oldAmendItem()) {
			t.Errorf("R1 item after the refusal = %+v, want the old item kept", item)
		}
	})
}

// actionParkOf returns the park planner_actions links action to.
func actionParkOf(t *testing.T, s *Store, action PlannerAction) int64 {
	t.Helper()
	var park int64
	if err := s.db.QueryRowContext(context.Background(),
		`SELECT park FROM planner_actions WHERE epic = ? AND turn = ? AND position = ?`,
		action.Epic, action.Turn, action.Position).Scan(&park); err != nil {
		t.Fatalf("read park of action %d of epic %s: %v", action.Position, action.Epic, err)
	}
	return park
}

// parkNotBuilt parks the amended epic as not built with reason, a planner park, and returns the seq of its park row.
func parkNotBuilt(t *testing.T, s *Store, reason string) int64 {
	t.Helper()
	ctx := context.Background()
	if err := s.ParkEpicWaking(ctx, amendEpic, reason, NodeTrigger{ID: "workflow:" + reason, Cause: reason},
		amendAt()); err != nil {
		t.Fatalf("ParkEpicWaking: %v", err)
	}
	var seq int64
	if err := s.db.QueryRowContext(ctx, `SELECT MAX(seq) FROM epic_parks WHERE epic = ?`, amendEpic).Scan(
		&seq); err != nil {
		t.Fatalf("read park seq: %v", err)
	}
	return seq
}

// TestAmendEvidenceActionKeepsThePark checks that an amend_evidence action is linked to the planner park its epic held
// when it was carried out, and is taken with that park, since its amendment applies in the same write that links it.
func TestAmendEvidenceActionKeepsThePark(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	park := parkNotBuilt(t, s, "epic not built: R1 is not green at the stored base")
	action := storeActionsOf(t, s, amendAction(captureAmendItem()))[0]

	if _, err := s.CarryOutAction(ctx, action, amendAt()); err != nil {
		t.Fatalf("CarryOutAction: %v", err)
	}

	if state, _ := actionState(t, s, action); state != "taken" {
		t.Fatalf("action after its amendment applied = %s, want taken", state)
	}
	if got := actionParkOf(t, s, action); got != park {
		t.Errorf("park of the taken action = %d, want the park %d it answered", got, park)
	}
}

func TestSettleAmendmentRefusesARunThatIsNotTheNewItemsRed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	amended := amendOwner(t, s, newAmendItem())
	// A run of another item stored under the red's id, judged fails, must not stand in for the new item's red.
	if err := s.AddEvidenceRun(ctx, EvidenceRun{
		ID: amended.RedRun, Epic: amendEpic, Item: "R1", Revision: amendBase, Phase: evidence.PhaseRed,
		Source: evidence.SourceCaptured, Spec: oldAmendItem(), Created: amendAt(),
	}); err != nil {
		t.Fatalf("AddEvidenceRun: %v", err)
	}
	if err := s.RecordEvidenceCapture(ctx, amended.RedRun, EvidenceCapture{Exit: 1, At: amendAt()}); err != nil {
		t.Fatalf("RecordEvidenceCapture: %v", err)
	}
	if err := s.RecordEvidenceVerdict(ctx, amended.RedRun, EvidenceVerdict{
		Verdict: evidence.VerdictFails, Passed: true, At: amendAt(),
	}); err != nil {
		t.Fatalf("RecordEvidenceVerdict: %v", err)
	}

	settle(t, s)

	want := "the run " + amended.RedRun + " is not a red run of the new item at the epic's base " + amendBase
	if stored := storedAmendment(t, s, 1); stored.State != AmendmentRefused || stored.Refusal != want {
		t.Errorf("amendment = %s %q, want refused %q", stored.State, stored.Refusal, want)
	}
	if item := r1Item(t, s); !reflect.DeepEqual(item, oldAmendItem()) {
		t.Errorf("R1 item = %+v, want the old item kept", item)
	}
}

func TestCloseSettlesOpenAmendments(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := openEpicStore(t)
	createAmendEpic(t, s)
	moveStoredBase(t, s)
	owner := amendOwner(t, s, newAmendItem())
	judgedRun(t, s, owner.RedRun, evidence.PhaseRed, amendBase, 1, evidence.VerdictFails)
	settle(t, s)
	capture := runItem()
	capture.Capture[0], capture.Kind, capture.Limit = "/usr/bin/go", evidence.KindCapture, 300
	action := storeActionsOf(t, s, EpicActionInput{
		Kind: ActionAmendEvidence, Requirement: "R3", Item: capture, Reason: "a shorter limit",
	})[0]
	r3 := runItem()
	r3.Kind = evidence.KindCapture
	storeLegacyAmendment(t, s, 2, action, r3)

	if _, err := s.CloseEpic(
		ctx,
		amendEpic,
		"abandoned",
		"",
		CloserOwner,
		Maker{By: MakerOwner},
		amendAt(),
	); err != nil {
		t.Fatalf("CloseEpic: %v", err)
	}

	if got := storedAmendment(t, s, 1); got.State != AmendmentApplied {
		t.Errorf("capturing amendment after the close = %s, want applied", got.State)
	}
	refusal := "epic " + amendEpic + " closed as abandoned"
	if got := storedAmendment(t, s, 2); got.State != AmendmentRefused || got.Refusal != refusal {
		t.Errorf("checking amendment after the close = %s %q, want refused %q", got.State, got.Refusal, refusal)
	}
	if open, err := s.OpenAmendments(ctx); err != nil || len(open) != 0 {
		t.Errorf("OpenAmendments after the close = %v, %v, want none", open, err)
	}
}
