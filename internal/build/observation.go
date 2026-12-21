package build

import (
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// Observation identifies the task inputs that must change to distinguish
// episodes. Re-dispatch, process identity and diagnostic text are incidental.
func Observation(task store.ChangeTask, base, problem, waiting string) store.BuildObservation {
	b := task.Build
	if b.Base != "" {
		base = b.Base
	}
	o := store.BuildObservation{
		Task:       task.Seq,
		Generation: task.Generation,
		From:       b,
		Base:       base,
		Problem:    problem,
		Waiting:    waiting,
	}
	if problem != "" {
		o.Position = keyOf(
			[]any{
				base,
				task.Generation,
				task.Version,
				b.Stage,
				b.ProofPos,
				b.Revision,
				b.GatePos,
				b.FindingPos,
				task.Evidence,
				task.AdditionalEvidence,
			},
		)
	}
	return o
}

const waitForRelease = "pause or park release"

// waitingFor names the event that can advance a quiet unit. A view read
// failure never reaches here, so cannot masquerade as a deliberate wait.
func waitingFor(v View, a Action) string {
	switch {
	case a.Kind == ActBackoff:
		return "backoff " + a.Wait.String()
	case unitStopped(v):
		return waitForRelease
	case v.Task.Build.Held != "":
		return fmt.Sprintf("hold %s %s Q%d", v.Task.Build.Held, v.Task.Build.After, v.Task.Build.Question)
	case v.proofWaiting:
		return "outstanding proof handed to planner"
	case approachAwaited(v):
		return "planner approach"
	default:
		return waitingOnUnit(v)
	}
}

func waitingOnUnit(v View) string {
	for _, slot := range v.baselines {
		if slot.proofWaiting || slot.ordinaryCheck != nil && slot.ordinaryCheck.State != store.NodeEnded {
			return waitingFor(slot, Action{Kind: ActNone})
		}
	}
	switch {
	case v.Step != nil && v.Step.End == "":
		return "step " + v.Step.ID
	case v.Run != nil && v.Run.Ended.IsZero():
		return "evidence " + v.Run.ID
	case v.Repro != nil && v.Repro.Ended.IsZero():
		return "check " + v.Repro.ID
	case v.ordinaryCheck != nil && v.ordinaryCheck.State != store.NodeEnded:
		return "check " + v.ordinaryCheck.ID
	case len(v.ReproJudges) > 0 && v.ReproJudges[len(v.ReproJudges)-1].End == "":
		return "judge " + v.ReproJudges[len(v.ReproJudges)-1].ID
	}
	return ""
}
