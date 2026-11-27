package enginehost

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/joshsymonds/orrery/internal/keylines"
	"github.com/joshsymonds/orrery/internal/store"
)

// stepLoopDigitWord matches a word that holds a digit. A failed gate's lines are compared with each such word masked,
// since a run time, a timestamp, a count, a line number, a process id or a temporary name changes between two runs of
// one failure on one commit.
var stepLoopDigitWord = regexp.MustCompile(`\w*\d\w*`)

// stepLoopRepeat is what a failed round's repeat key is a SHA-256 of: the lines its failed checks are compared by and,
// for a writing step, the HEAD of its checkout.
type stepLoopRepeat struct {
	Lines []string `json:"lines"`
	Head  string   `json:"head,omitempty"`
}

// repeatKey returns the repeat key of a failed round with checks, which retry compares with the key of each round sent
// back before it since the last round that passed its checks, and, for a writing step, the HEAD of its checkout, or the
// error that reading it gave. The key is a SHA-256 over the round's repeat lines (see repeatLines) and that HEAD, so a
// writing step that made a new commit since an earlier round has a new key whatever its checks say. A read-only step's HEAD is not read: its checkout check fails
// when HEAD moves. The key is empty only when it cannot be encoded, and an empty key repeats nothing.
func (r *stepRun) repeatKey(ctx context.Context, checks []store.StepCheck) (key, head string) {
	repeat := stepLoopRepeat{Lines: r.repeatLines(checks)}
	if r.writing {
		resolved, err := stepGitResolve(ctx, r.host, r.dir, "HEAD")
		head = resolved
		if err != nil {
			head = "unreadable: " + err.Error()
		}
		repeat.Head = head
	}
	raw, err := json.Marshal(repeat)
	if err != nil {
		r.logger.ErrorContext(ctx, "encode repeat key of step", "step", r.id, "err", err)
		return "", head
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), head
}

// repeatLines returns the lines a failed round with checks is compared with the rounds sent back before it by. A round
// whose checkout check failed is compared by that check's line alone: a read-only step must restore its checkout before
// anything else it returns counts, so a checkout moved as it was in an earlier round repeats that round, whatever else
// the round's return changed. Otherwise each failed check gives its line as stepLoopFailures gives it, except a gate
// check, which gives the lines gateLines gives.
func (r *stepRun) repeatLines(checks []store.StepCheck) []string {
	if check, moved := stepLoopCheckoutFailure(checks); moved {
		return stepLoopFailures([]store.StepCheck{check})
	}
	var lines []string
	for _, check := range checks {
		switch {
		case check.OK:
		case check.Name == stepLoopGateName:
			lines = append(lines, r.gateLines(check)...)
		default:
			lines = append(lines, stepLoopFailures([]store.StepCheck{check})...)
		}
	}
	return lines
}

// gateLines returns the lines a failed gate check is compared by. The first is the check's name and its detail after the
// record of its run, whose members a gate may hold differently from run to run (see stepGateRecord). The rest are the
// failure lines of its stdout and stderr tails (keylines.Failure), each read as keylines.Plain reads it, sorted and
// without repeats, so a failure printed in another order, as parallel tests print theirs, is the same failure. A gate's
// gate-remote lines, which say where it ran, and the lines that are not failure lines, such as its progress, are left
// out. Each line is trimmed, with every word that holds a digit replaced by #.
func (r *stepRun) gateLines(check store.StepCheck) []string {
	detail := check.Detail
	if prefix, err := stepGateRecordPrefix(r.gateName, r.gateSource, r.gate); err == nil &&
		strings.HasPrefix(detail, prefix) {
		rest := detail[len(prefix):]
		if i := strings.Index(rest, "; "); i >= 0 {
			detail = rest[i+len("; "):]
		}
	}
	var failures []string
	for _, tail := range []string{check.Stdout, check.Stderr} {
		for line := range strings.SplitSeq(tail, "\n") {
			if keylines.Failure(line) {
				failures = append(failures, stepLoopMasked(keylines.Plain(line)))
			}
		}
	}
	slices.Sort(failures)
	return append([]string{check.Name + ": " + stepLoopMasked(detail)}, slices.Compact(failures)...)
}

// stepLoopMasked returns line trimmed, with every word that holds a digit replaced by #.
func stepLoopMasked(line string) string {
	return stepLoopDigitWord.ReplaceAllString(strings.TrimSpace(line), "#")
}

// sendBackText returns the prompt a failed round is sent back with: its failure lines, each on a line of its own, then,
// when its checkout check failed, what restoring the checkout means, and last what the next return must change for the
// step to go on.
func (r *stepRun) sendBackText(failures []string, moved bool) string {
	var text strings.Builder
	text.WriteString("Your return failed these checks. Return again with a result that passes them:\n- ")
	text.WriteString(strings.Join(failures, "\n- "))
	switch {
	case moved:
		fmt.Fprintf(&text, "\nThis step is read-only, so its checkout must stay as the step started it. "+
			"Restore the checkout to commit %s, with no changed, staged or untracked file that git does not ignore, "+
			"and base your next return on the code as it is at that commit. "+
			"A later return whose checkout check fails as this one or an earlier one sent back did ends the step.",
			r.checkout.head)
	case r.writing:
		text.WriteString("\nA later return that fails the same checks with the same lines as this one or an earlier " +
			"one sent back since your last return that passed its checks, with no new commit since that one, " +
			"ends the step.")
	default:
		text.WriteString("\nA later return that fails the same checks with the same lines as this one or an earlier " +
			"one sent back since your last return that passed its checks ends the step.")
	}
	return text.String()
}

// stepLoopRepeatReason returns the reason a step ends checks_failed when round repeats earlier, a round sent back before
// it: that the checkout check failed with the same line, when it failed, or that the same checks failed with the same
// lines and, for a writing step, that HEAD is still head, then the round's failure lines joined with "; ".
func stepLoopRepeatReason(round, earlier int, moved, writing bool, head string, failures []string) string {
	what := "the same checks failed with the same lines"
	switch {
	case moved:
		what = "the checkout check failed with the same line, so the checkout was not restored"
	case writing:
		what += fmt.Sprintf(" and HEAD is still %s, with no new commit", head)
	}
	return fmt.Sprintf("round %d repeated round %d: %s; %s", round, earlier, what, strings.Join(failures, "; "))
}
