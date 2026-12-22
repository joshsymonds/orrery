package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joshsymonds/orrery/internal/enginehost"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
	"github.com/joshsymonds/orrery/internal/store"
)

// Preserve the reviewed selector seals but measure the checkout separately
// for each revision, including the Git index in the dependency inventory.
type writerMeasurements struct{ *groupPlacement }

func (w writerMeasurements) DiscoverStage(
	ctx context.Context,
	a proof.RunAuthority,
	_ proof.StageKey,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	return w.Resolve(ctx, a, in)
}

func (w writerMeasurements) Resolve(
	ctx context.Context,
	a proof.RunAuthority,
	in proof.InputRequest,
) (proof.ResolvedInputs, error) {
	out, err := w.groupPlacement.Resolve(ctx, a, in)
	if err != nil {
		return out, err
	}
	m := out.Actual
	head := in.Receiver.Scope.Candidate
	input := func(name, value, from string) *v1.ProofRecord_Input {
		return &v1.ProofRecord_Input{
			Name:       name,
			Identity:   value,
			Sha256:     fmt.Sprintf("%x", sha256.Sum256([]byte(value))),
			Provenance: from,
			State:      v1.ProofRecord_OUTCOME_SUCCEEDED,
		}
	}
	m.SelectionBases = []*v1.ProofRecord_Input{
		input("base", m.Coverage.Basis, "git"),
		input("HEAD", head, "git"),
		input("candidate", head, "git"),
	}
	m.Sources = []*v1.ProofRecord_Input{input("solution", head, "checkout bytes")}
	m.Dependencies = []*v1.ProofRecord_Input{input("index", head, "git ls-files --stage")}
	if m.Recipe == "android" {
		m.Config = slices.DeleteFunc(
			m.Config,
			func(i *v1.ProofRecord_Input) bool { return i.Name == proof.MeasurementSeal },
		)
		for _, name := range []string{"android/", "proto/", "flake.nix", "flake.lock", "shared test fixtures"} {
			m.SelectionBases = append(
				m.SelectionBases,
				input(name, "same reader scope", "Android reader paths in candidate diff"),
			)
		}
	}
	m.Digest, err = proof.ManifestDigest(m)
	return out, err
}

func nextWriterCandidate(t *testing.T, s *groupStage, content string) {
	t.Helper()
	ctx := t.Context()
	repo := s.spec.Repository
	writeRoutingFile(t, filepath.Join(repo, "solution"), content)
	buildWiringGit(t, repo, "commit", "-qam", content)
	s.spec.Candidate = buildWiringGit(t, repo, "rev-parse", "HEAD")
	loop := store.StepLoop{
		ID:        s.spec.WriterStep,
		Stage:     store.StepStageChecks,
		Round:     int(s.spec.Round),
		StageFrom: routingNow(),
	}
	if err := s.p.st.ApplyEngine(ctx, []store.EngineOp{loop}, routingNow()); err != nil {
		t.Fatal(err)
	}
	s.spec.Round++
	step, err := s.p.st.Step(ctx, s.spec.WriterStep)
	if err != nil {
		t.Fatal(err)
	}
	var req enginehost.TaskProofRequest
	if err = json.Unmarshal([]byte(strings.TrimPrefix(step.GateSource, "task-proof-v1:")), &req); err != nil {
		t.Fatal(err)
	}
	req.Candidate, req.Round = s.spec.Candidate, s.spec.Round
	plan, err := s.p.ResolveTaskProof(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	s.spec.InputDigest = fmt.Sprintf("%x", sha256.Sum256(append(raw, plan.Spec.InputDigest...)))
	s.spec.ResolutionDigest = plan.Spec.ResolutionDigest
	s.a.Access.Stage = proof.StageKey{}
	key, err := s.p.st.PrepareStage(ctx, s.a, s.spec, s.binding)
	if err != nil {
		t.Fatal(err)
	}
	s.key, s.a.Access.Stage = key, key
}

func measuredWriter(t *testing.T) *groupStage {
	t.Helper()
	s := newGroupStage(t)
	s.placement.peer = true
	w := writerMeasurements{s.placement}
	s.driver.StageService = w
	s.runs.Services.Resolver = w
	app, ok := s.runs.Services.Application.(enginehost.ProofApplicability)
	if !ok {
		t.Fatalf("expected enginehost.ProofApplicability, got %T", s.runs.Services.Application)
	}
	app.Resolver = w
	s.runs.Services.Application = app
	return s
}

func handoffWriter(t *testing.T, s *groupStage, change string) {
	t.Helper()
	ctx := t.Context()
	prev, err := s.p.st.Step(ctx, s.spec.WriterStep)
	if err != nil {
		t.Fatal(err)
	}
	row, err := s.p.st.Epic(ctx, s.spec.Change)
	if err != nil {
		t.Fatal(err)
	}
	task := row.Tasks[0]
	next := task.Build
	next.Step = prev.ID + "-next"
	next.Rerun++
	var gate enginehost.TaskProofRequest
	if err = json.Unmarshal([]byte(strings.TrimPrefix(prev.GateSource, "task-proof-v1:")), &gate); err != nil {
		t.Fatal(err)
	}
	if change == "version" {
		next.Attempt++
		next.Rerun = 0
		gate.Version++
		gate.Try = next.Attempt
	}
	if change == "gate" {
		gate.GateDigest = "changed declaration"
	}
	gate.Step, gate.Rerun = next.Step, next.Rerun
	raw, err := json.Marshal(gate)
	if err != nil {
		t.Fatal(err)
	}
	step := store.StepAdd{
		ID:         gate.Step,
		Epic:       gate.Change,
		Task:       gate.Task,
		Revision:   gate.Base,
		Host:       s.spec.Host,
		Workspace:  s.spec.Repository,
		Unjudged:   true,
		Owned:      []string{"solution"},
		GateName:   gate.Gate,
		GateSource: "task-proof-v1:" + string(raw),
	}
	if err = s.p.st.ApplyEngine(
		ctx,
		[]store.EngineOp{store.StepEnd{ID: prev.ID, End: "done", Status: "done"}, step},
		routingNow(),
	); err != nil {
		t.Fatal(err)
	}
	if change == "version" {
		grant := store.TaskVersionInput{
			Source: store.SourceGrant,
			Step:   prev.ID,
			Reason: "include documentation",
			Files:  []string{"README.md"},
		}
		err = s.p.st.GrantTaskFiles(ctx, s.spec.Change, task.Seq, task.Build, next, grant, routingNow())
	} else {
		err = s.p.st.SetTaskBuild(ctx, s.spec.Change, task.Seq, task.Build, next)
	}
	if err != nil {
		t.Fatal(err)
	}
	s.spec.WriterStep, s.spec.Round, s.spec.Attempt = next.Step, 0, next.Rerun
	s.spec.Try, s.spec.TaskVersion = gate.Try, gate.Version
}

func TestWriterGateChangeForcesRun(t *testing.T) {
	t.Parallel()
	s := measuredWriter(t)
	due := groupObligations()
	assertOneGroupLaunch(t, s, "writer", due)
	handoffWriter(t, s, "gate")
	nextWriterCandidate(t, s, "changed gate")
	s.runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		if j.Request.GetRequest().GetSelection() != nil {
			for _, c := range j.Citations {
				if c.GetObservation() != nil {
					t.Errorf("offered %s across a changed gate", c.Id)
				}
			}
		}
		return s.placement.Decide(ctx, j)
	})
	if err := s.driver.RunBinding(t.Context(), s.a, s.spec, s.binding, *s.pin, "", due, nil); err != nil {
		t.Fatal(err)
	}
	if s.placement.launches.Load() != 2 {
		t.Fatal("missing fresh execution")
	}
}

func reuseWriterPriors(s *groupStage, only string) *atomic.Int64 {
	var offers atomic.Int64
	s.runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		r, err := s.placement.Decide(ctx, j)
		choices := r.GetDecision().GetSelection().GetDispositions()
		if len(choices) == 1 && (only == "" || j.Request.GetRequest().Receiver.Obligation == only) {
			for _, cited := range j.Citations {
				if cited.GetObservation() == nil {
					continue
				}
				offers.Add(1)
				choices[0].Action = "reuse"
				choices[0].Reason = "The changed text does not affect this witness"
				choices[0].Coverage = &v1.ProofRecord_Coverage{Basis: "same scope", Members: []string{cited.Id}}
			}
		}
		return r, err
	})
	return &offers
}

func TestWriterCandidatePriors(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := measuredWriter(t)
	due := groupObligations()
	assertOneGroupLaunch(t, s, "writer", due)
	first, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
	if err != nil {
		t.Fatal(err)
	}
	offers := reuseWriterPriors(s, "")
	s.placement.changedTree = true
	for i, content := range []string{"revision two", "revision three", "writer", "version"} {
		if content == "writer" || content == "version" {
			handoffWriter(t, s, content)
		}
		nextWriterCandidate(t, s, content)
		if err = s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil); err != nil {
			t.Fatal(err)
		}
		if got := offers.Load(); got != int64((i+1)*len(due)) || s.placement.launches.Load() != 1 {
			t.Fatalf(
				"round %d: offered %d priors, total physical launches %d",
				s.spec.Round,
				got,
				s.placement.launches.Load(),
			)
		}
		after, inspectErr := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
		if inspectErr != nil {
			t.Fatal(inspectErr)
		}
		for _, id := range due {
			old, now := groupRow(first, id), groupRow(after, id)
			if now == nil || !now.Resolved() || now.ApplicationID == old.ApplicationID ||
				now.VerdictID == old.VerdictID ||
				now.Verdicts.Receiver.Scope.Candidate != s.spec.Candidate ||
				!slices.Equal(now.Verdicts.Assertion.ObservationIds, old.Verdicts.Assertion.ObservationIds) {
				t.Fatalf("missing independent review of original observation for %s: %+v", id, now)
			}
		}
	}
}

func TestWriterPriorWithdrawal(t *testing.T) {
	t.Parallel()
	for _, hop := range []string{"producer", "intermediate"} {
		t.Run(hop, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := measuredWriter(t)
			due := groupObligations()
			withdraw := s.key.Activation
			assertOneGroupLaunch(t, s, "writer", due)
			offers := reuseWriterPriors(s, due[0])
			s.p.driver, s.p.host.proofRuns = s.driver, s.runs
			drive := func() {
				t.Helper()
				if err := s.p.drive(ctx, s.a, s.key, s.spec, s.binding, due); err != nil {
					t.Fatal(err)
				}
			}
			nextWriterCandidate(t, s, "intermediate")
			drive()
			if hop == "intermediate" {
				withdraw = s.key.Activation
			}
			nextWriterCandidate(t, s, "receiver")
			drive()
			before, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
			if err != nil || offers.Load() != 2 || s.placement.launches.Load() != 3 {
				t.Fatalf(
					"before withdrawal: %v, offers %d, launches %d",
					err,
					offers.Load(),
					s.placement.launches.Load(),
				)
			}
			if err = s.p.st.InvalidateStage(ctx, s.a, withdraw, "withdrawn "+hop); err != nil {
				t.Fatal(err)
			}
			if _, err = s.p.InspectDelivery(ctx, s.a, s.key.Activation); !errors.Is(err, store.ErrStalePeerSource) {
				t.Errorf("inspect after withdrawing %s: %v", hop, err)
			}
			drive()
			after, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
			if err != nil {
				t.Fatal(err)
			}
			used, fresh := groupRow(before, due[0]), groupRow(after, due[0])
			if fresh == nil || !fresh.Resolved() || fresh.Revision < used.Revision+2 ||
				slices.Equal(used.Verdicts.Assertion.ObservationIds, fresh.Verdicts.Assertion.ObservationIds) ||
				groupRow(after, due[1]).VerdictID != groupRow(before, due[1]).VerdictID ||
				s.placement.launches.Load() != 4 || offers.Load() != 2 {
				t.Fatalf("withdrawal did not replace just the borrowed check: %+v", after)
			}
		})
	}
}

func TestWriterPriorStopsAtNewerFailure(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := measuredWriter(t)
	due := []string{"android-jvm-test", "assembleDebug", "lintDebug"}
	s.placement.coverage = map[string][]string{"android": due}
	assertOneGroupLaunch(t, s, "Android", due)
	nextWriterCandidate(t, s, "rerun Android")
	s.placement.failed = "android-jvm-test"
	drive := func() {
		t.Helper()
		if err := s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil); err != nil {
			t.Fatal(err)
		}
	}
	drive()
	after, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
	if err != nil {
		t.Fatal(err)
	}
	if groupRow(after, "android-jvm-test").Verdicts.Assertion.Outcome != v1.ProofRecord_OUTCOME_FAILED {
		t.Fatal("missing failed JVM review")
	}
	gap := proof.StageProgress{
		Key:         s.key,
		Obligation:  "lintDebug",
		Revision:    groupRow(after, "lintDebug").Revision + 1,
		Disposition: proof.Outstanding,
		Explanation: "lint needs another run",
	}
	if err = s.p.st.CompleteStage(ctx, s.a, gap); err != nil {
		t.Fatal(err)
	}
	nextWriterCandidate(t, s, "repair Android")
	s.placement.failed = ""
	var offered atomic.Int64
	s.runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		if req := j.Request.GetRequest(); req.GetSelection() != nil {
			for _, c := range j.Citations {
				if c.GetObservation() == nil {
					continue
				}
				offered.Add(1)
				if req.Receiver.Obligation != "assembleDebug" ||
					c.Scope.Candidate != after[0].Verdicts.Receiver.Scope.Candidate {
					t.Errorf("offered stale %s for %s", c.Id, req.Receiver.Obligation)
				}
			}
		}
		return s.placement.Decide(ctx, j)
	})
	drive()
	if offered.Load() != 1 || s.placement.launches.Load() != 3 {
		t.Fatalf("offers %d, launches %d", offered.Load(), s.placement.launches.Load())
	}
}

// Two candidates can run task-check in the same writer turn. A's negative
// review commits after B's passing review, before the return of C.
func TestWriterPriorReviewOrder(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := measuredWriter(t)
	due := []string{"android-jvm-test"}
	s.placement.coverage = map[string][]string{"android": due}
	drive := func() error {
		return s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil)
	}
	a := s.a
	if err := drive(); !errors.Is(err, proof.ErrUnavailable) {
		t.Fatalf("hold A at observation: %v", err)
	}
	s.spec.Round = 0
	nextWriterCandidate(t, s, "B")
	s.placement.finish = true
	if err := drive(); err != nil {
		t.Fatal(err)
	}
	s.placement.failed = due[0]
	if err := s.runs.Resume(ctx, a); err != nil {
		t.Fatal(err)
	}
	rows, err := s.p.InspectDelivery(ctx, a, a.Access.Stage.Activation)
	if err != nil || groupRow(rows, due[0]).Verdicts.Assertion.Outcome != v1.ProofRecord_OUTCOME_FAILED {
		t.Fatalf("expected late failure of A: %v, %+v", err, rows)
	}
	s.placement.failed = ""
	s.spec.Round = 0
	nextWriterCandidate(t, s, "C")
	offers := reuseWriterPriors(s, "")
	if err = drive(); err != nil {
		t.Fatal(err)
	}
	if offers.Load() != 0 || s.placement.launches.Load() != 3 {
		t.Fatalf("returned C after A failed last: %d offers, %d launches", offers.Load(), s.placement.launches.Load())
	}
}

func TestWriterPriorUnmeasuredRound(t *testing.T) {
	t.Parallel()
	s := measuredWriter(t)
	due := groupObligations()
	assertOneGroupLaunch(t, s, "writer", due)
	nextWriterCandidate(t, s, "interrupted before discovery")
	offers := reuseWriterPriors(s, "")
	for _, content := range []string{"measure again", "after fresh review"} {
		nextWriterCandidate(t, s, content)
		if err := s.driver.RunBinding(t.Context(), s.a, s.spec, s.binding, *s.pin, "", due, nil); err != nil {
			t.Fatal(err)
		}
		if s.placement.launches.Load() != 2 {
			t.Fatalf("%s: got %d launches, %d offers", content, s.placement.launches.Load(), offers.Load())
		}
	}
	if offers.Load() != int64(len(due)) {
		t.Fatalf("offered %d priors after fresh review", offers.Load())
	}
	// Another task-check can register before the turn ends. It must
	// not invalidate evidence already reviewed for a sibling candidate.
	receiver := s.a
	s.spec.Round--
	nextWriterCandidate(t, s, "new registration in same turn")
	if _, err := s.p.InspectDelivery(t.Context(), receiver, receiver.Access.Stage.Activation); err != nil {
		t.Fatalf("lost reviewed receipt on registration: %v", err)
	}
}

type interruptedWriterReview struct{ proof.StageService }

func (interruptedWriterReview) CompleteStage(context.Context, proof.RunAuthority, proof.StageProgress) error {
	return context.Canceled
}

func TestWriterPriorInterruptedWithdrawal(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := measuredWriter(t)
	due := []string{"android-jvm-test"}
	s.placement.coverage = map[string][]string{"android": due}
	s.placement.finish = true
	if err := s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil); err != nil {
		t.Fatal(err)
	}
	first := s.key.Activation
	nextWriterCandidate(t, s, "second")
	offers := reuseWriterPriors(s, "")
	drive := func() error {
		return s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil)
	}
	service := s.driver.StageService
	s.driver.StageService = interruptedWriterReview{service}
	if err := drive(); !errors.Is(err, context.Canceled) || offers.Load() != 1 {
		t.Fatalf("stop after selecting reuse: %v, offers %d", err, offers.Load())
	}
	s.driver.StageService = service
	if err := s.p.st.InvalidateStage(ctx, s.a, first, "withdrawn during interruption"); err != nil {
		t.Fatal(err)
	}
	if err := drive(); err != nil || s.placement.launches.Load() != 2 {
		t.Fatalf("replacement: %v, launches %d", err, s.placement.launches.Load())
	}
}

func TestWriterPriorOverlap(t *testing.T) {
	t.Parallel()
	for _, timing := range []string{"during selection", "before settlement", "after settlement"} {
		t.Run(timing, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			s := measuredWriter(t)
			due := []string{"android-jvm-test"}
			s.placement.coverage = map[string][]string{"android": due}
			drive := func() error {
				return s.driver.RunBinding(ctx, s.a, s.spec, s.binding, *s.pin, "", due, nil)
			}
			a := s.a
			if err := drive(); !errors.Is(err, proof.ErrUnavailable) {
				t.Fatalf("hold A: %v", err)
			}
			s.spec.Round = 0
			nextWriterCandidate(t, s, "B")
			s.placement.finish = true
			if err := drive(); err != nil {
				t.Fatal(err)
			}
			delayedFailure := func() error {
				s.placement.failed = due[0]
				err := s.runs.Resume(ctx, a)
				s.placement.failed = ""
				return err
			}
			s.spec.Round = 0
			nextWriterCandidate(t, s, "C")
			offers := reuseWriterPriors(s, "")
			model := s.runs.Services.Model
			var fired atomic.Bool
			s.runs.Services.Model = proof.RespondFunc(
				func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
					r, err := model.Decide(ctx, j)
					if timing == "during selection" && offers.Load() == 1 && !fired.Swap(true) {
						if failErr := delayedFailure(); failErr != nil {
							return nil, failErr
						}
					}
					return r, err
				},
			)
			if timing == "before settlement" {
				service := s.driver.StageService
				s.driver.StageService = interruptedWriterReview{service}
				err := drive()
				s.driver.StageService = service
				if !errors.Is(err, context.Canceled) || offers.Load() != 1 {
					t.Fatalf("stop after review: %v, offers %d", err, offers.Load())
				}
				if err = delayedFailure(); err != nil {
					t.Fatal(err)
				}
			}
			if err := drive(); err != nil {
				t.Fatal(err)
			}
			want := int64(3)
			if timing == "after settlement" {
				want = 2
				if err := delayedFailure(); err != nil {
					t.Fatal(err)
				}
			}
			failed, err := s.p.InspectDelivery(ctx, a, a.Access.Stage.Activation)
			if err != nil || groupRow(failed, due[0]).Verdicts.Assertion.Outcome != v1.ProofRecord_OUTCOME_FAILED {
				t.Fatalf("expected late failure of A: %v, %+v", err, failed)
			}
			rows, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
			if err != nil || offers.Load() != 1 || s.placement.launches.Load() != want ||
				!groupRow(rows, due[0]).Resolved() {
				t.Fatalf("C: %v, offers %d launches %d want %d", err, offers.Load(), s.placement.launches.Load(), want)
			}
		})
	}
}
