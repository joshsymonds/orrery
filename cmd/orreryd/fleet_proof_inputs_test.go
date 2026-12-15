package main

import (
	"errors"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

func exerciseSelectionFixture(t *testing.T) ExerciseSelection {
	t.Helper()
	sel, err := approveExerciseSelection(ExerciseSelection{
		ProgramSHA256:  "program-digest",
		AliasKeySHA256: "alias-digest",
		Releases:       []string{"release-a", "release-b"},
		Workloads:      []WorkloadSelector{{WorkloadID: "workload-1", Producers: []v1.ProofSource{v1.ProofSource_PROOF_SOURCE_BILLING}}},
		Scope:          ExerciseScope{ExerciseID: "exercise-1", ProjectIDs: []string{"project-1"}},
		Limits:         DisposableLimits{MaxInstances: 2, MaxHourlyUSD: 1.5},
		Launcher:       LauncherPrivate,
		Placement:      PlacementSelection{InstanceTypes: []string{"type-1"}, Regions: []string{"region-1"}},
		Provenance:     DeploymentProvenance{Generation: 3, Commit: "commit-1", DescriptorSHA256: "descriptor-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return sel
}

func exerciseOccurrenceFixture() fleetproof.Occurrence {
	return fleetproof.Occurrence{ExerciseID: "exercise-1", WorkloadID: "workload-1", RequestID: "request-original"}
}

func exerciseFreshFixture(now time.Time) fleet.Freshness {
	return fleet.Freshness{Authenticated: true, ObservedAt: now, ValidUntil: now.Add(time.Minute)}
}

func exerciseQuoteFixture(now time.Time) *ExerciseQuote {
	occurrence := exerciseOccurrenceFixture()
	return &ExerciseQuote{
		Freshness:       exerciseFreshFixture(now),
		Occurrence:      occurrence,
		Binding:         "binding-original",
		Request:         occurrence.RequestID,
		Approved:        occurrence,
		WorktreeSHA256:  "worktree-digest",
		InputSHA256:     "input-digest",
		Disclosure:      "disclosure-1",
		BuildProvenance: "build-1",
	}
}

func exerciseArrivalFixture(now time.Time, sel ExerciseSelection) *ArrivalHandoff {
	return &ArrivalHandoff{
		DriverAuthorized:  true,
		Freshness:         exerciseFreshFixture(now),
		Occurrence:        exerciseOccurrenceFixture(),
		OriginalRequestID: "request-original",
		StampedRequestID:  "request-stamped",
		Producer:          v1.ProofSource_PROOF_SOURCE_BILLING,
		Deployment:        sel.Provenance,
	}
}

func TestFleetR12_ExerciseInputs(t *testing.T) {
	now := time.Unix(10, 0)
	t.Run("private-selection", func(t *testing.T) {
		sel := exerciseSelectionFixture(t)
		if err := checkExerciseSelection(&sel); err != nil {
			t.Fatalf("approved selection refused: %v", err)
		}
		changed := sel
		changed.Limits.MaxInstances = 9
		if err := checkExerciseSelection(&changed); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("altered selection accepted: %v", err)
		}
		if err := checkExerciseSelection(nil); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("missing selection accepted: %v", err)
		}
		unapproved := ExerciseSelection{ProgramSHA256: "program-digest", AliasKeySHA256: "alias-digest"}
		if err := checkExerciseSelection(&unapproved); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("unsealed selection accepted: %v", err)
		}
		wrongLauncher := sel
		wrongLauncher.Launcher = LauncherClass("other-launcher")
		if _, err := approveExerciseSelection(wrongLauncher); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("unpermitted launcher approved: %v", err)
		}
	})
	t.Run("occurrence-binding", func(t *testing.T) {
		sel := exerciseSelectionFixture(t)
		if err := checkExerciseQuote(&sel, exerciseQuoteFixture(now), now); err != nil {
			t.Fatalf("exact quote refused: %v", err)
		}
		stale := exerciseQuoteFixture(now)
		stale.Freshness.ValidUntil = now
		if err := checkExerciseQuote(&sel, stale, now); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("stale quote accepted: %v", err)
		}
		drifted := exerciseQuoteFixture(now)
		drifted.Approved.RequestID = "request-other"
		if err := checkExerciseQuote(&sel, drifted, now); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("drifted occurrence accepted: %v", err)
		}
		unselected := exerciseQuoteFixture(now)
		unselected.Occurrence.WorkloadID = "workload-other"
		unselected.Approved = unselected.Occurrence
		if err := checkExerciseQuote(&sel, unselected, now); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("unselected scenario choice accepted: %v", err)
		}
	})
	t.Run("arrival-binding", func(t *testing.T) {
		sel := exerciseSelectionFixture(t)
		quote := exerciseQuoteFixture(now)
		if err := checkExerciseArrival(&sel, quote, exerciseArrivalFixture(now, sel), now); err != nil {
			t.Fatalf("exact arrival refused: %v", err)
		}
		unauthorized := exerciseArrivalFixture(now, sel)
		unauthorized.DriverAuthorized = false
		if err := checkExerciseArrival(&sel, quote, unauthorized, now); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("unauthorized arrival accepted: %v", err)
		}
		reidentified := exerciseArrivalFixture(now, sel)
		reidentified.OriginalRequestID = "request-other"
		if err := checkExerciseArrival(&sel, quote, reidentified, now); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("substituted original request accepted: %v", err)
		}
		unstamped := exerciseArrivalFixture(now, sel)
		unstamped.StampedRequestID = unstamped.OriginalRequestID
		if err := checkExerciseArrival(&sel, quote, unstamped, now); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("unstamped arrival accepted: %v", err)
		}
		wrongProducer := exerciseArrivalFixture(now, sel)
		wrongProducer.Producer = v1.ProofSource_PROOF_SOURCE_POLICY
		if err := checkExerciseArrival(&sel, quote, wrongProducer, now); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("unselected producer accepted: %v", err)
		}
		otherDeployment := exerciseArrivalFixture(now, sel)
		otherDeployment.Deployment.Generation++
		if err := checkExerciseArrival(&sel, quote, otherDeployment, now); !errors.Is(err, errExerciseRefused) {
			t.Fatalf("other deployment accepted: %v", err)
		}
	})
	t.Run("missing-source", func(t *testing.T) {
		sel := exerciseSelectionFixture(t)
		quote := exerciseQuoteFixture(now)
		arrival := exerciseArrivalFixture(now, sel)
		cases := map[string]func() error{
			"selection": func() error { return performExercise(now, nil, quote, arrival, nil) },
			"quote":     func() error { return performExercise(now, &sel, nil, arrival, nil) },
			"arrival":   func() error { return performExercise(now, &sel, quote, nil, nil) },
		}
		for name, run := range cases {
			if err := run(); !errors.Is(err, errExerciseRefused) {
				t.Fatalf("%s missing source accepted: %v", name, err)
			}
		}
		effects := 0
		effect := func() error { effects++; return nil }
		if err := performExercise(now, &sel, quote, arrival, effect); err != nil || effects != 1 {
			t.Fatalf("complete inputs: err=%v effects=%d", err, effects)
		}
		if err := performExercise(now, &sel, quote, nil, effect); err == nil || effects != 1 {
			t.Fatalf("refusal ran effect: err=%v effects=%d", err, effects)
		}
	})
}
