package proof

import (
	"context"
	"crypto/sha256"
	"fmt"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// StageDiscovery resolves inputs for the exact receiving stage.
type StageDiscovery interface {
	DiscoverStage(context.Context, RunAuthority, StageKey, InputRequest) (ResolvedInputs, error)
}

// RecipeMaterializer resolves a reviewed recipe ID at the trusted host.
// A model decision cannot supply executable arguments.
type RecipeMaterializer interface {
	Materialize(context.Context, RunAuthority, StageKey, string, ResolvedInputs) (Recipe, error)
}

// StageDecisions obtains a model ruling with its v1 record.
type StageDecisions interface {
	DecideStage(context.Context, RunAuthority, StageKey, Judgment) (*Record, error)
}

// StageScheduling offers selected members to the run coordinator.
type StageScheduling interface {
	ScheduleStage(context.Context, RunAuthority, StageKey, []MemberSet) ([]RunWork, error)
}

// DiscoverStage returns ErrUnavailable without granting progress.
func (UnavailableStages) DiscoverStage(context.Context, RunAuthority, StageKey, InputRequest) (ResolvedInputs, error) {
	return ResolvedInputs{}, ErrUnavailable
}

// Materialize returns ErrUnavailable without granting progress.
func (UnavailableStages) Materialize(context.Context, RunAuthority, StageKey, string, ResolvedInputs) (Recipe, error) {
	return Recipe{}, ErrUnavailable
}

// DecideStage returns ErrUnavailable without granting progress.
func (UnavailableStages) DecideStage(context.Context, RunAuthority, StageKey, Judgment) (*Record, error) {
	return nil, ErrUnavailable
}

// ScheduleStage returns ErrUnavailable without granting progress.
func (UnavailableStages) ScheduleStage(context.Context, RunAuthority, StageKey, []MemberSet) ([]RunWork, error) {
	return nil, ErrUnavailable
}

// RecipeRequest is supplied by the trusted caller, including the reviewed claim authority.
type RecipeRequest struct {
	Delivery    []DeliveryMember `json:"delivery,omitempty"`
	LocalChange string           `json:"localChange,omitempty"`
	// Older dispatchers reject this field before executing any command.
	Version           uint32                   `json:"version"`
	Pin               Pin                      `json:"pin"`
	DeclarationSHA256 string                   `json:"declarationSha256"`
	Root              string                   `json:"root"`
	Artifacts         string                   `json:"artifacts"`
	Base              string                   `json:"base"`
	Candidate         string                   `json:"candidate"`
	Phase             string                   `json:"phase"`
	Expected          []RecipeExpected         `json:"expected"`
	Claims            []RecipeClaim            `json:"claims"`
	Manifest          *v1.ProofRecord_Manifest `json:"manifest"`
	Recheck           []RecipeExpected         `json:"recheck,omitempty"`
	AttemptID         string                   `json:"attemptId"`
}

// RecipeExpected binds a declared witness to its resolved selectors.
type RecipeExpected struct {
	Obligation string   `json:"obligation"`
	Member     string   `json:"member"`
	Witness    string   `json:"witness"`
	Packages   []string `json:"packages"`
	Tests      []string `json:"tests"`
}

// RecipeClaim carries accepted evidence or an authorized capture.
type RecipeClaim struct {
	Conclusion  string                    `json:"conclusion,omitempty"`
	Task        string                    `json:"task,omitempty"`
	Structured  *ClaimExpectation         `json:"structured,omitempty"`
	Basis       Basis                     `json:"basis,omitempty"`
	Run         string                    `json:"run,omitempty"`
	Agreement   *v1.ProofRecord_Agreement `json:"agreement"`
	Requirement string                    `json:"requirement"`
	Phase       string                    `json:"phase"`
	Argv        []string                  `json:"argv"`
	Artifacts   []string                  `json:"artifacts,omitempty"`
	Evidence    []*v1.ProofRecord_Output  `json:"evidence"`
	Witnesses   []string                  `json:"witnesses"`
}

// MemberReport identifies reports whose common inputs were intact. Each
// covered member independently records a measured positive or negative.
const MemberReport = "reported-members-v1"

// RuntimeCheckSeal is the reviewed reporter's undertaking to recompute the
// full manifest and resolved selectors in the execution checkout before
// starting any member. A discovery carrying this config row can be handed
// directly to that launch. Older reporters keep pre-launch rediscovery.
const (
	RuntimeCheckSeal       = "runtime-input-check/v1"
	RuntimeCheckIdentity   = "required"
	RuntimeCheckProvenance = "verified before execution"
)

// RecipeResult carries discovery or a batch observation.
type RecipeResult struct {
	MemberResults     bool                        `json:"memberResults,omitempty"`
	Version           uint32                      `json:"version"`
	DeclarationSHA256 string                      `json:"declarationSha256"`
	Phase             string                      `json:"phase"`
	Expected          []RecipeExpected            `json:"expected"`
	Manifest          *v1.ProofRecord_Manifest    `json:"manifest"`
	Observation       *v1.ProofRecord_Observation `json:"observation"`
}

// SealRecipe verifies the wire digest before adding the receiving inventory
// checks. An explicit negative selection is a measured result, not a missing
// dependency. Preserve its provenance when other members of the batch run.
func SealRecipe(manifest *v1.ProofRecord_Manifest) error {
	digest, err := ManifestDigest(manifest)
	if err != nil || digest != manifest.Digest {
		return ErrIntegrity
	}
	for _, in := range manifest.SelectionBases {
		if in.GetState() == v1.ProofRecord_OUTCOME_NOT_APPLICABLE && in.Provenance != "" {
			in.State = v1.ProofRecord_OUTCOME_SUCCEEDED
			in.Identity = "not applicable"
			in.Sha256 = fmt.Sprintf("%x", sha256.Sum256([]byte(in.Identity)))
		}
	}
	if manifest.Coverage == nil {
		return ErrInvalid
	}
	manifest.Coverage.Gaps = InputGaps(manifest)
	manifest.Digest, err = ManifestDigest(manifest)
	return err
}
