package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/store"
)

// ErrDelegate reports a step start refused because a Change's engineer, or a step it delegated to, made it outside the
// engineer's assignment.
var ErrDelegate = errors.New("delegated step start is refused")

// stepLoopDelegatesName is the check an engineer's done return fails while a step it delegated to still runs.
const stepLoopDelegatesName = "delegates"

// engineerAssignment reports whether a step of role is a Change's engineer: the writing step the build started for epic.
// Only an in-process start sets a role, so a step a session started is never one.
func engineerAssignment(role string, readOnly bool, epic string) bool {
	return role == guidanceRoleImplementer && !readOnly && epic != ""
}

// scopeDelegate returns start labeled with the epic and task of the engineer its caller works for, and that engineer's
// id. The caller works for an engineer when it is one, or when the callers its row leads back through reach one. Any
// other start is returned as it is, with no id. A start that names another epic or task is refused, as is one whose
// engineer has ended. The labels put the step under the Change's pause, budget and host.
func (s *Steps) scopeDelegate(ctx context.Context, start StepStart) (StepStart, string, error) {
	if start.Caller == (store.EpicCaller{}) {
		return start, "", nil
	}
	id, found, err := s.store.CallerSession(ctx, start.Caller)
	if err != nil {
		return StepStart{}, "", fmt.Errorf("resolve caller of step: %w", err)
	}
	if !found {
		name := start.Caller.Session
		if name == "" {
			name = fmt.Sprintf("server %q pane %s", start.Caller.Server, start.Caller.Pane)
		}
		return StepStart{}, "", fmt.Errorf("%w: %s", ErrNoCaller, name)
	}
	for id != "" {
		row, readErr := s.store.Step(ctx, id)
		if errors.Is(readErr, store.ErrNoStep) {
			break
		}
		if readErr != nil {
			return StepStart{}, "", fmt.Errorf("read caller %s of step: %w", id, readErr)
		}
		if !engineerAssignment(row.Role, row.ReadOnly, row.Epic) {
			id = row.Caller
			continue
		}
		switch {
		case row.End != "":
			return StepStart{}, "", fmt.Errorf("%w: engineer %s has ended", ErrDelegate, row.ID)
		case start.Epic != "" && start.Epic != row.Epic, start.Task != "" && start.Task != row.Task:
			return StepStart{}, "", fmt.Errorf(
				"%w: engineer %s works on task %s of change %s, not task %q of change %q; omit epic and task to use its own",
				ErrDelegate, row.ID, row.Task, row.Epic, start.Task, start.Epic)
		}
		start.Epic, start.Task, start.Unjudged = row.Epic, row.Task, true
		return start, row.ID, nil
	}
	return start, "", nil
}

// checkDelegated stops the step id when engineer, which it was started for, ended while it started. An engineer's end
// is stored before its delegates are read, and id's row is stored before this read, so one of the two finds the other.
func (s *Steps) checkDelegated(ctx context.Context, engineer, id string) error {
	if engineer == "" {
		return nil
	}
	ctx = context.WithoutCancel(ctx)
	row, err := s.store.Step(ctx, engineer)
	if err != nil {
		return errors.Join(fmt.Errorf("read engineer %s of step %s: %w", engineer, id, err),
			s.stopStep(ctx, id, "its engineer could not be read"))
	}
	if row.End == "" {
		return nil
	}
	return errors.Join(fmt.Errorf("%w: engineer %s has ended", ErrDelegate, engineer),
		s.stopStep(ctx, id, delegateStopReason(engineer, row.Reason)))
}

// endDelegatesOf returns what the end of the step id calls to stop the steps it delegated to, or nil when the step is no
// engineer.
func (s *Steps) endDelegatesOf(
	role string, readOnly bool, epic, task, id string,
) func(ctx context.Context, reason string) {
	if !engineerAssignment(role, readOnly, epic) {
		return nil
	}
	return func(ctx context.Context, reason string) {
		direct, nested, err := runningDelegates(ctx, s.store, epic, task, id)
		if err != nil {
			s.logger.ErrorContext(ctx, "read delegates of ended step", "step", id, "err", err)
			return
		}
		for _, delegate := range append(direct, nested...) {
			if err = s.stopStep(ctx, delegate, delegateStopReason(id, reason)); err != nil {
				s.logger.ErrorContext(ctx, "stop delegate of ended step", "step", id, "delegate", delegate, "err", err)
			}
		}
	}
}

// delegateStopReason is the reason a delegate of engineer is stopped with, given the reason of the engineer's end. A
// pause keeps its own reason, by which a consumer knows the stop for one.
func delegateStopReason(engineer, reason string) string {
	if reason == store.ChangePauseReason {
		return reason
	}
	return "its engineer " + engineer + " ended"
}

// runningDelegates returns the ids of the running steps that work for the step id: direct those it started, and nested
// those they started in turn. Each carries id's epic and task (see scopeDelegate).
func runningDelegates(ctx context.Context, st StepStore, epic, task, id string) (direct, nested []string, err error) {
	listings, err := st.StepListings(ctx, epic, task)
	if err != nil {
		return nil, nil, fmt.Errorf("list delegates of step %s: %w", id, err)
	}
	started := map[string][]store.StepListing{}
	for _, step := range listings {
		if step.Caller != "" {
			started[step.Caller] = append(started[step.Caller], step)
		}
	}
	callers := []string{id}
	for i := 0; i < len(callers); i++ {
		for _, step := range started[callers[i]] {
			callers = append(callers, step.ID)
			switch {
			case step.End != "":
			case i == 0:
				direct = append(direct, step.ID)
			default:
				nested = append(nested, step.ID)
			}
		}
	}
	return direct, nested, nil
}

// delegatesFailure says why an engineer's done return must wait for the steps it delegated to, or "" when none runs.
func (r *stepRun) delegatesFailure(ctx context.Context) string {
	if r.epic == "" {
		return ""
	}
	direct, nested, err := runningDelegates(ctx, r.store, r.epic, r.task, r.id)
	if err != nil {
		return err.Error()
	}
	var why []string
	if len(direct) > 0 {
		why = append(why, fmt.Sprintf("steps you started are still running: %s. To wait, end the turn with a status other "+
			"than %q: this step stays open and each end arrives here. Or stop them with step_stop",
			strings.Join(direct, ", "), r.doneValue))
	}
	if len(nested) > 0 {
		why = append(why, fmt.Sprintf("steps your delegates started are still running: %s. Their ends do not arrive here. "+
			"Read them with step_status, or stop them with step_stop", strings.Join(nested, ", ")))
	}
	if len(why) == 0 {
		return ""
	}
	return strings.Join(why, ". ") + ". Merge the work you keep, then hand off."
}
