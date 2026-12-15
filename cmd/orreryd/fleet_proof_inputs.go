package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleetproof"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// The exercise installation inputs are private to the controller. They come
// from three independent sources and are consumed by three independent checks.
//
//   - ExerciseSelection is independently approved. It holds only selectors the
//     owner approved: program and alias-key digests, ordered releases, exact
//     workloads and producers, explicit scope, disposable limits, the typed
//     launcher class, permitted placement and deployment provenance. Its seal is
//     computed at approval. Any later change refuses it.
//   - ExerciseQuote and ExercisePreparation are measured outputs. They carry
//     freshness, exact occurrence identity, the original binding and request,
//     the approved occurrence, worktree and input digests, disclosure and build
//     provenance. The driver's scenario choice may only select a workload from
//     the approved selection.
//   - ArrivalHandoff is the driver-authorized, stamped request for its exact
//     original ordinary producer and deployment. It carries both request
//     identities and the occurrence. It has no timestamp override.
//
// Every check fails closed. A missing source, a stale fact or a mismatch refuses
// before any effect. Nothing here launches, schedules or changes ordinary work.

var errExerciseRefused = errors.New("exercise input refused")

// LauncherClass names the one private launcher class an exercise may use.
type LauncherClass string

// LauncherPrivate is the private launcher on the existing gate host.
const LauncherPrivate LauncherClass = "private-launcher"

// WorkloadSelector is one exact registered workload and the producers it may use.
type WorkloadSelector struct {
	WorkloadID string
	Producers  []v1.ProofSource
}

// ExerciseScope bounds the exercise to one explicit identity and its projects.
type ExerciseScope struct {
	ExerciseID string
	ProjectIDs []string
}

// DisposableLimits caps the instances and the hourly price of disposable work.
type DisposableLimits struct {
	MaxInstances int
	MaxHourlyUSD float64
}

// PlacementSelection lists the instance types and regions or zones that may be used.
type PlacementSelection struct {
	InstanceTypes, Regions, Zones []string
}

// DeploymentProvenance identifies the deployment the selection was approved against.
type DeploymentProvenance struct {
	Generation       uint64
	Commit           string
	DescriptorSHA256 string
}

// ExerciseSelection is the independently protected installation selection.
// Fields are exported only for canonical sealing. The seal is unexported, so
// only approveExerciseSelection can produce a valid value.
type ExerciseSelection struct {
	ProgramSHA256, AliasKeySHA256 string
	Releases                      []string
	Workloads                     []WorkloadSelector
	Scope                         ExerciseScope
	Limits                        DisposableLimits
	Launcher                      LauncherClass
	Placement                     PlacementSelection
	Provenance                    DeploymentProvenance

	seal string
}

// ExerciseQuote is a passive quote or preparation reading for one occurrence.
type ExerciseQuote struct {
	Freshness  fleet.Freshness
	Occurrence fleetproof.Occurrence
	// Binding and Request are the original ordinary identities.
	Binding, Request string
	// Approved is the occurrence the owner's selection admitted.
	Approved                    fleetproof.Occurrence
	WorktreeSHA256, InputSHA256 string
	Disclosure, BuildProvenance string
	// Reopened marks a passive reopening rather than a first preparation.
	Reopened bool
}

// ArrivalHandoff is the driver-authorized stamped request for its exact original
// ordinary producer and deployment.
type ArrivalHandoff struct {
	DriverAuthorized  bool
	Freshness         fleet.Freshness
	Occurrence        fleetproof.Occurrence
	OriginalRequestID string
	StampedRequestID  string
	Producer          v1.ProofSource
	Deployment        DeploymentProvenance
}

func exerciseFresh(f fleet.Freshness, now time.Time) bool {
	return f.Authenticated && !f.ObservedAt.IsZero() && !now.Before(f.ObservedAt) && now.Before(f.ValidUntil)
}

// selectionSeal digests every exported field and nothing else. The seal field is
// cleared first, so the digest is independent of the seal itself.
func selectionSeal(sel ExerciseSelection) string {
	sel.seal = ""
	sum := sha256.Sum256([]byte(fmt.Sprintf("%#v", sel)))
	return hex.EncodeToString(sum[:])
}

// checkSelectionShape is the one definition of a complete selection, used at
// approval and again before each use.
func checkSelectionShape(sel ExerciseSelection) error {
	if err := checkSelectionScalars(sel); err != nil {
		return err
	}
	return checkSelectionWorkloads(sel.Workloads)
}

func checkSelectionScalars(sel ExerciseSelection) error {
	switch {
	case sel.ProgramSHA256 == "" || sel.AliasKeySHA256 == "":
		return fmt.Errorf("%w: program or alias digest missing", errExerciseRefused)
	case len(sel.Releases) == 0 || slicesHasEmpty(sel.Releases):
		return fmt.Errorf("%w: ordered releases missing", errExerciseRefused)
	case sel.Scope.ExerciseID == "":
		return fmt.Errorf("%w: exercise scope missing", errExerciseRefused)
	case sel.Limits.MaxInstances <= 0 || !(sel.Limits.MaxHourlyUSD > 0):
		return fmt.Errorf("%w: disposable limits missing", errExerciseRefused)
	case sel.Launcher != LauncherPrivate:
		return fmt.Errorf("%w: launcher class not permitted", errExerciseRefused)
	case len(sel.Placement.InstanceTypes) == 0 || (len(sel.Placement.Regions) == 0 && len(sel.Placement.Zones) == 0):
		return fmt.Errorf("%w: placement missing", errExerciseRefused)
	case sel.Provenance.Generation == 0 || sel.Provenance.Commit == "" || sel.Provenance.DescriptorSHA256 == "":
		return fmt.Errorf("%w: deployment provenance missing", errExerciseRefused)
	}
	return nil
}

func checkSelectionWorkloads(workloads []WorkloadSelector) error {
	if len(workloads) == 0 {
		return fmt.Errorf("%w: workloads missing", errExerciseRefused)
	}
	seen := make(map[string]bool, len(workloads))
	for _, w := range workloads {
		if w.WorkloadID == "" || seen[w.WorkloadID] || len(w.Producers) == 0 {
			return fmt.Errorf("%w: workload selector incomplete", errExerciseRefused)
		}
		seen[w.WorkloadID] = true
	}
	return nil
}

func slicesHasEmpty(values []string) bool {
	for _, v := range values {
		if v == "" {
			return true
		}
	}
	return false
}

// approveExerciseSelection seals a complete selection. A caller that changes
// any field afterwards produces a value the checks refuse.
func approveExerciseSelection(sel ExerciseSelection) (ExerciseSelection, error) {
	if err := checkSelectionShape(sel); err != nil {
		return ExerciseSelection{}, err
	}
	sel.seal = selectionSeal(sel)
	return sel, nil
}

// checkExerciseSelection is the first consumer: the independently approved selection.
func checkExerciseSelection(sel *ExerciseSelection) error {
	if sel == nil || sel.seal == "" {
		return fmt.Errorf("%w: selection missing or unapproved", errExerciseRefused)
	}
	if err := checkSelectionShape(*sel); err != nil {
		return err
	}
	if selectionSeal(*sel) != sel.seal {
		return fmt.Errorf("%w: selection changed after approval", errExerciseRefused)
	}
	return nil
}

func selectedWorkload(sel ExerciseSelection, id string) (WorkloadSelector, bool) {
	for _, w := range sel.Workloads {
		if w.WorkloadID == id {
			return w, true
		}
	}
	return WorkloadSelector{}, false
}

// checkExerciseQuote is the second consumer: exact occurrence binding of a
// passive quote or preparation against the approved selection.
func checkExerciseQuote(sel *ExerciseSelection, quote *ExerciseQuote, now time.Time) error {
	if err := checkExerciseSelection(sel); err != nil {
		return err
	}
	if quote == nil {
		return fmt.Errorf("%w: quote missing", errExerciseRefused)
	}
	if !exerciseFresh(quote.Freshness, now) {
		return fmt.Errorf("%w: quote not fresh", errExerciseRefused)
	}
	if quote.Occurrence != quote.Approved {
		return fmt.Errorf("%w: occurrence differs from approved occurrence", errExerciseRefused)
	}
	if quote.Occurrence.ExerciseID != sel.Scope.ExerciseID || quote.Occurrence.RequestID == "" {
		return fmt.Errorf("%w: occurrence outside exercise scope", errExerciseRefused)
	}
	if _, ok := selectedWorkload(*sel, quote.Occurrence.WorkloadID); !ok {
		return fmt.Errorf("%w: scenario choice not in approved selection", errExerciseRefused)
	}
	if quote.Binding == "" || quote.Request == "" || quote.WorktreeSHA256 == "" || quote.InputSHA256 == "" ||
		quote.Disclosure == "" || quote.BuildProvenance == "" {
		return fmt.Errorf("%w: quote provenance incomplete", errExerciseRefused)
	}
	return nil
}

// checkExerciseArrival is the third consumer: the narrow handoff of a
// driver-authorized stamped request to its exact original producer and deployment.
func checkExerciseArrival(sel *ExerciseSelection, quote *ExerciseQuote, arrival *ArrivalHandoff, now time.Time) error {
	if err := checkExerciseSelection(sel); err != nil {
		return err
	}
	if quote == nil {
		return fmt.Errorf("%w: quote missing", errExerciseRefused)
	}
	if arrival == nil {
		return fmt.Errorf("%w: arrival missing", errExerciseRefused)
	}
	if !arrival.DriverAuthorized || !exerciseFresh(arrival.Freshness, now) {
		return fmt.Errorf("%w: arrival not driver-authorized or fresh", errExerciseRefused)
	}
	if arrival.Occurrence != quote.Occurrence || arrival.OriginalRequestID != quote.Request {
		return fmt.Errorf("%w: arrival differs from prepared occurrence", errExerciseRefused)
	}
	if arrival.StampedRequestID == "" || arrival.StampedRequestID == arrival.OriginalRequestID {
		return fmt.Errorf("%w: stamped request identity missing", errExerciseRefused)
	}
	w, ok := selectedWorkload(*sel, arrival.Occurrence.WorkloadID)
	if !ok || !producerSelected(w, arrival.Producer) {
		return fmt.Errorf("%w: producer not selected for workload", errExerciseRefused)
	}
	if arrival.Deployment != sel.Provenance {
		return fmt.Errorf("%w: deployment differs from approved provenance", errExerciseRefused)
	}
	return nil
}

func producerSelected(w WorkloadSelector, source v1.ProofSource) bool {
	for _, p := range w.Producers {
		if p == source {
			return true
		}
	}
	return false
}

// performExercise runs all three consumers before the single effect. Any
// refusal returns without calling effect.
func performExercise(
	now time.Time,
	sel *ExerciseSelection,
	quote *ExerciseQuote,
	arrival *ArrivalHandoff,
	effect func() error,
) error {
	if err := checkExerciseQuote(sel, quote, now); err != nil {
		return err
	}
	if err := checkExerciseArrival(sel, quote, arrival, now); err != nil {
		return err
	}
	return effect()
}
