package proof

import "context"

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
