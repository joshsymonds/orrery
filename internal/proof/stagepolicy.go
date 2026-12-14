package proof

import (
	"fmt"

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
	for _, b := range policy.Bindings {
		if b.Stage == "" || len(b.Scope.Phases) == 0 {
			return StagePolicy{}, ErrInvalid
		}
	}
	return policy, nil
}
