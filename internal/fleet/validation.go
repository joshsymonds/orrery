package fleet

import (
	"context"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Diagnostic names a restriction and its location, not the offending value.
// Code is a stable cause for counterchecks, Summary is safe to display.
type Diagnostic struct {
	Code    string
	Field   string
	Summary string
}

// Candidate tests one route, not a ranking or a placement decision.
type Candidate struct {
	Profile     Profile
	Inventory   Inventory
	Origin      *fleetv1.FleetMachine
	Destination *fleetv1.FleetMachine
	Route       Route
	DeviceIDs   []string
	Inputs      []string
	Outputs     []Artifact
}

// Artifact describes a proposed output, including where it would be delivered.
type Artifact struct {
	Path     string
	Bytes    int64
	Regular  bool
	Dump     bool
	Delivery Delivery
}

// Check separates hard feasibility from volatile free amounts and explains missing prerequisites.
type Check struct {
	Satisfied bool
	Usable    Dimensions
	Free      Dimensions
	Findings  []Diagnostic
}

// Checker evaluates constraints without placing, reserving or contacting a machine.
type Checker interface {
	Check(Candidate) Check
}

// Probe changes one condition of an otherwise satisfiable synthetic control.
// Rejection for an unrelated reason does not prove the declared restriction.
type Probe struct {
	Label          string
	Control        Candidate
	Counterexample Candidate
	Expected       Diagnostic
}

// ProbeResult compares a specific expected cause with the actual redacted findings.
type ProbeResult struct {
	Label    string
	Expected Diagnostic
	Observed []Diagnostic
	Passed   bool
}

// Prober builds synthetic cases and evaluates them with the ordinary constraint checker.
type Prober interface {
	Probes(Profile) ([]Probe, error)
	RunProbe(Checker, Probe) ProbeResult
}

// Inspection takes exactly one of Draft (untrusted bytes) and Selection.
// Missing private facts may leave a valid inspection with no eligible site.
type Inspection struct {
	Draft     []byte
	Selection *Selection
	Inventory Inventory
	Peer      Peer
}

// Validator explains offline inspection, returning diagnostics even on a refusal.
type Validator interface {
	Validate(context.Context, Inspection) (Explanation, error)
}

// Explanation contains only display-safe projections. Valid refers to the
// declaration and counterchecks, never permission or live availability.
type Explanation struct {
	Valid       bool
	Draft       bool
	Source      fleetv1.FleetSource
	Profiles    []ProfileExplanation
	Diagnostics []Diagnostic
	Peer        Negotiation
}

// ProfileExplanation omits private identities and commands, retaining only safe declaration details.
type ProfileExplanation struct {
	Name      string
	Redacted  Profile
	Pins      *fleetv1.FleetPins
	Checks    []Check
	Probes    []ProbeResult
	Billable  *time.Duration
	HourlyUSD *float64
	ActualUSD *float64
}
