package fleet

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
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
	// Private selectors, never authority. Active adapters reconstruct the
	// request and route from their current installation before every use.
	RequestID, RouteID string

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
	ExpectedSHA256 string
	Draft          []byte
	Selection      *Selection
	Inventory      Inventory
	Peer           Peer
}

// Validator explains offline inspection, returning diagnostics even on a refusal.
type Validator interface {
	Validate(context.Context, Inspection) (Explanation, error)
}

// Explanation contains only display-safe projections. Valid refers to the
// declaration and counterchecks, never permission or live availability.
type Explanation struct {
	SHA256      string
	Valid       bool
	Draft       bool
	Source      fleetv1.FleetSource
	Profiles    []ProfileExplanation
	Diagnostics []Diagnostic
	Peer        Negotiation
}

// ProfileExplanation omits private identities and commands, retaining only safe declaration details.
type ProfileExplanation struct {
	Name     string
	Redacted Profile
	Pins     *fleetv1.FleetPins
	Checks   []Check
	Probes   []ProbeResult
	// Singular cost fields apply only when exactly one instance is recorded.
	Billable  *time.Duration
	HourlyUSD *float64
	ActualUSD *float64
	Billing   []Charge
}

// Charge omits provider and instance identity.
type Charge struct {
	Billable  *time.Duration
	HourlyUSD *float64
	ActualUSD *float64
}

// Offline inspects declarations without creating a request or selecting a worker.
type Offline struct{}

func (in Inspection) resolve(ctx context.Context) (Resolution, error) {
	if (in.Draft == nil) == (in.Selection == nil) {
		return Resolution{}, errors.New("require exactly one draft or pinned source")
	}
	if in.Selection != nil {
		result, err := (LocalResolver{}).Resolve(ctx, *in.Selection)
		if err != nil {
			return Resolution{}, err
		}
		if result.Manifest == nil {
			return Resolution{}, errors.New("missing required fleet declaration")
		}
		return result, nil
	}
	doc, err := (TOMLParser{}).Parse(in.Draft)
	if err != nil {
		return Resolution{}, err
	}
	return Resolution{Manifest: &doc, Declaration: &fleetv1.FleetRevision{Sha256: digest(in.Draft)}}, nil
}

// Validate checks every profile, not just the required one. Absent catalog,
// identity and policy evidence is not permission and is not a syntax error.
func (Offline) Validate(ctx context.Context, in Inspection) (Explanation, error) {
	out := Explanation{Draft: in.Draft != nil, Peer: (ReadOnly{}).Negotiate(in.Peer, Version)}
	resolved, err := in.resolve(ctx)
	if err != nil {
		return out.refuse("source", err.Error())
	}
	out.Source = resolved.Source
	out.SHA256 = resolved.Declaration.Sha256
	if in.ExpectedSHA256 != "" && in.ExpectedSHA256 != out.SHA256 {
		return out.refuse("source", "changed declaration SHA-256 pin")
	}
	for _, name := range slices.Sorted(maps.Keys(resolved.Manifest.Profiles)) {
		profile := resolved.Manifest.Profiles[name]
		detail := profileView(name, profile, resolved)
		if detail.Pins != nil {
			profile.Toolchain.LockSHA256 = detail.Pins.GetLockSha256()
		}
		if err = detail.inspect(profile, in.Inventory); err != nil {
			return out.refuse("private", err.Error())
		}
		probes, probeErr := (Counterchecks{}).Probes(profile)
		if probeErr != nil {
			return out.refuse("control", probeErr.Error())
		}
		for _, probe := range probes {
			result := (Counterchecks{}).RunProbe(Constraints{}, probe)
			detail.Probes = append(detail.Probes, result)
			if !result.Passed {
				return out.refuse("probe", "countercheck failed: "+result.Label+" expected "+result.Expected.Field)
			}
		}
		out.Profiles = append(out.Profiles, detail)
	}
	out.Valid = true
	return out, nil
}

func (out Explanation) refuse(code, summary string) (Explanation, error) {
	out.Diagnostics = append(out.Diagnostics, Diagnostic{Code: code, Summary: summary})
	return out, errors.New(summary)
}

func (view *ProfileExplanation) inspect(profile Profile, inv Inventory) error {
	seen := map[string]bool{}
	for _, route := range profile.Routes {
		candidate, err := routeCandidate(profile, route, inv)
		if err != nil {
			return err
		}
		check := (Constraints{}).Check(candidate)
		view.Checks = append(view.Checks, check)
		if conflict := privateConflict(inv, check); conflict != nil {
			return conflict
		}
		if seen[route.Class] {
			continue
		}
		seen[route.Class] = true
		for _, provider := range inv.Facts.Providers {
			if provider.Class == route.Class {
				view.billing(provider)
			}
		}
	}
	if len(view.Billing) == 1 {
		first := view.Billing[0]
		view.Billable, view.HourlyUSD, view.ActualUSD = first.Billable, first.HourlyUSD, first.ActualUSD
	}
	return nil
}

func routeCandidate(profile Profile, route Route, inv Inventory) (Candidate, error) {
	origin := inv.Facts.Origin

	class, found := single(inv.Classes, func(c Class) bool { return c.Name == route.Class })
	if inv.Classes != nil && !found {
		return Candidate{}, errors.New("missing class in private inventory")
	}
	if found && profile.Locality == LocalityOrigin && !originPossible(class, origin.Host) {
		return Candidate{}, errors.New("unreachable route: origin-only work requires a reachable fixed member")
	}
	if found && origin.Host != "" && !slices.Contains(class.Reach, origin.Host) {
		return Candidate{}, errors.New("unreachable route from specified origin")
	}
	reach, ok := single(
		inv.Routes,
		func(r Reach) bool { return r.Route == route && sameMachine(r.Origin, origin.Machine) },
	)
	if inv.Routes != nil && origin.Machine != nil && !ok {
		return Candidate{}, errors.New("unreachable route: missing or ambiguous private endpoints")
	}
	candidate := Candidate{
		Profile:     profile,
		Inventory:   inv,
		Origin:      origin.Machine,
		Destination: reach.Destination,
		Route:       route,
	}
	for _, host := range inv.Hosts {
		if sameMachine(host.Machine, reach.Destination) {
			candidate.DeviceIDs = host.DeviceIDs
		}
	}
	return candidate, nil
}

func originPossible(class Class, host string) bool {
	if class.Launcher != "" {
		return false
	}
	if host != "" {
		return slices.Contains(class.Hosts, host)
	}
	return overlap(class.Hosts, class.Reach)
}

func (view *ProfileExplanation) billing(provider Provider) {
	for _, instance := range provider.Instances {
		view.Billing = append(
			view.Billing,
			Charge{Billable: instance.Billable, HourlyUSD: instance.HourlyUSD, ActualUSD: instance.ActualUSD},
		)
	}
}

func privateConflict(inv Inventory, check Check) error {
	known := inv.Known
	supplied := map[string]bool{
		"capabilities.platform": known.Platforms != nil,
		"capabilities.tools":    known.Tools != nil,
		"capabilities.gpu":      known.GPUs != nil,
		"capabilities.icd":      known.ICDs != nil,
		"capabilities.fork":     known.Forks != nil,
		"toolchain.entry":       known.Entries != nil,
	}
	for _, finding := range check.Findings {
		switch finding.Code {
		case "unknown":
			if supplied[finding.Field] {
				return errors.New(finding.Field + ": " + finding.Summary)
			}
		case "return", "dump", "path", "size":
			if inv.OutputCap.Return != "" || inv.Policy != nil {
				return errors.New(finding.Field + ": " + finding.Summary)
			}
		}
	}
	return nil
}

// Only display a fixed public vocabulary verbatim. Fingerprints retain
// positional equality and distinguish changes even for opaque literal argv.
func display(value string) string {
	switch value {
	case "",
		".",
		"normal",
		"strict",
		"test",
		"check",
		"build",
		"--strict",
		"--all",
		"go",
		"cargo",
		"just",
		"make",
		"nix",
		"run",
		"linux-amd64",
		"linux-arm64",
		"go.sum",
		"flake.lock",
		"Cargo.lock":
		return value
	default:
		return fmt.Sprintf("<redacted:%s>", digest([]byte(value))[:12])
	}
}

func displayed(values []string) []string {
	result := make([]string, len(values))
	for i, value := range values {
		result[i] = display(value)
	}
	return result
}

func profileView(name string, profile Profile, resolved Resolution) ProfileExplanation {
	lock := path.Join(profile.Tree, profile.Toolchain.Lock)
	profile.Argv = displayed(profile.Argv)
	profile.Tree = display(profile.Tree)
	profile.Edits = displayed(profile.Edits)
	profile.Toolchain.Lock = display(profile.Toolchain.Lock)
	profile.Toolchain.Entry = display(profile.Toolchain.Entry)
	profile.Inputs = Inputs{
		Portable:  displayed(profile.Inputs.Portable),
		SiteBound: displayed(profile.Inputs.SiteBound),
	}
	profile.Outputs.Paths = displayed(profile.Outputs.Paths)
	profile.Exclusive.Resources = displayed(profile.Exclusive.Resources)
	caps := &profile.Capabilities
	caps.Platform = display(caps.Platform)
	caps.Tools = displayed(caps.Tools)
	caps.GPU, caps.ICD, caps.Fork = display(caps.GPU), display(caps.ICD), display(caps.Fork)
	profile.Routes = slices.Clone(profile.Routes)
	for i, route := range profile.Routes {
		profile.Routes[i] = Route{Name: display(route.Name), Class: display(route.Class)}
	}
	view := ProfileExplanation{Name: display(name), Redacted: profile}
	if resolved.Code != nil {
		view.Pins = &fleetv1.FleetPins{
			Source:             resolved.Source,
			CodeRevision:       resolved.Code,
			Declaration:        resolved.Declaration,
			DeclarationVersion: Version,
			Profile:            view.Name,
			LockPath:           display(lock),
			LockSha256:         resolved.LockSHA256[lock],
			ToolEntry:          profile.Toolchain.Entry,
		}
		if resolved.Source == installedSource {
			view.Pins.DeclarationRef = InstalledRef
		}
	}
	return view
}
