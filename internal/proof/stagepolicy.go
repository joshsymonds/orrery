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
)

// StagePolicy is reviewed separately from the declaration.
type StagePolicy struct {
	Version  uint32         `toml:"version"`
	Bindings []StageBinding `toml:"bindings"`
}

// StageBinding selects declaration phases at one lifecycle boundary.
// Gate is empty for a lifecycle boundary without a project gate.
type StageBinding struct {
	Gate  string `toml:"gate"`
	Stage string `toml:"stage"`
	Scope Scope  `toml:"scope"`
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
	if pin == nil || p.Repository != pin.Repository || p.Base != pin.Base || p.Host != pin.Host ||
		p.Declaration != pin.SHA256 ||
		p.GitObject == "" ||
		p.SHA256 != fmt.Sprintf("%x", sha256.Sum256(p.Original)) {
		return StagePolicy{}, ErrIntegrity
	}
	if err := pin.Validate(); err != nil {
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
