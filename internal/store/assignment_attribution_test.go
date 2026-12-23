package store

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/evidence"
	enginev1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// pairedAssignment starts one direct assignment of R3 and R7, each with its own test, and a supporting observation.
func pairedAssignment(t *testing.T, edit func(*enginev1.EpicContract)) (*Store, ChangeTask) {
	t.Helper()
	s := graphStore(t)
	request := graphProposal()
	assignChange(t, request.Proposed.Changes[0], func(spec *enginev1.EpicContract) {
		spec.Requirements[1].Item.Capture = []string{"scripts/check", "server"}
		spec.Requirements[1].Item.Conclusion = "The server half answers."
		spec.Assignment.AdditionalEvidence = []*enginev1.EvidenceItem{{
			Kind: "capture", Capture: []string{"scripts/bench"}, Limit: 60, Judge: "reviewer",
			Conclusion: "The interface stays fast.",
		}}
		if edit != nil {
			edit(spec)
		}
	})
	beginAssigned(t, s, decideGraph(t, s, request).GetPlan())
	return s, directTask(t, s, graphFirstID, phaseAccepted)
}

// Each Requirement shows the receipts of its own proof. The supporting one is named as support and shown once.
func TestLedgerKeepsEachRequirementsReceipts(t *testing.T) {
	t.Parallel()
	s, task := pairedAssignment(t, nil)
	red := TaskBuild{Stage: evidence.PhaseRed, Base: buildBase}
	green := TaskBuild{Stage: evidence.PhaseGreen, Base: buildBase, Attempt: 1, Revision: ordinaryCandidate}
	for _, step := range [][2]TaskBuild{{{}, red}, {red, green}} {
		if err := s.SetTaskBuild(t.Context(), graphFirstID, 1, step[0], step[1]); err != nil {
			t.Fatal(err)
		}
	}
	for pos, item := range slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence) {
		name := []string{"interface", "server", "bench"}[pos]
		for _, side := range []struct {
			phase, revision string
			exit            int
		}{{evidence.PhaseRed, buildBase, 1}, {evidence.PhaseGreen, ordinaryCandidate, 0}} {
			check := NodeCheck{
				ID: name + "-" + side.phase, Epic: graphFirstID, Revision: side.revision,
				Path: OrdinaryReceiptPath(1, 0, side.phase, int64(pos)), Argv: item.Capture, Limit: item.Limit,
			}
			if err := s.AddNodeCheck(t.Context(), check, ordinaryAt(0)); err != nil {
				t.Fatal(err)
			}
			if err := s.EndNodeCheck(t.Context(), check.ID, NodeCheckEnd{Exit: side.exit}, ordinaryAt(5)); err != nil {
				t.Fatal(err)
			}
		}
	}
	p, err := s.LiveDeliveryProgress(t.Context(), graphFirstID, ordinaryAt(100))
	if err != nil {
		t.Fatal(err)
	}
	receipts := func(name string) string {
		return "before exit 1, receipt " + name + "-red at " + buildBase +
			" | candidate exit 0, receipt " + name + "-green at " + ordinaryCandidate + "\n"
	}
	want := "R3 Shared interface\n" +
		"  T1 open proof 1: " + receipts("interface") +
		"  T1 open proof 3 (supports the assignment): " + receipts("bench") +
		"R7 Server half\n" +
		"  T1 open proof 2: " + receipts("server") +
		"  T1 proof 3 (supports the assignment) as under R3\n"
	if got := strings.Join(p.LedgerLines(), "\n") + "\n"; !strings.HasSuffix(got, want) {
		t.Errorf("ledger:\n%s\nwant it to end:\n%s", got, want)
	}
}

// Supplied support sends every proof of the assignment to a judged run, and each run is linked to both Requirements.
// delivery_proofs and proof_get keep every link visible and say whose accepted evidence it is.
func TestAssignedRunsKeepTheirRequirement(t *testing.T) {
	t.Parallel()
	supplied := func(spec *enginev1.EpicContract) {
		spec.Assignment.AdditionalEvidence = []*enginev1.EvidenceItem{{
			Kind: "supplied", Supplied: []string{"docs/review.md"}, Judge: "reviewer", Conclusion: "The notes agree.",
		}}
	}
	for name, tc := range map[string]struct {
		edit func(*enginev1.EpicContract)
		// want is what R3 then R7 is told of each run beyond the link: the accepted owner, support, or nothing.
		want map[string][2]string
	}{
		"distinct proofs": {supplied, map[string][2]string{
			"interface": {"", "accepted evidence for R3"},
			"server":    {"accepted evidence for R7", ""},
			"notes":     {"supports the assignment", "supports the assignment"},
		}},
		"one proof accepted for both": {func(spec *enginev1.EpicContract) {
			supplied(spec)
			spec.Requirements[1].Item = spec.Requirements[0].Item
		}, map[string][2]string{
			"interface": {}, "server": {}, "notes": {"supports the assignment", "supports the assignment"},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, task := pairedAssignment(t, tc.edit)
			row := executionHead(t, s, graphFirstID, phaseAccepted)
			for pos, item := range slices.Concat([]evidence.Item{task.Evidence}, task.AdditionalEvidence) {
				proofRun(t, s, []string{"interface", "server", "notes"}[pos], graphFirstID, "T1", row.Base, item)
			}
			if err := s.EndEpic(t.Context(), graphFirstID, phaseDone, "integrated", nil, runEndedAt()); err != nil {
				t.Fatal(err)
			}
			record := getGraph(t, s, &v1.DeliveryGetRequest{Design: graphDesignID})
			page, err := s.ReadProofs(t.Context(), new(traceAccess).access(),
				&v1.ProofsGetRequest{Version: 1, Root: &v1.ProofsGetRequest_Change{Change: graphFirstID}})
			if err != nil {
				t.Fatal(err)
			}
			for run, notes := range tc.want {
				for i, id := range []string{"R3", "R7"} {
					at := slices.IndexFunc(
						record.Requirements,
						func(r *v1.DeliveryRequirement) bool { return r.Id == id },
					)
					got, note := findDeliveryProof(t, record.Requirements[at], run), notes[i]
					sibling := strings.HasPrefix(note, "accepted")
					if got.Applicable == sibling || sibling && got.InapplicableReason != note ||
						strings.Contains(got.Reason, "supports the assignment") != strings.HasPrefix(note, "supports") {
						t.Errorf("%s under %s: applicable %t, %q, %q; want %q", run, id, got.Applicable,
							got.InapplicableReason, got.Reason, note)
					}
					title := run + " T1 green " + id
					if note != "" {
						title += " (" + note + ")"
					}
					if !slices.ContainsFunc(page.Records, func(r *v1.ProofRecord) bool {
						return r.GetSummary().GetTitle() == title
					}) {
						t.Errorf("proof_get lacks %q in %v", title, page.Records)
					}
				}
			}
		})
	}
}
