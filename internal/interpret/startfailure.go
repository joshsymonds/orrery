package interpret

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joshsymonds/orrery/internal/failtext"
	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// triageStartRetry is how long after a triage start fails the Runner wakes its epic to try the start again. A failed
// start runs as a host drive that ends failed with no wake of its own, so this wake is what carries the next try.
const triageStartRetry = time.Minute

// startLineHalf is how many bytes of a start's failure line startFailureLine keeps at each end of a line it cuts.
const startLineHalf = failureLineMax / 2

// startFailureLine returns the first line of the failure of a start, as a stall cause names it. A line of up to
// failureLineMax bytes is kept whole. A longer line keeps its first and last startLineHalf bytes around an ellipsis: a
// start's failure says what it refused at its end, after the path it names, so a cut that keeps only the head drops
// the reason: a gatherer's failure cut at 120 bytes before its 'already exists' names the path and not the refusal.
func startFailureLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	if len(line) <= failureLineMax {
		return line
	}
	head := startLineHalf
	for head > 0 && !utf8.RuneStart(line[head]) {
		head--
	}
	tail := len(line) - startLineHalf
	for tail < len(line) && !utf8.RuneStart(line[tail]) {
		tail++
	}
	return line[:head] + "…" + line[tail:]
}

// triageStartKey keys a failed triage start: the epic it is in and the id of its triage step.
type triageStartKey struct {
	epic, step string
}

// triageStartFailure is what the last try of a triage start said. failure is the error normalized as heldFailureKey
// normalizes one, and text is the error as it was returned, whose first line the stall cause names. mark is the epic's
// stall mark when the try failed. repeated is set when the same start failed the same way again with the mark unchanged,
// so nothing in the epic moved between the two failures.
type triageStartFailure struct {
	run, failure, text string
	mark               store.StallMark
	repeated           bool
}

// recordTriageStart records that the try of triage step step, of the node run at run in epic, failed with err. The
// failure is compared with the epic's last failed try of step: the same failure with the epic's stall mark unchanged
// since that try makes this one repeated, and any other reset the record, so a failure that differs, or one after which
// the epic moved, puts nothing before the planner. A retry is armed either way (armTriageRetry). A try a shutdown cut
// short is not a failure and is not recorded.
func (r *Runner) recordTriageStart(ctx context.Context, epic, run, step string, err error) {
	if ctx.Err() != nil {
		return
	}
	mark, markErr := r.store.StallMark(ctx, epic)
	if markErr != nil {
		r.logger.ErrorContext(ctx, "read stall mark of a failed triage start", "epic", epic, "step", step,
			"err", markErr)
	} else {
		failure := failtext.Normalize(err.Error())
		key := triageStartKey{epic: epic, step: step}
		r.startMu.Lock()
		last, failed := r.startFailed[key]
		r.startFailed[key] = triageStartFailure{
			run: run, failure: failure, text: err.Error(), mark: mark,
			repeated: failed && last.failure == failure && last.mark == mark,
		}
		r.startMu.Unlock()
	}
	r.armTriageRetry(epic)
}

// clearTriageStart forgets the failed try of triage step step of epic, once the step started or its triage was refused.
func (r *Runner) clearTriageStart(epic, step string) {
	r.startMu.Lock()
	defer r.startMu.Unlock()
	delete(r.startFailed, triageStartKey{epic: epic, step: step})
}

// armTriageRetry arms the retry of epic's triage start after a try failed: a timer that wakes the Runner for epic once
// triageStartRetry has passed, so the next pass tries the start again or judges the epic as it stands. An epic whose
// retry is armed already arms nothing, so each epic has at most one timer.
func (r *Runner) armTriageRetry(epic string) {
	r.startMu.Lock()
	defer r.startMu.Unlock()
	if _, pending := r.startRetry[epic]; pending {
		return
	}
	r.startRetry[epic] = struct{}{}
	r.afterFunc(triageStartRetry, func() {
		r.startMu.Lock()
		delete(r.startRetry, epic)
		r.startMu.Unlock()
		r.Wake([]string{epic})
	})
}

// repeatedTriageStart reports whether act is a triage start whose last try failed the same way again with the epic's
// stall mark unchanged since, so the walk starts nothing for it and the stall check judges the epic. A start whose
// record is older than the epic's last move is not repeated: the start is tried again. Any other action reports false.
func (r *Runner) repeatedTriageStart(ctx context.Context, epic string, act Action) (bool, error) {
	if act.Kind != ActWork || act.Work != kinds.ActTriage || len(act.Items) == 0 || len(act.IDs) == 0 ||
		act.Items[0] != kinds.TriageStart {
		return false, nil
	}
	key := triageStartKey{epic: epic, step: act.IDs[0]}
	r.startMu.Lock()
	last, failed := r.startFailed[key]
	r.startMu.Unlock()
	if !failed || !last.repeated {
		return false, nil
	}
	mark, err := r.store.StallMark(ctx, epic)
	if err != nil {
		return false, fmt.Errorf("read stall mark of epic %s: %w", epic, err)
	}
	return mark == last.mark, nil
}

// stallText returns the cause of a stall of the epic whose rows are flow and whose stall mark is mark, as stallCause
// gives it, with a no-progress line for each of its triage starts that failed the same way again with mark unchanged
// (startFailureLines).
func (r *Runner) stallText(ctx context.Context, flow store.EpicFlow, mark store.StallMark, why string) (string, error) {
	cause, err := r.stallCause(ctx, flow, why)
	if err != nil {
		return "", err
	}
	for _, line := range r.startFailureLines(flow.Epic.ID, mark) {
		cause += "\n" + line
	}
	return cause, nil
}

// startFailureLines returns the no-progress lines of the stall cause of epic at mark: one for each triage start of epic
// that failed the same way again with mark unchanged. Each names the node run, the triage step and the first line of the
// failure, as waitingLines names a gatherer's failed start. The lines are sorted, so the cause is the same on each read.
func (r *Runner) startFailureLines(epic string, mark store.StallMark) []string {
	r.startMu.Lock()
	defer r.startMu.Unlock()
	var lines []string
	for key, failure := range r.startFailed {
		if key.epic != epic || !failure.repeated || failure.mark != mark {
			continue
		}
		lines = append(
			lines,
			fmt.Sprintf("no progress: the start of triage step %s of node run %s failed the same way "+
				"again, and nothing in the epic has moved since: %s",
				key.step, failure.run, startFailureLine(failure.text)),
		)
	}
	slices.Sort(lines)
	return lines
}
