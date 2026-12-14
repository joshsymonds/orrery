package proof

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"testing"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/compose"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

type reviewProbe struct {
	writes                      []Append
	path                        string
	calls                       []string
	records                     []*Record
	invalid, conflict, solution bool
}

func (p *reviewProbe) AppendProofs(_ context.Context, in Append) (Receipt, error) {
	for _, record := range in.Records {
		if _, err := Encode(record); err != nil {
			return Receipt{}, err
		}
	}
	p.writes = append(p.writes, in)
	p.records = append(p.records, in.Records...)
	return Receipt{Sequence: in.Previous + 7}, nil
}

func (p *reviewProbe) Review(_ context.Context, in ReviewInput) (*ReviewReturn, error) {
	p.path = in.Witness.Path
	a := in.Assertions[0]
	p.calls = append(p.calls, a.ExpectationID)
	o := a.Observations[0]
	verdict := func(state v1.ProofRecord_Outcome) *v1.ProofRecord_Verdict {
		return &v1.ProofRecord_Verdict{
			Outcome:        state,
			Reason:         "compared count",
			Members:        []string{"TestCount"},
			ExpectationIds: []string{a.ExpectationID},
			ObservationIds: []string{o.Observation.Id},
		}
	}
	pair := &v1.ProofRecord_Verdicts{Receiver: a.Receiver, Execution: verdict(passed), Assertion: verdict(passed)}
	f := &Finding{
		Observed:   "count=2",
		Relevant:   true,
		TestOnly:   !p.solution,
		Unweakened: true,
		Resolved:   in.Witness.Previous != nil,
	}
	reply := &ReviewReturn{Verdicts: []*v1.ProofRecord_Verdicts{pair}, Finding: f}
	if in.Witness.Baseline == nil {
		pair.Execution = verdict(failed)
		f.Observed = "count=1"
	}
	if p.invalid {
		pair.Assertion.ObservationIds = []string{"other"}
	}
	if p.conflict {
		pair.Assertion = verdict(contradictory)
		reply.Recovery = []*v1.ProofRecord_Recovery{
			{
				AttemptId:      o.Attempt.Id,
				Generation:     1,
				ObservationIds: pair.Assertion.ObservationIds,
				Consumers:      []*v1.ProofRecord_Consumer{a.Receiver},
				Interruption:   "repeat with fresh count report",
			},
		}
	}
	return reply, nil
}

func countSlot(scope *v1.ProofRecord_Scope, slot uint32) WitnessSlot {
	consumer := &v1.ProofRecord_Consumer{
		Scope:       proto.CloneOf(scope),
		Requirement: "R",
		Obligation:  "count",
		Expectation: "total",
		Task:        "T",
		TaskVersion: 2,
		TaskTry:     1,
		Slot:        &slot,
		Phase:       redPhase,
		ConsumerId:  "count",
	}
	consumer.Scope.Candidate = scope.Base
	entry := compose.TreeEntry{Mode: "100644", Object: "oid", SHA256: "digest"}
	inv := compose.OverlayInventory{
		Base:          scope.Base,
		Candidate:     scope.Candidate,
		BaseTree:      "old",
		Tree:          "test",
		CandidateTree: "new",
		Requested:     []string{"count_test.go"},
		Entries: []compose.OverlayEntry{
			{Path: "count_test.go", Operation: "added", Actual: entry, Candidate: entry},
		},
	}
	makeRun := func(phase string) WitnessRun {
		c := proto.CloneOf(consumer)
		c.Phase = phase
		if phase == greenPhase {
			c.Scope.Candidate = inv.Candidate
		}
		record := func(kind string) *Record {
			return &Record{Id: fmt.Sprintf("%s%d%s", phase, slot, kind), Version: Version, Scope: c.Scope}
		}
		r := WitnessRun{Expectation: record("exp"), Current: true, Complete: true}
		r.Manifest, r.Attempt, r.Observation = record("manifest"), record("attempt"), record("obs")
		r.Expectation.Payload = &v1.ProofRecord_Expectation_{
			Expectation: &v1.ProofRecord_Expectation{
				Consumer:  c,
				Witness:   c.Expectation,
				Member:    "TestCount",
				Assertion: "count=2",
			},
		}
		m := &v1.ProofRecord_Manifest{Tree: inv.CandidateTree}
		state, exit := passed, int32(0)
		r.Report = []byte("--- PASS: TestCount (0s)\ncount=2")
		if phase == redPhase {
			RecordOverlay(m, &inv)
			state, exit = failed, 1
			r.Report = []byte("--- FAIL: TestCount (0s)\ncount=1")
		}
		r.Manifest.Payload = &v1.ProofRecord_Manifest_{Manifest: m}
		r.Attempt.Payload = &v1.ProofRecord_Attempt_{
			Attempt: &v1.ProofRecord_Attempt{
				AttemptId:  r.Attempt.Id,
				Generation: 1,
				ManifestId: r.Manifest.Id,
				Consumers:  []*v1.ProofRecord_Consumer{c},
				Run:        r.Attempt.Id,
			},
		}
		r.Output = &v1.ProofRecord_Output{
			Kind:      "log",
			Run:       r.Attempt.Id,
			Sha256:    fmt.Sprintf("%x", sha256.Sum256(r.Report)),
			Size:      proto.Int64(int64(len(r.Report))),
			Integrity: passed,
		}
		member := &v1.ProofRecord_Member{
			Name:    "TestCount",
			Reason:  string(r.Report),
			State:   state,
			Witness: c.Expectation,
			Outputs: []*v1.ProofRecord_Output{r.Output},
		}
		r.Observation.Payload = &v1.ProofRecord_Observation_{
			Observation: &v1.ProofRecord_Observation{
				AttemptId:  r.Attempt.Id,
				ManifestId: r.Manifest.Id,
				Members:    []*v1.ProofRecord_Member{member},
				ExitCode:   &exit,
				Integrity:  passed,
			},
		}
		return r
	}
	return WitnessSlot{
		Receiver:  consumer,
		Expected:  "count=2",
		Basis:     Defect,
		Inventory: inv,
		Baseline:  makeRun(redPhase),
		Candidate: makeRun(greenPhase),
	}
}

func TestProofReviewPaths(t *testing.T) {
	scope := &v1.ProofRecord_Scope{Base: "base", Candidate: "tip", Change: "change"}
	setup := func() (WitnessBatch, *reviewProbe) {
		p := new(reviewProbe)
		return WitnessBatch{
			Write: Append{Actor: "step", WriteID: "review", Scope: scope},
			Slots: []WitnessSlot{countSlot(scope, 0)},
			Judge: p,
			Store: p,
		}, p
	}
	for path, review := range map[string]func(WitnessBatch, context.Context) (Assessment, error){"task": WitnessBatch.ReviewTask, "amendment": WitnessBatch.ReviewAmendment, "integration": WitnessBatch.ReviewIntegration} {
		t.Run(path, func(t *testing.T) {
			b, p := setup()
			a, err := review(b, t.Context())
			if err != nil || !a.Green || p.path != path || len(p.records) != 6 {
				t.Fatal(a, err)
			}
			red := p.records[2].GetResult().GetReview()
			if red.Execution.Outcome != failed || red.Assertion.Outcome != passed || red.Assertion.Actor != "step" ||
				!proto.Equal(red, p.records[1].GetDecision().GetReview()) ||
				red.Receiver.TaskVersion != 2 {
				t.Fatal(red)
			}
		})
	}
	t.Run("phase_scopes", func(t *testing.T) {
		b, p := setup()
		b.Write.Previous = 17
		b.Slots = append(b.Slots, countSlot(scope, 1))
		a, err := b.ReviewTask(t.Context())
		if err != nil || !a.Green || len(p.writes) != 2 || a.Receipt.Sequence != 31 {
			t.Fatal(a, err)
		}
		ids := map[string]bool{}
		for i, w := range p.writes {
			if w.WriteID != []string{"review/red", "review/green"}[i] || w.Previous != int64(17+7*i) ||
				w.Scope.Candidate != []string{"base", "tip"}[i] || len(w.Records) != 6 {
				t.Fatal(w)
			}
			for _, r := range w.Records {
				if ids[r.Id] || !proto.Equal(r.Scope, w.Scope) {
					t.Fatal(r)
				}
				ids[r.Id] = true
			}
		}
	})
	t.Run("primary_and_additional", func(t *testing.T) {
		b, p := setup()
		b.Slots = append(b.Slots, countSlot(scope, 1))
		a, err := b.ReviewTask(t.Context())
		if err != nil || !a.Green || !slices.Equal(p.calls, []string{"red0exp", "red1exp", "green0exp", "green1exp"}) {
			t.Fatal(a, p.calls, err)
		}
	})
	t.Run("invalid_citations", func(t *testing.T) {
		b, p := setup()
		p.invalid = true
		if _, err := b.ReviewTask(t.Context()); !errors.Is(err, ErrForbidden) || len(p.records) > 0 {
			t.Fatal(err)
		}
		p.invalid = false
		b.Slots[0].Candidate.Expectation.GetExpectation().Consumer.TaskVersion++
		if _, err := b.ReviewTask(t.Context()); !errors.Is(err, ErrForbidden) || len(p.records) > 0 {
			t.Fatal(err)
		}
	})
	t.Run("contradiction_recovery", func(t *testing.T) {
		b, p := setup()
		p.conflict = true
		a, err := b.ReviewTask(t.Context())
		if err != nil || a.Green || len(a.Recovery) != 1 || a.Results[0].State != contradictory {
			t.Fatal(a, err)
		}
		b.Slots[0].Baseline.Previous = a.Results[0]
		b.Write.WriteID = "retry"
		b.Write.Previous = a.Receipt.Sequence
		p.conflict = false
		next, err := b.ReviewTask(t.Context())
		if err != nil || !next.Green || !slices.Equal(next.Results[0].SupersedesIds, []string{a.Results[0].Id}) {
			t.Fatal(next, err)
		}
	})
	t.Run("witness_integrity", func(t *testing.T) {
		for name, damage := range map[string]func(*WitnessSlot, *reviewProbe){
			"solution_in_overlay": func(_ *WitnessSlot, p *reviewProbe) { p.solution = true },
			"wrong_blob": func(s *WitnessSlot, _ *reviewProbe) {
				s.Baseline.Manifest.GetManifest().ActualOverlays[0].Sha256 = "other"
			},
			"sibling_value": func(s *WitnessSlot, _ *reviewProbe) {
				s.Baseline.Observation.GetObservation().Members[0].Reason = "count=4"
			},
			"unlinked_output": func(s *WitnessSlot, _ *reviewProbe) { s.Baseline.Observation.GetObservation().Members[0].Outputs = nil },
			"tampered_report": func(s *WitnessSlot, _ *reviewProbe) { s.Baseline.Output.Sha256 = "other" },
		} {
			t.Run(name, func(t *testing.T) {
				b, p := setup()
				damage(&b.Slots[0], p)
				a, err := b.ReviewTask(t.Context())
				if err != nil || a.BaselineReady || len(a.Results) != 1 || a.Results[0].State != missing {
					t.Fatal(a, err)
				}
			})
		}
	})
	t.Run("green_requires_same_assertion", func(t *testing.T) {
		b, _ := setup()
		b.Slots[0].Candidate.Observation.GetObservation().Members[0].Witness = "another"
		a, err := b.ReviewTask(t.Context())
		if err != nil || !a.BaselineReady || a.Green || a.Results[1].State != missing {
			t.Fatal(a, err)
		}
	})
	t.Run("red_before_green", func(t *testing.T) {
		b, p := setup()
		b.Slots = append(b.Slots, countSlot(scope, 1))
		b.Slots[1].Baseline.Observation.GetObservation().Truncated = true
		a, err := b.ReviewTask(t.Context())
		if err != nil || a.Green || a.BaselineReady || len(p.calls) != 2 || a.Results[1].State != missing {
			t.Fatal(a, err)
		}
	})
}
