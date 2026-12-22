package proof

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Stage policy has a version independent of declaration v1.
const (
	StagePolicyPath    = ".orrery/proof-stages.toml"
	StagePolicyVersion = 1
	TaskCandidate      = "task-candidate"
	TaskWitness        = "task-witness"
	TaskBaseline       = "task-baseline"
)

// StagePolicy is reviewed separately from the declaration.
type StagePolicy struct {
	IntegratedComparisons bool           `toml:"integrated_comparisons"`
	Version               uint32         `toml:"version"`
	Bindings              []StageBinding `toml:"bindings"`
}

// StageBinding selects declaration phases at one lifecycle boundary.
// Gate is empty for a lifecycle boundary without a project gate.
type StageBinding struct {
	Checks []BoundCheck `toml:"checks" json:"checks,omitempty"`
	Gate   string       `toml:"gate"`
	Stage  string       `toml:"stage"`
	Scope  Scope        `toml:"scope"`
}

// ParseStagePolicy rejects unknown versions and unmapped keys.
func ParseStagePolicy(data []byte) (StagePolicy, error) {
	var policy StagePolicy
	meta, err := toml.Decode(string(data), &policy)
	if err != nil {
		return StagePolicy{}, fmt.Errorf("parse stage policy: %w", err)
	}
	if policy.Version != StagePolicyVersion {
		return StagePolicy{}, ErrUnsupportedVersion
	}
	if len(meta.Undecoded()) != 0 || len(policy.Bindings) == 0 {
		return StagePolicy{}, ErrInvalid
	}
	for _, key := range meta.Keys() {
		if key.String() != strings.ToLower(key.String()) {
			return StagePolicy{}, ErrInvalid
		}
	}
	if bindingErr := policy.validateBindings(); bindingErr != nil {
		return StagePolicy{}, bindingErr
	}
	return policy, nil
}

func (policy StagePolicy) validateBindings() error {
	seen := map[[2]string]bool{}
	for _, binding := range policy.Bindings {
		key := [2]string{binding.Stage, binding.Gate}
		if seen[key] || !(names{}).add(binding.Stage) || binding.Gate != "" && !(names{}).add(binding.Gate) {
			return ErrInvalid
		}
		seen[key] = true
		if err := binding.validateChecks(); err != nil {
			return err
		}
		phases := names{}
		for _, phase := range binding.Scope.Phases {
			if !phases.add(phase) {
				return ErrInvalid
			}
		}
		if len(binding.Scope.Phases) == 0 {
			return ErrInvalid
		}
	}
	return nil
}

// StagePin is present only on executions prepared with reviewed lifecycle policy.
type StagePin struct {
	Repository  string `json:"repository"`
	Host        string `json:"host"`
	Base        string `json:"base"`
	Declaration string `json:"declaration"`
	GitObject   string `json:"gitObject"`
	SHA256      string `json:"sha256"`
	Original    []byte `json:"original"`
}

// PinStages binds the policy blob to the declaration read from the same execution site.
func PinStages(pin *Pin, object string, data []byte) (*StagePin, error) {
	if pin == nil {
		return nil, fmt.Errorf("%w: stage policy needs a declaration", ErrInvalid)
	}
	return &StagePin{Repository: pin.Repository, Host: pin.Host, Base: pin.Base, Declaration: pin.SHA256,
		GitObject: object, Original: slices.Clone(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}, nil
}

// Policy checks phase coverage against the effective, override-checked declaration.
func (p StagePin) Policy(pin *Pin) (StagePolicy, error) {
	return (*DeclarationCache)(nil).Policy(p, pin)
}

// Policy reuses declaration parsing while rechecking stage identity and phase coverage.
func (c *DeclarationCache) Policy(p StagePin, pin *Pin) (StagePolicy, error) {
	if pin == nil || p.Repository != pin.Repository || p.Base != pin.Base || p.Host != pin.Host ||
		p.Declaration != pin.SHA256 ||
		p.GitObject == "" ||
		p.SHA256 != fmt.Sprintf("%x", sha256.Sum256(p.Original)) {
		return StagePolicy{}, ErrIntegrity
	}
	if err := c.Validate(pin); err != nil {
		return StagePolicy{}, fmt.Errorf("declaration: %w", err)
	}
	policy, err := ParseStagePolicy(p.Original)
	if err != nil {
		return StagePolicy{}, err
	}
	return policy, policy.checkPhases(pin.Effective)
}

func (policy StagePolicy) checkPhases(decl Declaration) error {
	covered := names{}
	for _, binding := range policy.Bindings {
		for _, phase := range binding.Scope.Phases {
			if !slices.ContainsFunc(
				decl.Obligations,
				func(o Obligation) bool { return slices.Contains(o.Scope.Phases, phase) },
			) {
				return fmt.Errorf("%w: unknown phase %q", ErrInvalid, phase)
			}
			covered[phase] = true
			if err := binding.checkPhase(decl, phase); err != nil {
				return err
			}
		}
	}
	for _, ob := range decl.Obligations {
		for _, phase := range ob.Scope.Phases {
			if ob.Scope.Required && !covered[phase] {
				return fmt.Errorf("%w: missing required phase %q", ErrInvalid, phase)
			}
		}
	}
	return nil
}

// BoundCheck is a reviewed assertion by the project that every obligation in
// Phase together implements the named project command at this boundary.
type BoundCheck struct {
	Name  string   `toml:"name"`
	Phase string   `toml:"phase"`
	Argv  []string `toml:"argv"`
	Limit int64    `toml:"limit"`
}

// CompositionChecks identifies a composition phase and the project commands it
// implements, if any. An unmapped check can only match another unmapped
// check. Either way the reporter must also seal the physical measurement.
func (binding StageBinding) CompositionChecks(phase string) ([]BoundCheck, bool) {
	if (binding.Stage != takeMainStage && binding.Stage != integrateStage) || binding.Gate != "" ||
		!binding.Scope.Required || !binding.AllowsCheckObservers(nil) || !slices.Contains(binding.Scope.Phases, phase) {
		return nil, false
	}
	var checks []BoundCheck
	for _, check := range binding.Checks {
		if check.Phase == phase {
			checks = append(checks, check)
		}
	}
	return checks, true
}

func (binding StageBinding) validateChecks() error {
	seen := names{}
	for _, check := range binding.Checks {
		if binding.Stage != takeMainStage && binding.Stage != integrateStage || binding.Gate != "" ||
			!binding.Scope.Required || binding.Scope.AfterRelease || !seen.add(check.Name) ||
			!slices.Contains(binding.Scope.Phases, check.Phase) || len(check.Argv) == 0 ||
			check.Argv[0] == "" || check.Limit <= 0 {
			return fmt.Errorf("%w: invalid composition check %q", ErrInvalid, check.Name)
		}
	}
	return nil
}

func (binding StageBinding) checkPhase(decl Declaration, phase string) error {
	for _, check := range binding.Checks {
		if check.Phase != phase {
			continue
		}
		for _, ob := range decl.Obligations {
			if slices.Contains(ob.Scope.Phases, phase) &&
				(!ob.Scope.Required || ob.Scope.AfterRelease || ob.Scope.Phases[0] != phase) {
				return fmt.Errorf(
					"%w: check %s needs required first phase %s on %s",
					ErrInvalid,
					check.Name,
					phase,
					ob.ID,
				)
			}
		}
	}
	return nil
}

// AllowsCheckObservers rejects a summary that would substitute for a
// mandatory new sample. This grants neither access nor evidence.
func (binding StageBinding) AllowsCheckObservers(obs []Obligation) bool {
	if binding.Scope.Fresh || binding.Scope.Always || binding.Scope.AfterRelease {
		return false
	}
	for _, ob := range obs {
		if !ob.Scope.Fresh && !ob.Scope.Always {
			continue
		}
		for _, phase := range ob.Scope.Phases {
			if slices.Contains(binding.Scope.Phases, phase) {
				return false
			}
		}
	}
	return true
}

// TaskEvidenceBindings distinguishes a policy that assesses captures at release from
// one that also requires an assessment of the baseline, isolated witness and candidate.
func TaskEvidenceBindings(bindings []StageBinding) (baseline, witness, candidate bool) {
	for _, b := range bindings {
		switch b.Stage {
		case TaskBaseline:
			baseline = true
		case TaskWitness:
			witness = true
		case TaskCandidate:
			candidate = true
		}
	}
	return baseline, witness, candidate
}

// HasTaskEvidence reports whether a missing task assessment must stop the work.
func (policy StagePolicy) HasTaskEvidence() bool {
	baseline, witness, candidate := TaskEvidenceBindings(policy.Bindings)
	return baseline || witness || candidate
}

// CanIntegrateClaims permits a project to move only the three judgments of
// the same plain claim reporter. Every gate keeps its own selection. A
// stronger binding or override retains the original task assessments.
func (policy StagePolicy) CanIntegrateClaims(pin *Pin) bool {
	if !policy.IntegratedComparisons || pin == nil || pin.Overrides != nil {
		return false
	}
	var claim string
	covered := make(map[string]bool)
	for _, b := range policy.Bindings {
		switch b.Stage {
		case TaskBaseline, TaskWitness, TaskCandidate:
			id := b.onlyClaim(pin.Effective)
			if id == "" || claim != "" && id != claim {
				return false
			}
			claim = id
		case releaseStage, fulfillmentStage, integrateStage, takeMainStage, "round":
			if !b.requiresClaim() {
				return false
			}
		}
		covered[b.Stage] = true
	}
	for _, stage := range []string{TaskBaseline, TaskWitness, TaskCandidate, releaseStage, fulfillmentStage} {
		if !covered[stage] {
			return false
		}
	}
	return true
}

func (binding StageBinding) requiresClaim() bool {
	return binding.Scope.Required && slices.Contains(binding.Scope.Phases, "claim")
}

func (binding StageBinding) onlyClaim(decl Declaration) string {
	if binding.Gate != "" || !binding.Scope.Required || !binding.AllowsCheckObservers(decl.Obligations) ||
		len(binding.Scope.Phases) != 1 {
		return ""
	}
	var id string
	for _, ob := range decl.Obligations {
		if !slices.Contains(ob.Scope.Phases, binding.Scope.Phases[0]) {
			continue
		}
		if id != "" || !ob.plainClaim(decl.Recipes) {
			return ""
		}
		id = ob.ID
	}
	return id
}

func (ob Obligation) plainClaim(recipes []Recipe) bool {
	if !ob.Scope.Required || ob.Scope.AfterRelease || !slices.Contains(ob.Scope.Phases, "claim") ||
		len(ob.Witnesses) != 1 || ob.Witnesses[0].Artifact != "" {
		return false
	}
	return slices.ContainsFunc(recipes, func(r Recipe) bool {
		return r.ID == ob.Recipe && len(r.Members) == 1 && len(r.Members[0].Artifacts) == 0 &&
			len(r.Discovery) == 1 && r.Discovery[0].Kind == "claim" && r.Discovery[0].Required
	})
}
