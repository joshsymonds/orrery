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

// stepLoopExit matches the exit a gate's detail states, which is a structured fact a failed gate is compared by as it
// is: an exit of 1 and one of 137 are two failures.
var stepLoopExit = regexp.MustCompile(`\bexited -?\d+\b`)

// stepLoopRepeat is what a failed round's repeat key is a SHA-256 of: the lines its failed checks are compared by and,
// for a writing step, the tree its checkout's HEAD holds.
type stepLoopRepeat struct {
	Lines []string `json:"lines"`
	Tree  string   `json:"tree,omitempty"`
}

// repeatKey returns the repeat key of a failed round with checks, which retry compares with the key of each round sent
// back before it since the last round that passed its checks, the round's repeat lines (see repeatLines), and, for a
// writing step, the tree its checkout's HEAD holds, or the error that reading it gave. The key is a SHA-256 over those
// lines and that tree, so a writing step that changed a file since an earlier round has a new key whatever its checks
// say, and one whose new commit changes no file (an amend, an empty commit, a revert to the same tree) does not. A
// read-only step's tree is not read: its checkout check fails when HEAD moves. The key is empty only when it cannot be
// encoded, and an empty key repeats nothing.
func (r *stepRun) repeatKey(ctx context.Context, checks []store.StepCheck) (key string, lines []string, tree string) {
	repeat := stepLoopRepeat{Lines: r.repeatLines(checks)}
	if r.writing {
		resolved, err := stepGit(ctx, r.host, r.dir, "rev-parse", "--verify", "--end-of-options", "HEAD^{tree}")
		tree = resolved
		if err != nil {
			tree = "unreadable: " + err.Error()
		}
		repeat.Tree = tree
	}
	raw, err := json.Marshal(repeat)
	if err != nil {
		r.logger.ErrorContext(ctx, "encode repeat key of step", "step", r.id, "err", err)
		return "", repeat.Lines, tree
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), repeat.Lines, tree
}

// repeatLines returns the lines a failed round with checks is compared with the rounds sent back before it by. A round
// whose checkout check failed is compared by that check's line alone: a read-only step must restore its checkout before
// anything else it returns counts, so a checkout moved as it was in an earlier round repeats that round, whatever else
// the round's return changed. Otherwise each failed check gives the lines checkLines gives, except a gate check, which
// gives the lines gateLines gives.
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
			lines = append(lines, checkLines(check)...)
		}
	}
	return lines
}

// checkLines returns the lines a failed check other than a gate or the checkout is compared by: its name and the kind
// of each failure its detail gives, the part of each "; "-separated failure before its first ": ", which names what
// failed (a field, a path, an entry), as the engine wrote it. The rest of a failure is left out: a schema or return
// check's detail quotes the values the model chose, which differ on every try of one failure. A failure with no ": "
// is the engine's sentence alone, which is compared with every word that holds a digit masked. A check whose detail is
// empty gives its name alone.
func checkLines(check store.StepCheck) []string {
	var kinds []string
	for failure := range strings.SplitSeq(check.Detail, "; ") {
		kind, _, found := strings.Cut(failure, ": ")
		if !found {
			kind = stepLoopMasked(failure)
		}
		if kind = strings.TrimSpace(kind); kind != "" {
			kinds = append(kinds, check.Name+": "+kind)
		}
	}
	slices.Sort(kinds)
	kinds = slices.Compact(kinds)
	if len(kinds) == 0 {
		return []string{check.Name}
	}
	return kinds
}

// gateLines returns the lines a failed gate check is compared by. The first is the check's name and its detail after the
// record of its run, whose members a gate may hold differently from run to run (see stepGateRecord). The rest are the
// failure lines of its stdout and stderr tails (keylines.Failure), each read as keylines.Plain reads it, sorted and
// without repeats, so a failure printed in another order, as parallel tests print theirs, is the same failure. A gate's
// gate-remote lines, which say where it ran, and the lines that are not failure lines, such as its progress, are left
// out. Each line is trimmed, with every word that holds a digit replaced by #, except the exit the detail states.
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
	return append([]string{check.Name + ": " + stepLoopMaskedKeepingExit(detail)}, slices.Compact(failures)...)
}

// stepLoopMaskedKeepingExit returns detail masked as stepLoopMasked masks it, with each exit it states kept as it is.
func stepLoopMaskedKeepingExit(detail string) string {
	detail = strings.TrimSpace(detail)
	var out strings.Builder
	last := 0
	for _, match := range stepLoopExit.FindAllStringIndex(detail, -1) {
		out.WriteString(stepLoopDigitWord.ReplaceAllString(detail[last:match[0]], "#"))
		out.WriteString(detail[match[0]:match[1]])
		last = match[1]
	}
	out.WriteString(stepLoopDigitWord.ReplaceAllString(detail[last:], "#"))
	return out.String()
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
			"one sent back since your last return that passed its checks, with no change to a file since that one, " +
			"ends the step.")
	default:
		text.WriteString("\nA later return that fails the same checks with the same lines as this one or an earlier " +
			"one sent back since your last return that passed its checks ends the step.")
	}
	return text.String()
}

// stepLoopRepeatReason returns the reason a step ends checks_failed when round repeats earlier, a round sent back before
// it: that the checkout check failed with the same line, when it failed, or that the same checks failed with the same
// lines and, for a writing step, that its HEAD still holds tree, then the round's failure lines joined with "; ".
func stepLoopRepeatReason(round, earlier int, moved, writing bool, tree string, failures []string) string {
	what := "the same checks failed with the same lines"
	switch {
	case moved:
		what = "the checkout check failed with the same line, so the checkout was not restored"
	case writing:
		what += fmt.Sprintf(" and HEAD still holds tree %s, so no commit changed a file", tree)
	}
	return fmt.Sprintf("round %d repeated round %d: %s; %s", round, earlier, what, strings.Join(failures, "; "))
}
