package proof

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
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

type stageWitnessAccess struct{}

func (stageWitnessAccess) AuthorizeProof(
	context.Context,
	Principal,
	*v1.ProofRecord_Scope,
	*v1.ProofRecord_Output,
) error {
	return nil
}

type stageControlJudge struct{ *reviewProbe }

func (j stageControlJudge) Review(ctx context.Context, in ReviewInput) (*ReviewReturn, error) {
	reply, err := j.reviewProbe.Review(ctx, in)
	if err == nil && in.Assertions[0].Preservation {
		reply.Verdicts[0].Execution.Outcome = passed
		reply.Finding.Observed = "count=2"
	}
	return reply, err
}

func TestProofStageWitnesses(t *testing.T) {
	scope := &v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}
	auth := RunAuthority{Access: Access{Principal: Principal{ID: "stage"}, Authorizer: stageWitnessAccess{}}}
	for _, name := range []string{"wrong failure", "skipped witness", "stale overlay", "independent baseline control without delta", "shared baseline control", "independent delta", "isolated red then green"} {
		t.Run(name, func(t *testing.T) {
			slot := countSlot(scope, 0)
			run := &slot.Baseline
			member := run.Observation.GetObservation().Members[0]
			switch name {
			case "wrong failure":
				run.Report = []byte("--- FAIL: TestOther (0s)\ncount=1")
			case "skipped witness":
				run.Report = []byte("--- SKIP: TestCount (0s)\ncount=1")
			case "stale overlay":
				run.Manifest.GetManifest().ActualOverlays[0].Sha256 = "stale"
			case "independent baseline control without delta", "shared baseline control", "independent delta":
				slot.Basis = Preservation
				run.Report = slot.Candidate.Report
				run.Observation.GetObservation().ExitCode = proto.Int32(0)
				member.State = passed
			}
			member.Reason = string(run.Report)
			run.Output.Sha256 = fmt.Sprintf("%x", sha256.Sum256(run.Report))
			run.Output.Size = proto.Int64(int64(len(run.Report)))
			probe := new(reviewProbe)
			batch := WitnessBatch{
				Write: Append{Scope: scope, WriteID: "stage"},
				Slots: []WitnessSlot{slot},
				Judge: stageControlJudge{probe},
				Store: probe,
			}
			if name == "independent delta" {
				batch.Slots = append(batch.Slots, countSlot(scope, 1))
			}
			if name == "shared baseline control" {
				delta := countSlot(scope, 1)
				delta.Baseline.Attempt.GetAttempt().Run = run.Output.Run
				delta.Baseline.Output.Run = run.Output.Run
				batch.Slots[0].DeltaExpectationID = delta.Baseline.Expectation.Id
				batch.Slots = append(batch.Slots, delta)
			}
			result, err := batch.ReviewStage(t.Context(), auth, "task")
			want := name == "isolated red then green" || name == "independent delta"
			if err != nil || result.Green != want || result.BaselineReady != want || len(probe.records) == 0 ||
				probe.records[0].Actor != "stage" ||
				!want && len(probe.calls) != len(batch.Slots) {
				t.Fatal(result, probe.calls, err)
			}
			if slot.Basis == Preservation && !allProven(result.Results) {
				t.Fatal("control itself should pass")
			}
		})
	}
}

func TestAggregateClaimWitness(t *testing.T) {
	scope := &v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}
	slot := countSlot(scope, 2)
	slot.Expected = "the counter advances"
	slot.Claim = &ClaimExpectation{
		Receiver:   proto.CloneOf(slot.Receiver),
		ItemDigest: "authorized",
		Conclusion: "increment once",
		Assertion:  slot.Expected,
		Tests:      []string{"TestCount", "TestCount/once"},
	}
	for _, run := range []*WitnessRun{&slot.Baseline, &slot.Candidate} {
		exp := run.Expectation.GetExpectation()
		exp.Assertion, exp.Member = "accepted-claim", "accepted-claim"
		run.Observation.GetObservation().Members[0].Name = exp.Member
	}
	if err := slot.validate(scope, "task"); err != nil {
		t.Fatal(err)
	}
	slot.Claim.Receiver.Slot = proto.Uint32(0)
	if err := slot.validate(scope, "task"); err == nil {
		t.Fatal("wrong slot accepted")
	}
	slot.Claim.Receiver = proto.CloneOf(slot.Receiver)
	slot.Claim.Conclusion = "count=2"
	if err := slot.validate(scope, "task"); err == nil {
		t.Fatal("ignored declared literal")
	}
	slot.Claim.Conclusion = "increment once"
	for _, tc := range []struct {
		report, quote string
		red, ok       bool
	}{
		{"--- FAIL: TestCount\n--- FAIL: TestCount/once\nunchanged", "unchanged", true, true},
		{"--- PASS: TestCount\n--- PASS: TestCount/once\nincremented", "incremented", false, true},
		{"--- PASS: TestCount\n--- PASS: TestCount/twice", "TestCount", false, false},
		{"--- FAIL: TestCount\n--- PASS: TestCount/once\n--- FAIL: TestCount/twice", "twice", true, false},
		{"--- PASS: TestCount\n--- PASS: TestCount/once", "unseen", false, false},
		{"--- PASS: TestCount\n--- PASS: TestCount/once", "", false, false},
		{"--- PASS: TestCount\n--- PASS: TestCount/once\n--- FAIL: TestCount/once", "once", false, false},
	} {
		run, state := &slot.Candidate, passed
		if tc.red {
			run, state = &slot.Baseline, failed
		}
		run.Report = []byte(tc.report)
		run.Output.Size = proto.Int64(int64(len(tc.report)))
		run.Output.Sha256 = fmt.Sprintf("%x", sha256.Sum256(run.Report))
		finding := &Finding{Relevant: true, Unweakened: true, TestOnly: true, Observed: tc.quote}
		gap := slot.checkReport(run, finding, tc.red, &v1.ProofRecord_Verdicts{
			Execution: &v1.ProofRecord_Verdict{Outcome: state}, Assertion: &v1.ProofRecord_Verdict{Outcome: passed},
		})
		if (gap == "") != tc.ok {
			t.Fatalf("%q: %s", tc.report, gap)
		}
	}
}

func TestSolutionReportRequiresEachResult(t *testing.T) {
	claim := ClaimExpectation{Tests: []string{"TestCount/once"}, Literal: "count=1"}
	if !claim.SolutionReport("--- PASS: TestCount/once\ncount=1") {
		t.Fatal("missing explicit pass")
	}
	for _, report := range []string{"TestCount/once\ncount=1", "--- PASS: TestCount/once\ncount=10", "--- PASS: TestCount/twice\ncount=1"} {
		if claim.SolutionReport(report) {
			t.Errorf("accepted %q", report)
		}
	}
}

// A verifier already in flight may have received an unconstrained schema.
// Preserve its disagreement without granting credit or retrying a service.
func TestCommandReviewDisagreement(t *testing.T) {
	t.Parallel()
	slot := countSlot(&v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}, 0)
	slot.Claim = &ClaimExpectation{Tests: []string{"TestCount"}}
	run := &slot.Baseline
	run.CommandExit = proto.Int32(1)
	run.Observation.GetObservation().ExitCode = proto.Int32(0)
	req := &Record{Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
		Receiver: slot.Receiver,
		Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
			ObservationIds: []string{run.Observation.Id}, ExpectationIds: []string{run.Expectation.Id},
		}},
	}}}
	answer, err := new(reviewProbe).Review(t.Context(), ReviewInput{
		Witness: &WitnessContext{},
		Assertions: []Assertion{{Receiver: slot.Receiver, ExpectationID: run.Expectation.Id,
			Observations: []RecordedObservation{run.RecordedObservation}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, reason string
		edit         func(*ReviewReturn)
	}{
		{"outer exit", "inner command exit 1", func(a *ReviewReturn) { a.Verdicts[0].Execution.Outcome = passed }},
		{"joined quotes", "one contiguous quote", func(a *ReviewReturn) {
			a.Finding.Observed = "--- FAIL: TestCount (0s) / count=1"
		}},
		{"uncertain", "unresolved uncertainty", func(a *ReviewReturn) { a.Verdicts[0].Assertion.Uncertainties = []string{"unclear"} }},
		{"irrelevant", "relevant", func(a *ReviewReturn) { a.Finding.Relevant = false }},
		{"weakened", "weakening", func(a *ReviewReturn) { a.Finding.Unweakened = false }},
		{"production overlay", "test-only", func(a *ReviewReturn) { a.Finding.TestOnly = false }},
		{"recovery", "check report", func(a *ReviewReturn) { a.Recovery = []*v1.ProofRecord_Recovery{{Interruption: "check report"}} }},
	} {
		finding := *answer.Finding
		a := &ReviewReturn{Finding: &finding, Verdicts: []*v1.ProofRecord_Verdicts{proto.CloneOf(answer.Verdicts[0])}}
		tc.edit(a)
		pair, err := slot.commandFinding(req, run, a, true, true)
		if err != nil || pair.Assertion.Outcome != missing || !strings.Contains(pair.Assertion.Reason, tc.reason) {
			t.Errorf("%s: want a recorded gap, got %v, %v", tc.name, pair, err)
		} else if tc.name == "outer exit" && (pair.Execution.Outcome != contradictory || !strings.Contains(pair.Execution.Reason, tc.reason) ||
			!strings.Contains(pair.Execution.Reason, "FAILED")) {
			t.Errorf("execution lacks the measured outcome: %v", pair.Execution)
		}
	}
}

// A provider-style command chains a decoder, a new test and existing controls.
// A failed decoder can hide every test, and a working control can still pass.
func TestClaimGapNamesMissingOrMixedResult(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ report, want string }{
		{"unknown field", "no result for TestCount"},
		{"--- FAIL: TestCount\n--- PASS: TestControl", "TestControl passed"},
		{"--- FAIL: TestCount\n--- SKIP: TestControl", "TestControl skipped"},
		{"--- FAIL: TestCount\n--- FAIL: TestControl\n--- PASS: TestControl", "multiple results for TestControl"},
	} {
		slot := countSlot(&v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}, 0)
		slot.Claim = &ClaimExpectation{Tests: []string{"TestCount", "TestControl"}}
		run := &slot.Baseline
		run.Report = []byte(tc.report)
		run.Output.Size = proto.Int64(int64(len(run.Report)))
		run.Output.Sha256 = fmt.Sprintf("%x", sha256.Sum256(run.Report))
		gap := slot.checkReport(run, &Finding{}, true, &v1.ProofRecord_Verdicts{
			Execution: &v1.ProofRecord_Verdict{Outcome: failed}, Assertion: &v1.ProofRecord_Verdict{Outcome: passed},
		})
		if !strings.Contains(gap, tc.want) {
			t.Errorf("gap %q, want %q", gap, tc.want)
		}
	}
}

// The authorized conclusion names the required result. The generated
// assertion can describe how the test was selected without declaring more
// output. Both proof 2 rejections on the provider Change included -count=1.
func TestClaimSeparatesInvocationFromDeclaredOutput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		conclusion, assertion, literal string
		valid                          bool
	}{
		{"the counter advances", "go test -count=1 -run=TestCount passes", "", true},
		{"reports count=2", "go test -count=1 reports count=2", "count=2", true},
		{"reports count=2", "go test -count=1 passes", "", false},
		{"reports count=2", "go test -count=1 passes", "count=1", false},
		{"the counter advances", "TestCount passes", "count=2", false},
	} {
		slot := countSlot(&v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}, 0)
		slot.Expected = tc.assertion
		slot.Baseline.Expectation.GetExpectation().Assertion = "accepted-claim"
		slot.Claim = &ClaimExpectation{
			Receiver: slot.Receiver, ItemDigest: "authorized", Conclusion: tc.conclusion,
			Assertion: tc.assertion, Tests: []string{"TestCount"}, Literal: tc.literal,
		}
		if err := slot.validateClaim(); (err == nil) != tc.valid {
			t.Errorf("conclusion %q assertion %q literal %q: %v", tc.conclusion, tc.assertion, tc.literal, err)
		}
	}
}

func TestClaimRetainsPinnedExpectationLiteral(t *testing.T) {
	t.Parallel()
	slot := countSlot(&v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}, 0)
	slot.Expected = "the counter changes"
	slot.Claim = &ClaimExpectation{
		Receiver: slot.Receiver, ItemDigest: "authorized", Conclusion: "increment the counter",
		Assertion: slot.Expected, Tests: []string{"TestCount"},
	}
	slot.Baseline.Expectation.GetExpectation().Assertion = "requires count=2"
	if err := slot.validateClaim(); err == nil {
		t.Fatal("ignored the literal in the pinned baseline expectation")
	}
}

func setWitnessReport(run *WitnessRun, report string) {
	run.Report = []byte(report)
	run.Output.Size = proto.Int64(int64(len(report)))
	run.Output.Sha256 = fmt.Sprintf("%x", sha256.Sum256(run.Report))
}

type measurementJudge struct {
	quote string
	edit  func(*ReviewReturn)
}

func (j measurementJudge) Review(ctx context.Context, in ReviewInput) (*ReviewReturn, error) {
	reply, err := new(reviewProbe).Review(ctx, in)
	if err != nil {
		return nil, err
	}
	if in.CommandExit != nil {
		reply.Verdicts[0].Execution.Outcome = CommandOutcome(*in.CommandExit)
	}
	reply.Finding.Observed = j.quote
	if j.edit != nil {
		j.edit(reply)
	}
	return reply, nil
}

func directMeasurement(red bool, report string) (*WitnessRun, *Record, ActivationSpec) {
	scope := &v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}
	slot := countSlot(scope, 0)
	claim := &ClaimExpectation{
		Receiver: proto.CloneOf(slot.Receiver), ItemDigest: "authorized", Tests: []string{"TestCount"},
		Conclusion: "reports parallel_cases=5", Literal: "parallel_cases=5", Assertion: "the cases run in parallel",
	}
	spec := ActivationSpec{
		TaskStage: "task-candidate", Claim: claim, ClaimBasis: Direct, EvidenceDigest: claim.ItemDigest,
		ExecutionBase: "base", Candidate: "tip", Witness: "witness",
	}
	run := &slot.Candidate
	if red {
		run = &slot.Baseline
		spec.TaskStage, spec.Candidate, spec.Solution, spec.Witness = "task-witness", "base", "tip", ""
		run.Manifest.GetManifest().ActualOverlays = nil
	}
	setWitnessReport(run, report)
	run.CommandExit = proto.Int32(0)
	obs := run.Observation.GetObservation()
	obs.ExitCode = proto.Int32(0)
	obs.Members[0].State, obs.Members[0].Reason = passed, "claim witnesses recorded for review"
	exp := run.Expectation.GetExpectation()
	exp.Assertion = "accepted-claim"
	req := &Record{
		Actor: "judge",
		Scope: exp.Consumer.Scope,
		Payload: &v1.ProofRecord_Request_{Request: &v1.ProofRecord_Request{
			Receiver: exp.Consumer,
			Operation: &v1.ProofRecord_Request_Review{Review: &v1.ProofRecord_Review{
				ObservationIds: []string{run.Observation.Id}, ExpectationIds: []string{run.Expectation.Id},
			}},
		}},
	}
	return run, req, spec
}

func TestDirectMeasurementQuotes(t *testing.T) {
	t.Parallel()
	// The verifier cited these contiguous excerpts of two successful baseline commands.
	const short = `--- PASS: TestFulfillmentDependencyHold (1.00s)
PASS
ok  	github.com/joshsymonds/orrery/cmd/orreryd	19.741s
parallel_cases=0`
	const long = `=== RUN   TestFulfillmentWake
=== RUN   TestFulfillmentWake/interrupted=true
=== RUN   TestFulfillmentWake/interrupted=false
--- PASS: TestFulfillmentWake (5.91s)
    --- PASS: TestFulfillmentWake/interrupted=true (4.72s)
    --- PASS: TestFulfillmentWake/interrupted=false (1.19s)
=== RUN   TestFulfillmentRegistrationWake
--- PASS: TestFulfillmentRegistrationWake (1.54s)
=== RUN   TestFulfillmentReplacementWake
--- PASS: TestFulfillmentReplacementWake (9.62s)
=== RUN   TestFulfillmentBorrowerFirst
--- PASS: TestFulfillmentBorrowerFirst (5.65s)
=== RUN   TestFulfillmentDependencyHold
--- PASS: TestFulfillmentDependencyHold (1.49s)
PASS
ok  	github.com/joshsymonds/orrery/cmd/orreryd	28.326s
parallel_cases=0`
	for _, excerpt := range []string{short, long} {
		for _, red := range []bool{true, false} {
			want := "parallel_cases=0"
			if !red {
				want = "parallel_cases=5"
			}
			text := strings.Replace(excerpt, "parallel_cases=0", want, 1)
			report := "capture output\n" + text + "\n"
			source := fmt.Sprintf("%s at report byte %d", want, strings.Index(report, want))
			for _, quote := range []string{text, "", want, " " + strings.Join(strings.Fields(text), "\r\n") + " "} {
				run, req, spec := directMeasurement(red, report)
				spec.Claim.Tests = []string{"TestFulfillmentDependencyHold"}
				if excerpt == long {
					spec.Claim.Tests = append(
						spec.Claim.Tests,
						"TestFulfillmentWake",
						"TestFulfillmentWake/interrupted=true",
						"TestFulfillmentWake/interrupted=false",
						"TestFulfillmentRegistrationWake",
						"TestFulfillmentReplacementWake",
						"TestFulfillmentBorrowerFirst",
					)
				}
				pair, err := run.ReviewCommand(t.Context(), measurementJudge{quote: quote}, req, spec)
				if err != nil || pair.Execution.Outcome != passed || pair.Assertion.Outcome != passed ||
					!strings.Contains(pair.Assertion.Reason, source) ||
					!slices.Equal(pair.Assertion.ObservationIds, []string{run.Observation.Id}) {
					t.Errorf("red=%t quote length %d: %v, %v", red, len(quote), pair, err)
				}
			}
		}
	}
}

func TestDirectMeasurementGaps(t *testing.T) {
	t.Parallel()
	const target, serial = "parallel_cases=5", "parallel_cases=0"
	const ok = "--- PASS: TestCount\n"
	for _, tc := range []struct {
		name, report, quote, gap string
		red                      bool
	}{
		{"unchanged baseline", ok + target, target, "different", true},
		{"wrong candidate", ok + serial, serial, serial, false},
		{"missing", ok + "other_" + target, "", "missing", false},
		{"empty", ok + "parallel_cases=", "", "empty", true},
		{"contradictory", ok + target + " " + serial, target, serial, false},
		{"contradictory baseline", ok + serial + "\n" + target, serial, target, true},
		{"repeated", ok + target + " " + target, target, "multiple", false},
		{"partial", ok + target + "0", target, target + "0", false},
		{"forged", ok + target, "made up\n" + target, "quote", false},
		{"unrelated", ok + target, "TestCount", "quote", false},
		{"suffix of sibling", ok + "other_" + target + " elsewhere\n" + target, target + " elsewhere", "quote", false},
		{"prefix of sibling", ok + "other " + target + "0\n" + target, "other " + target, "multiple", false},
		{"missing test", target, "", "no result for TestCount", false},
		{"skipped test", "--- SKIP: TestCount\n" + target, "", "skipped", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			run, req, spec := directMeasurement(tc.red, tc.report)
			pair, err := run.ReviewCommand(t.Context(), measurementJudge{quote: tc.quote}, req, spec)
			if err != nil || pair.Assertion.Outcome == passed || !strings.Contains(pair.Assertion.Reason, tc.gap) ||
				!strings.Contains(pair.Assertion.Reason, target) {
				t.Errorf("want a gap naming %q and %q, got %v, %v", target, tc.gap, pair, err)
			}
			if !tc.red && tc.gap != "quote" && spec.Claim.SolutionReport(tc.report) {
				t.Errorf("dispatcher accepted %q", tc.report)
			}
		})
	}
}

func TestMeasuredBatchWitness(t *testing.T) {
	t.Parallel()
	for _, structured := range []bool{false, true} {
		for _, quote := range []string{"", "report", "conflict", "missed test"} {
			scope := &v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}
			slot := countSlot(scope, 0)
			if structured {
				slot.Claim = &ClaimExpectation{
					Receiver:   slot.Receiver,
					ItemDigest: "authorized",
					Assertion:  slot.Expected,
					Conclusion: slot.Expected,
					Literal:    slot.Expected,
					Tests:      []string{"TestCount"},
				}
			}
			judge := measurementJudge{}
			switch quote {
			case "report":
				judge.quote = string(slot.Baseline.Report)
				slot.Candidate = WitnessRun{}
			case "conflict":
				setWitnessReport(&slot.Baseline, string(slot.Baseline.Report)+"\ncount=2")
				judge.quote = "count=1"
			case "missed test":
				setWitnessReport(&slot.Baseline, string(slot.Baseline.Report)+"\n--- SKIP: TestCount")
				judge.quote = "count=1"
			}
			b := WitnessBatch{
				Write: Append{Actor: "judge", WriteID: "review", Scope: scope},
				Slots: []WitnessSlot{slot},
				Judge: judge,
				Store: new(reviewProbe),
			}
			a, err := b.ReviewTask(t.Context())
			if err != nil || a.BaselineReady != (quote == "" || quote == "report") || a.Green != (quote == "") ||
				a.BaselineReady && !strings.Contains(a.Results[0].Reason, "count=1") {
				t.Errorf("structured=%t citation %q: %v, %v", structured, quote, a, err)
			}
		}
	}
}

func TestMeasuredCommandAuthority(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(*WitnessRun, *Record){
		"other observation": func(_ *WitnessRun, req *Record) { req.GetRequest().GetReview().ObservationIds[0] = "other" },
		"other expectation": func(_ *WitnessRun, req *Record) { req.GetRequest().GetReview().ExpectationIds[0] = "other" },
		"other attempt":     func(run *WitnessRun, _ *Record) { run.Observation.GetObservation().AttemptId = "other" },
		"other run":         func(run *WitnessRun, _ *Record) { run.Output.Run = "other" },
		"other candidate":   func(run *WitnessRun, _ *Record) { run.Expectation.GetExpectation().Consumer.Scope.Candidate = "other" },
		"unlinked":          func(run *WitnessRun, _ *Record) { run.Observation.GetObservation().Members[0].Outputs = nil },
		"tampered":          func(run *WitnessRun, _ *Record) { run.Output.Sha256 = "other" },
		"timeout":           func(run *WitnessRun, _ *Record) { run.Observation.GetObservation().TimedOut = proto.Bool(true) },
		"other scope":       func(run *WitnessRun, _ *Record) { run.Observation.Scope = &v1.ProofRecord_Scope{Change: "elsewhere"} },
		"stale":             func(run *WitnessRun, _ *Record) { run.Current = false },
		"truncated":         func(run *WitnessRun, _ *Record) { run.Observation.GetObservation().Truncated = true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run, req, spec := directMeasurement(false, "--- PASS: TestCount\nparallel_cases=5")
			damage(run, req)
			pair, err := run.ReviewCommand(t.Context(), measurementJudge{quote: "parallel_cases=5"}, req, spec)
			if err == nil && pair.Assertion.Outcome == passed {
				t.Fatal("credited invalid source", pair)
			}
		})
	}
}

func TestMeasurementPreservesJudgment(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]func(*ReviewReturn){
		"other cause":       func(a *ReviewReturn) { a.Finding.Relevant = false },
		"doubt":             func(a *ReviewReturn) { a.Verdicts[0].Execution.Uncertainties = []string{"unknown inputs"} },
		"negative judgment": func(a *ReviewReturn) { a.Verdicts[0].Assertion.Outcome = failed },
		"further work":      func(a *ReviewReturn) { a.Recovery = []*v1.ProofRecord_Recovery{{Interruption: "check inputs"}} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			run, req, spec := directMeasurement(true, "--- PASS: TestCount\nparallel_cases=0")
			pair, err := run.ReviewCommand(t.Context(), measurementJudge{edit: edit}, req, spec)
			if err != nil || pair.Assertion.Outcome == passed ||
				!strings.Contains(pair.Assertion.Reason, "parallel_cases=0") {
				t.Fatal("retain the finding and measurement without credit", pair, err)
			}
		})
	}
}

func TestPreservationCommandUsesTestOverlay(t *testing.T) {
	t.Parallel()
	slot := countSlot(&v1.ProofRecord_Scope{Change: "change", Base: "base", Candidate: "tip"}, 1)
	run := slot.Baseline
	spec := ActivationSpec{ClaimBasis: Preservation, Overlay: run.Manifest.GetManifest().ActualOverlays}
	if len(spec.Overlay) == 0 {
		t.Fatal("missing test overlay")
	}
	if err := run.checkOverlay(spec, true); err != nil {
		t.Errorf("preservation rejected before review: %v", err)
	}
	spec.Overlay = nil
	if err := run.checkOverlay(spec, true); !errors.Is(err, ErrIntegrity) {
		t.Errorf("unreported overlay: %v", err)
	}
	run.Manifest.GetManifest().ActualOverlays = nil
	if err := run.checkOverlay(spec, true); !errors.Is(err, ErrUnavailable) {
		t.Errorf("control missing its pre-fix overlay: %v", err)
	}
	if err := run.checkOverlay(spec, false); err != nil {
		t.Errorf("candidate: %v", err)
	}
}

// The caller supplies one candidate's current settled claims. A passing
// control cannot borrow a different task's, requirement's or its own run.
func TestControlCoverage(t *testing.T) {
	t.Parallel()
	control := RecipeClaim{Task: "T1", Requirement: "R1", Basis: Preservation, Run: "control"}
	delta := RecipeClaim{Task: "T1", Requirement: "R1", Basis: Defect, Run: "regression"}
	if UncoveredControl([]RecipeClaim{control}) == nil {
		t.Fatal("a control by itself established the requested change")
	}
	for _, tc := range []struct {
		name string
		edit func(*RecipeClaim)
		want bool
	}{
		{"defect", func(*RecipeClaim) {}, true},
		{"direct", func(c *RecipeClaim) { c.Basis = Direct }, true},
		{"already", func(c *RecipeClaim) { c.Basis = AlreadySatisfied }, false},
		{"absence", func(c *RecipeClaim) { c.Basis = Absence }, false},
		{"same", func(c *RecipeClaim) { c.Run = control.Run }, false},
		{"missing", func(c *RecipeClaim) { c.Run = "" }, false},
		{"another task", func(c *RecipeClaim) { c.Task = "T2" }, false},
		{"other requirement", func(c *RecipeClaim) { c.Requirement = "R2" }, false},
	} {
		other := delta
		tc.edit(&other)
		for _, pair := range [][]RecipeClaim{{control, other}, {other, control}} {
			if (UncoveredControl(pair) == nil) != tc.want {
				t.Errorf("%s: %v", tc.name, pair)
			}
		}
	}
}
