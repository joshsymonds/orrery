package build

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/store"
)

// EscalationStore is the store the build's escalation reads: the epic a step belongs to. *store.Store satisfies it.
type EscalationStore interface {
	Epic(ctx context.Context, id string) (store.EpicRow, error)
}

// WatchEscalation returns the StepsConfig.Escalation of the build's steps, which reads st. A step is offered the
// escalate verdict only while it is the current build step of an open task of its epic, in stage implement, so an
// implementer's step is the only one that may be stopped and handed to its task's orchestrator as a request
// (decideImplement). Any other step, a step with no epic or no task, and a step of an epic that is not stored are
// offered nothing. A step that is offered is told its rulings, the decisions the orchestrator carried out on its
// task's escalations (escalationRulings).
func WatchEscalation(
	st EscalationStore,
) func(ctx context.Context, epic, task, step string) (enginehost.StepEscalation, error) {
	return func(ctx context.Context, epic, label, step string) (enginehost.StepEscalation, error) {
		if epic == "" || label == "" {
			return enginehost.StepEscalation{}, nil
		}
		row, err := st.Epic(ctx, epic)
		if errors.Is(err, store.ErrNoEpic) {
			return enginehost.StepEscalation{}, nil
		}
		if err != nil {
			return enginehost.StepEscalation{}, fmt.Errorf("read epic %s for escalation: %w", epic, err)
		}
		i := slices.IndexFunc(row.Tasks, func(task store.EpicTask) bool { return taskLabel(task.Seq) == label })
		if i < 0 || !offersEscalation(row.Tasks[i], step) {
			return enginehost.StepEscalation{}, nil
		}
		return enginehost.StepEscalation{Offered: true, Rulings: escalationRulings(row, row.Tasks[i])}, nil
	}
}

// offersEscalation reports whether the step with id step is offered the escalate verdict for task: it is the current
// build step of an open task in stage implement.
func offersEscalation(task store.EpicTask, step string) bool {
	return step != "" && task.Status == taskOpen && task.Build.Stage == StageImplement && task.Build.Step == step
}

// escalationRulings returns the rulings the implementer step of task is told: each orchestrator decision carried out on
// an escalated request since the task's current try began, oldest first, one line each with the decision and its
// reason as the epic records it. The decisions are the epic's `T<seq>-request-<n>` decisions whose text marks an
// escalation (escalatedDecision), recorded at or after the try's start (tryStart).
func escalationRulings(epic store.EpicRow, task store.EpicTask) []string {
	prefix := taskLabel(task.Seq) + "-request-"
	began := tryStart(task)
	var rulings []string
	for _, decision := range epic.Decisions {
		if !strings.HasPrefix(decision.ID, prefix) || decision.Time.Before(began) || !escalatedDecision(decision.Text) {
			continue
		}
		rulings = append(rulings, strings.Join(strings.Fields(decision.Text), " "))
	}
	return rulings
}

// tryStart returns when the current try of task began: the time its rung's row was written, which starting the try
// writes (startTry), or the zero time when the row is not stored, as it is not for the first try of a generation,
// which began with the task.
func tryStart(task store.EpicTask) time.Time {
	rung := store.RungOf(task.Build)
	for _, stored := range task.Rungs {
		if stored.Rung == rung {
			return stored.Created
		}
	}
	return time.Time{}
}
