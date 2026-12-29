package wake

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store"
)

const (
	stepPrefix    = "step:"
	commandPrefix = "command:"
	blocked       = "blocked"
	success       = "success"
	ended         = "ended"
	all           = "all"
	fired         = "fired"
	pending       = "pending"
	impossible    = "impossible"
	uncertain     = "uncertain"
)

// Result describes one selected operation. A step's Goal can signal a
// blocker before the step ends.
type Result struct {
	WholeSecond bool      `json:"wholeSecond,omitempty"`
	Ended       time.Time `json:"endedAt,omitzero"`
	Ref         string    `json:"ref"`
	Phase       string    `json:"phase"`
	Terminal    bool      `json:"terminal"`
	Success     bool      `json:"success"`
	Blocked     bool      `json:"blocked"`
}

// StepResult uses the end recorded after checks. Result may still contain
// an unchecked return, even after a failed end.
func StepResult(row store.StepRow) Result {
	phase := row.LoopStage
	switch {
	case row.LoopLimited:
		phase = store.StepStageLimited
	case row.LoopHeld:
		phase = store.StepStageHeld
	case phase == store.StepStageTurn:
		phase = "running"
	}
	return Result{
		Ended:       row.Ended,
		WholeSecond: row.EndSecondOnly,
		Ref:         stepPrefix + row.ID,
		Phase:       cmp.Or(row.End, phase, "running"),
		Terminal:    row.End != "",
		Success:     row.End == "done",
		Blocked:     row.End == "returned" && row.Status == blocked,
	}
}

// CommandResult uses the consumer's operation ID. An uncertain receipt ends
// the attempt without establishing success or failure of its effects.
func CommandResult(id, phase string) Result {
	result := Result{Ref: commandPrefix + id, Phase: phase}
	switch phase {
	case "passed", "failed", "stopped", "superseded", uncertain:
		result.Terminal = true
		result.Success = phase == "passed"
	}
	return result
}

// Validate checks the predicate. The caller checks ownership and access.
func Validate(r Request) error {
	switch {
	case strings.TrimSpace(r.ID) == "":
		return errors.New("wake id is required")
	case r.Mode != "" && r.Mode != "any" && r.Mode != all:
		return errors.New("mode must be any or all")
	case r.Outcome != "" && r.Outcome != ended && r.Outcome != success && r.Outcome != blocked:
		return errors.New("outcome must be ended, success or blocked")
	case r.DesignID != "" && strings.TrimSpace(r.DesignID) == "":
		return errors.New("designId cannot be blank")
	case len(r.Steps)+len(r.Commands) == 0 && r.At == "" && r.DesignID == "":
		return errors.New("specify steps, commands, at or designId")
	}
	return errors.Join(validateIDs("step", r.Steps), validateIDs("command", r.Commands),
		validateTime("at", r.At), validateTime("reconsiderAt", r.ReconsiderAt))
}

func validateIDs(kind string, ids []string) error {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("empty %s ID", kind)
		}
		if seen[id] {
			return fmt.Errorf("duplicate %s ID %q", kind, id)
		}
		seen[id] = true
	}
	return nil
}

func validateTime(name, value string) error {
	if value != "" {
		if _, err := time.Parse(time.RFC3339, value); err != nil {
			return fmt.Errorf("%s must be RFC3339: %w", name, err)
		}
	}
	return nil
}

// Evaluate takes a validated request and one snapshot per ref, earliest
// result first. Missing results are still open. The Goal handles ReconsiderAt.
func Evaluate(r Request, now time.Time, results []Result, designChanged bool) (status, reason string) {
	status, reason = evaluateResults(r, results)
	if status == fired {
		return status, reason
	}
	if r.DesignID != "" && designChanged {
		return fired, "Design " + r.DesignID + " changed"
	}
	if r.At != "" {
		if at, err := time.Parse(time.RFC3339, r.At); err == nil && !now.Before(at) {
			return fired, "at " + r.At
		}
	}
	if r.At != "" || r.DesignID != "" {
		return pending, ""
	}
	return status, reason
}

type tally struct {
	unresolved, openSteps int
	miss, unknown         Result
	lastStep              string
}

func evaluateResults(r Request, results []Result) (string, string) {
	r.Outcome = cmp.Or(r.Outcome, ended)
	selected := make(map[string]bool, len(r.Steps)+len(r.Commands))
	for _, id := range r.Steps {
		selected[stepPrefix+id] = true
	}
	t := tally{openSteps: len(r.Steps)}
	for _, id := range r.Commands {
		// Only a step can block. No command receipt can change this.
		if r.Outcome == blocked {
			t.miss = Result{Ref: commandPrefix + id, Phase: "cannot block"}
			continue
		}
		selected[commandPrefix+id] = true
	}
	t.unresolved = len(selected)
	for _, result := range results {
		if !selected[result.Ref] {
			continue
		}
		selected[result.Ref] = false
		if reason := t.observe(r, result); reason != "" {
			if result.Terminal && !(r.OrBlocked && result.Blocked) {
				reason = completionReason(r, result, results, selected, reason)
			}
			return fired, reason
		}
	}
	if t.miss.Ref == "" || (r.Mode != all && t.unresolved > 0) || (r.OrBlocked && t.openSteps > 0) {
		return pending, ""
	}
	reason := cmp.Or(r.Mode, "any") + " " + r.Outcome + " impossible, " + t.miss.detail(t.unknown)
	if r.OrBlocked && t.lastStep != "" && t.lastStep != t.miss.Ref {
		reason += ", no blocker through " + t.lastStep
	}
	return impossible, reason
}

// observe returns the reason as soon as a result wins. A miss may still
// leave a different trigger open, including a later blocker.
func (t *tally) observe(r Request, result Result) string {
	if r.OrBlocked && result.Blocked {
		return blocked + " " + result.Ref
	}
	if result.Terminal && strings.HasPrefix(result.Ref, stepPrefix) {
		t.openSteps--
		t.lastStep = result.Ref
	}
	if result.Phase == uncertain {
		t.unknown = result
	}
	matched := result.matches(r.Outcome)
	if !matched && !result.Terminal {
		return ""
	}
	t.unresolved--
	if !matched {
		// The first miss defeats all. The last miss exhausts any.
		if r.Mode != all || t.miss.Ref == "" {
			t.miss = result
		}
		return ""
	}
	if r.Mode != all {
		return r.Outcome + " " + result.detail(t.unknown)
	}
	if t.unresolved == 0 && t.miss.Ref == "" {
		return "all " + r.Outcome + ", last " + result.detail(t.unknown)
	}
	return ""
}

func (result Result) matches(outcome string) bool {
	switch outcome {
	case success:
		return result.Terminal && result.Success
	case blocked:
		return result.Blocked
	default:
		return result.Terminal
	}
}

func (result Result) detail(unknown Result) string {
	detail := result.Ref
	if result.Phase != "" {
		detail += " (" + result.Phase + ")"
	}
	if unknown.Ref != "" && unknown.Ref != result.Ref {
		detail += ", " + unknown.Ref + " uncertain"
	}
	return detail
}

// The slice order breaks ties for stable presentation only. Don't turn a
// missing timestamp, tied millisecond or pre-upgrade second into an ordering.
func completionReason(r Request, winner Result, results []Result, selected map[string]bool, reason string) string {
	for _, other := range results {
		if other.Ref == winner.Ref || !other.matches(r.Outcome) || !other.Terminal {
			continue
		}
		if _, ok := selected[other.Ref]; ok && sameWindow(winner, other) {
			if r.Mode == all {
				return "all " + r.Outcome + " (order unknown), including " + winner.Ref + ", " + other.Ref
			}
			return r.Outcome + " (order unknown), including " + winner.Ref + ", " + other.Ref
		}
	}
	return reason
}

func sameWindow(a, b Result) bool {
	if a.Ended.IsZero() || b.Ended.IsZero() {
		return true
	}
	if a.WholeSecond || b.WholeSecond {
		return a.Ended.Unix() == b.Ended.Unix()
	}
	return a.Ended.UnixMilli() == b.Ended.UnixMilli()
}
