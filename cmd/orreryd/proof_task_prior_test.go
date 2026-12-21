package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"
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
	s.spec.InputDigest, s.spec.ResolutionDigest = s.spec.Candidate, s.spec.Candidate
	s.a.Access.Stage = proof.StageKey{}
	key, err := s.p.st.PrepareStage(ctx, s.a, s.spec, s.binding)
	if err != nil {
		t.Fatal(err)
	}
	s.key, s.a.Access.Stage = key, key
}

func TestWriterCandidatePriors(t *testing.T) {
	ctx := t.Context()
	s := newGroupStage(t)
	s.placement.peer = true
	w := writerMeasurements{s.placement}
	s.driver.StageService = w
	s.runs.Services.Resolver = w
	app := s.runs.Services.Application.(enginehost.ProofApplicability)
	app.Resolver = w
	s.runs.Services.Application = app
	due := groupObligations()
	assertOneGroupLaunch(t, s, "writer", due)
	first, err := s.p.InspectDelivery(ctx, s.a, s.key.Activation)
	if err != nil {
		t.Fatal(err)
	}
	var offers atomic.Int64
	s.runs.Services.Model = proof.RespondFunc(func(ctx context.Context, j proof.Judgment) (*proof.Record, error) {
		r, err := s.placement.Decide(ctx, j)
		if choices := r.GetDecision().GetSelection().GetDispositions(); len(choices) == 1 {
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
	s.placement.changedTree = true
	for i, content := range []string{"revision two", "revision three"} {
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
