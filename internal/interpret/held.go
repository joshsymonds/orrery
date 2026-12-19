package interpret

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/store"
)

// stoppedShortOpening opens the sentence of a held question that names its stopped-short predecessors, and
// predecessorsOpening the list of every predecessor that follows it (heldQuestionText).
const (
	stoppedShortOpening = "Stopped short: "
	predecessorsOpening = " Its predecessors now: "
)

// defaultHeldRetry is the wait before a held epic whose fetch or start failed is tried again, when Config.HeldRetry is
// zero.
const defaultHeldRetry = time.Minute

// passHeld starts each held epic that starts, from origin's default branch on the host the epic lives on. A held epic starts
// when its newest held question was answered start, or when every predecessor it has left has shipped
// (store.ShippedPhase), which holds too when its every starts-after edge was removed while it held. Its
// start is its drive (startHeld): the pass does not wait for the fetch, so a fetch that hangs holds no other epic's pass,
// and the epic is passed by a later pass, once its drive has started it and woken it. A held epic that does not start
// tells its steering conversation about its predecessors when what it would say has changed (tellHeld). It runs first
// in every pass, so a held epic's drive starts on the pass that sees its last predecessor ship. A held epic whose fetch,
// start, ask or overtake fails is logged, stays held, and is tried again after the held retry: until that retry fires, no
// pass fetches, starts, asks or overtakes for it (armReadRetry). A start that fails again the same way, with nothing changed,
// is told to the epic's steering conversation once (heldStartFailed).
func (r *Runner) passHeld(ctx context.Context) {
	held, err := r.store.HeldEpics(ctx)
	if err != nil {
		r.logger.ErrorContext(ctx, "list held epics", "err", err)
		return
	}
	for _, epic := range held {
		if epic.Paused || r.retryPending(epic.ID) {
			continue
		}
		if !startsHeld(epic) {
			r.tellHeld(ctx, epic)
			continue
		}
		r.startHeld(ctx, epic)
	}
}

// startHeld starts held epic as its drive (startDrive) under the call 'held start': the drive fetches origin's default branch
// of the epic's repository on the epic's host, and starts the epic from the commit it returns (startHeldEpic), then wakes the
// epic, which a later pass passes. A start that fails is handled as heldStartFailed handles it, and its retry is armed
// (armReadRetry), so the held pass tries the epic again once the retry fires. A drive that cannot start is logged and retried
// the same way. An epic whose drive is under way is left to it.
func (r *Runner) startHeld(ctx context.Context, epic store.HeldEpic) {
	_, err := r.startDrive(ctx, drive{
		epic: epic.ID, host: epic.Host, call: "held start", wakeDone: true,
		work: func(ctx context.Context) ([]byte, error) {
			if err := r.startHeldEpic(ctx, epic); err != nil {
				if errors.Is(err, store.ErrHoldChanged) || errors.Is(err, store.ErrNotHeld) {
					r.clearHeldFailure(epic.ID)
					return nil, nil
				}
				r.heldStartFailed(ctx, epic, err)
				r.armReadRetry(epic.ID)
				return nil, err
			}
			r.clearHeldFailure(epic.ID)
			return nil, nil
		},
	})
	if err != nil {
		r.logger.ErrorContext(ctx, "start held epic", "epic", epic.ID, "err", err)
		r.armReadRetry(epic.ID)
	}
}

// startsHeld reports whether a held epic starts on this pass: its newest held question was answered start, or every
// predecessor's epic is in a shipped phase (store.ShippedPhase). The predecessors are read live from the design's
// starts-after edges, so an epic whose edges were removed (store.Store.RemoveDesignEdge) waits only on those left, and
// one with none left starts, since no contract holds it. A predecessor that is still a draft has no epic, so the epic
// waits on it as on any predecessor that has not shipped.
func startsHeld(epic store.HeldEpic) bool {
	if epic.Plan == 0 && epic.Question.Choice == store.ChoiceStart {
		return true
	}
	for _, predecessor := range epic.Predecessors {
		if !store.ShippedPhase(predecessor.EpicPhase) {
			return false
		}
	}
	return true
}

// tellHeld tells the steering conversation of a held epic that does not start what its predecessors are now, when what
// its stopped-short predecessors are has changed since its newest held question. While some predecessor has stopped
// short of shipping (store.PredecessorStoppedShort), as one still a draft has, the epic is asked a held question whose
// text names every predecessor, its contract state, its epic phase or that it has none, and when each was entered
// (heldQuestionText).
// Whether to ask is decided on the stopped-short predecessors alone (stoppedShortNow): the epic is asked when it has
// no held question, when that question was overtaken, or when the stopped-short sentence the question carries
// (stoppedShortOf) is not exactly the one it would carry now. So a pass that reads the same state again asks nothing,
// a predecessor under way moving between live phases asks nothing, and a predecessor that stops short anew, even in a
// phase it was in before, is asked about. The ask names the question it was decided on, so an answer written since,
// such as a start, is never replaced (store.ErrHeldQuestionMoved): no retry is armed, and the next pass reads it. The
// store overtakes an open held question as the new one opens. While no predecessor has stopped short, an open held
// question is overtaken, since what it said no longer holds, and nothing is asked. A failed write is logged and tried
// again after the held retry.
func (r *Runner) tellHeld(ctx context.Context, epic store.HeldEpic) {
	if epic.Plan != 0 {
		r.tellDeliveryHold(ctx, epic)
		return
	}
	if !slices.ContainsFunc(epic.Predecessors, store.PredecessorStoppedShort) {
		if epic.Question.State != store.QuestionOpen {
			return
		}
		why := "no predecessor has stopped short of shipping now: " + predecessorsNow(epic.Predecessors)
		if err := r.store.OvertakeHeldQuestion(ctx, epic.ID, why, r.now()); err != nil {
			r.logger.ErrorContext(ctx, "overtake held question", "epic", epic.ID, "err", err)
			r.armReadRetry(epic.ID)
		}
		return
	}
	stopped := stoppedShortNow(epic.Predecessors)
	if epic.Question.State != store.QuestionOvertaken && stoppedShortOf(epic.Question.Text) == stopped {
		return
	}
	read := store.HeldQuestion{Seq: epic.Question.Seq, State: epic.Question.State}
	err := r.store.AskHeldEpic(ctx, epic.ID, read, heldQuestionText(epic, stopped), r.now())
	switch {
	case errors.Is(err, store.ErrHeldQuestionMoved):
		r.logger.InfoContext(ctx, "held question moved before the ask; the next pass reads it", "epic", epic.ID)
	case err != nil:
		r.logger.ErrorContext(ctx, "ask held epic", "epic", epic.ID, "err", err)
		r.armReadRetry(epic.ID)
	}
}

// heldQuestionText returns the text of the held question of epic: that it is held, stopped, the sentence that names its
// stopped-short predecessors (stoppedShortNow), what each of its predecessors is now, what start and close do, and what
// happens while the question stays open.
func heldQuestionText(epic store.HeldEpic, stopped string) string {
	return fmt.Sprintf(
		"Epic %s is held until every contract it starts after has shipped (released, done or closed shipped), and "+
			"not every one is shipped or under way. %s"+predecessorsOpening+"%s. start starts the epic now from "+
			"origin's default branch as it is then, whatever its predecessors are; close closes it abandoned. While "+
			"this question is open the epic stays held: it starts on its own once every predecessor ships, and a new "+
			"held question replaces this one when a predecessor stops short anew.",
		epic.ID, stopped, predecessorsNow(epic.Predecessors),
	)
}

// stoppedShortOf returns the stopped-short sentence a held question's text carries, from "Stopped short: " up to the
// predecessors list heldQuestionText writes after it, or "" when the text carries none, as a question asked before held
// questions carried it does not.
func stoppedShortOf(text string) string {
	start := strings.Index(text, stoppedShortOpening)
	if start < 0 {
		return ""
	}
	length := strings.Index(text[start:], predecessorsOpening)
	if length < 0 {
		return ""
	}
	return text[start : start+length]
}

// stoppedShortNow returns the sentence a held question names its stopped-short predecessors with: each one's contract,
// its contract state and its epic phase with when each was entered, joined with "; ", in "Stopped short: ...". It is
// the key a held epic is asked again on, so it holds nothing of the predecessors under way.
func stoppedShortNow(predecessors []store.HeldPredecessor) string {
	var stopped []store.HeldPredecessor
	for _, predecessor := range predecessors {
		if store.PredecessorStoppedShort(predecessor) {
			stopped = append(stopped, predecessor)
		}
	}
	return stoppedShortOpening + predecessorsNow(stopped) + "."
}

// predecessorsNow returns what each predecessor is now, joined with "; ": its contract, its contract state and when it
// was entered, and its epic's phase and when it was entered, or that it has no epic. A predecessor that is still a
// draft (store.ContractDraftState) has no contract yet, and reads as a draft with when it was first written.
func predecessorsNow(predecessors []store.HeldPredecessor) string {
	parts := make([]string, 0, len(predecessors))
	for _, predecessor := range predecessors {
		part := fmt.Sprintf("%s has its contract %s since %s", predecessor.Contract, predecessor.ContractState,
			heldTime(predecessor.StateAt))
		if predecessor.ContractState == store.ContractDraftState {
			part = fmt.Sprintf("%s is still a draft, first written %s, with no contract proposed",
				predecessor.Contract, heldTime(predecessor.StateAt))
		}
		if predecessor.EpicPhase == "" {
			part += " and no epic"
		} else {
			part += fmt.Sprintf(" and its epic %s since %s", predecessor.EpicPhase, heldTime(predecessor.PhaseAt))
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "; ")
}

// heldTime returns at as a held question names it: RFC 3339 in UTC.
func heldTime(at time.Time) string {
	return at.UTC().Format(time.RFC3339)
}

// startHeldEpic fetches origin's default branch of the epic's repository on the host the epic lives on, and starts the
// epic from the commit it returns, saying why it starts (heldStartWhy).
func (r *Runner) startHeldEpic(ctx context.Context, epic store.HeldEpic) error {
	host, err := r.hosts.Host(epic.Host)
	if err != nil {
		return fmt.Errorf("host of epic %s: %w", epic.ID, err)
	}
	base, err := r.originHead(ctx, host, epic.Repository)
	if err != nil {
		return fmt.Errorf("origin's default branch of epic %s: %w", epic.ID, err)
	}
	if err = r.store.StartHeldEpic(ctx, epic, base, heldStartWhy(epic), r.now()); err != nil {
		return fmt.Errorf("start held epic %s at %s: %w", epic.ID, base, err)
	}
	r.logger.InfoContext(ctx, "held epic started", "epic", epic.ID, "base", base)
	return nil
}

// tellDeliveryHold points the Director at the Plan when a dependency stops.
// There is no forced-start choice: the Director can change the graph instead.
func (r *Runner) tellDeliveryHold(ctx context.Context, epic store.HeldEpic) {
	var text string
	for _, predecessor := range epic.Predecessors {
		if store.PredecessorStoppedShort(predecessor) {
			text = fmt.Sprintf("Change %s is waiting: %s entered %s at %s without shipping. "+
				"Read plan_get by change for all dependencies and reasons. Recover the work or use plan_decide to recut Plan %d.",
				epic.ID, predecessor.Contract, predecessor.EpicPhase, heldTime(predecessor.PhaseAt), epic.Plan)
			break
		}
	}
	if text == epic.Told {
		return
	}
	if err := r.store.TellDeliveryHold(ctx, epic, text, r.now()); err != nil {
		r.logger.ErrorContext(ctx, "tell director of held change", "change", epic.ID, "err", err)
		r.armReadRetry(epic.ID)
	}
}

// heldStartWhy returns why held epic starts, as its held-start decision says it: the answer start to its held question,
// every contract it starts after having shipped, or, when its every starts-after edge was removed while it held, that
// it had none left.
func heldStartWhy(epic store.HeldEpic) string {
	switch {
	case epic.Plan != 0:
		return fmt.Sprintf("once no unshipped prerequisite remained in Plan %d", epic.Plan)
	case epic.Question.Choice == store.ChoiceStart:
		return fmt.Sprintf("as the answer start to its held question Q%d chose", epic.Question.Seq)
	case len(epic.Predecessors) == 0:
		return "once it had no starts-after edge left"
	default:
		return "once every contract it starts after had shipped"
	}
}

// heldFailure is what a held epic's last failed start was, its normalized error and the epic's held state when it
// failed (heldFailureKey), and whether the epic's steering conversation was told it.
type heldFailure struct {
	key  string
	told bool
}

// heldFailureKey returns what a failed start of epic with err is compared by: err normalized as the no-progress
// backstops normalize a failure (failtext.Normalize), and what the epic's predecessors and held question were, so a
// change of either reads as a different failure.
func heldFailureKey(epic store.HeldEpic, err error) string {
	return fmt.Sprintf(
		"%s\x00%s\x00P%d Q%d %s %s",
		failtext.Normalize(err.Error()),
		predecessorsNow(epic.Predecessors),
		epic.Plan,
		epic.Question.Seq,
		epic.Question.State,
		epic.Question.Choice,
	)
}

// heldStartFailed records that epic, which is ready to start, failed to start with err. When the failure is the same as
// the epic's last one since its last success, by heldFailureKey, so the retry changed nothing, the epic's steering
// conversation is told it, once for that failure: the error, that the engine keeps trying on the held retry, and what
// fixes it. A different failure replaces the last one and is told when it repeats. Nothing is counted: the tell waits
// only for a repeat with nothing changed. A tell that cannot be written is logged and told on the next repeat.
func (r *Runner) heldStartFailed(ctx context.Context, epic store.HeldEpic, err error) {
	key := heldFailureKey(epic, err)
	r.heldMu.Lock()
	last, failed := r.heldFailed[epic.ID]
	if !failed || last.key != key {
		r.heldFailed[epic.ID] = heldFailure{key: key}
		r.heldMu.Unlock()
		return
	}
	if last.told {
		r.heldMu.Unlock()
		return
	}
	r.heldFailed[epic.ID] = heldFailure{key: key, told: true}
	r.heldMu.Unlock()
	if tellErr := r.tellHeldFailure(ctx, epic, err); tellErr != nil {
		r.logger.ErrorContext(ctx, "tell held epic of its failed start", "epic", epic.ID, "err", tellErr)
		r.heldMu.Lock()
		r.heldFailed[epic.ID] = heldFailure{key: key}
		r.heldMu.Unlock()
	}
}

func (r *Runner) tellHeldFailure(ctx context.Context, epic store.HeldEpic, err error) error {
	if epic.Plan != 0 {
		text := fmt.Sprintf("Change %s is ready to start but cannot: %v. Retrying every %s. "+
			"Read plan_get by change, then fix the fetch or recut Plan %d with plan_decide.",
			epic.ID, err, r.heldRetry, epic.Plan)
		if tellErr := r.store.TellDeliveryHold(ctx, epic, text, r.now()); tellErr != nil {
			return fmt.Errorf("tell director of failed start: %w", tellErr)
		}
		return nil
	}
	text := fmt.Sprintf("Epic %s is ready to start but cannot: its start failed the same way again, with nothing "+
		"changed since the last try: %v. The engine tries again every %s. Fix what the error names, such as an origin "+
		"that cannot be reached from the epic's host, its credentials, or a remote that moved, and the next try starts "+
		"the epic; close it with change_close if it should not start.", epic.ID, err, r.heldRetry)
	if tellErr := r.store.TellEpic(
		ctx,
		epic.ID,
		store.Tell{Text: text, Audience: store.TellSteerer},
		r.now(),
	); tellErr != nil {
		return fmt.Errorf("tell steerer of failed start: %w", tellErr)
	}
	return nil
}

// clearHeldFailure forgets the failed start of held epic once it started.
func (r *Runner) clearHeldFailure(epic string) {
	r.heldMu.Lock()
	defer r.heldMu.Unlock()
	delete(r.heldFailed, epic)
}

// armReadRetry arms a retry after a held start, question or release read failed: a timer that wakes the runner for epic once
// the held retry has passed. Epic is marked pending, and an epic already pending arms nothing, so each held epic has at
// most one timer and is tried at most once per held retry. The timer clears the mark before it wakes the runner. The
// wait runs on a timer of its own, so no pass waits on it.
func (r *Runner) armReadRetry(epic string) {
	r.heldMu.Lock()
	defer r.heldMu.Unlock()
	if _, pending := r.heldPending[epic]; pending {
		return
	}
	r.heldPending[epic] = struct{}{}
	r.afterFunc(r.heldRetry, func() {
		r.heldMu.Lock()
		delete(r.heldPending, epic)
		r.heldMu.Unlock()
		r.Wake([]string{epic})
	})
}

// retryPending reports whether held epic has a retry armed by armReadRetry that has not fired yet.
func (r *Runner) retryPending(epic string) bool {
	r.heldMu.Lock()
	defer r.heldMu.Unlock()
	_, pending := r.heldPending[epic]
	return pending
}
