package enginehost

import (
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/releasestep"
	"github.com/joshsymonds/orrery/internal/store"
)

// releaseStepArgv reports whether argv is the argv that carries out a release step (releasestep.Argv): the orrery
// binary of the host the step runs on, then `release-step`. A gate with that argv is a release step's check.
func releaseStepArgv(argv []string) bool {
	return len(argv) >= 2 && argv[0] == hostexec.Orrery && argv[1] == releasestep.Command
}

// ProcessRunKind returns the kind a gate that requests kind and runs argv is recorded as in the process runs: a release
// step for a release step's argv, and otherwise kind. It is the kind of the run a gate's normal run time is read from.
func ProcessRunKind(kind grants.Kind, argv []string) string {
	if releaseStepArgv(argv) {
		return store.ProcessRunReleaseStep
	}
	return string(kind)
}

// storeReleaseStep returns the stored form of a contract's release step: its text, target and undo, and its kind with
// the kind's parameters.
func storeReleaseStep(step *v1.EpicReleaseStep) store.EpicReleaseStep {
	params := step.GetParams()
	return store.EpicReleaseStep{
		Step: step.GetStep(), Target: step.GetTarget(), Undo: step.GetUndo(), Kind: step.GetKind(),
		Params: releasestep.Params{
			Branch: params.GetBranch(), Prefix: params.GetPrefix(), Run: params.GetRun(), Check: params.GetCheck(),
			On: params.GetOn(), Limit: params.GetLimit(),
		},
	}
}

// releaseStepMessage returns the contract form of a stored release step. A step that sets no parameter, which every step
// with no kind is, carries no params message.
func releaseStepMessage(step store.EpicReleaseStep) *v1.EpicReleaseStep {
	message := &v1.EpicReleaseStep{Step: step.Step, Target: step.Target, Undo: step.Undo, Kind: step.Kind}
	params := step.Params
	if params.Branch != "" || params.Prefix != "" || len(params.Run) > 0 || len(params.Check) > 0 || params.On != "" ||
		params.Limit != 0 {
		message.Params = &v1.EpicReleaseParams{
			Branch: params.Branch, Prefix: params.Prefix, Run: params.Run, Check: params.Check, On: params.On,
			Limit: params.Limit,
		}
	}
	return message
}
