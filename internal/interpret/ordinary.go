package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/kinds"
	"github.com/joshsymonds/orrery/internal/store"
)

// The private ordinary delivery's plan closure and integration verification. Its plan closes on the planner's complete
// turn once the batch that integrates its work passes, with no planner turn to confirm it, and its integrate runs record
// the verification the planner selected with that work in place of starting a verification step.

// turnSucceeded is the state of a planner turn whose return the planner runner stored.
const turnSucceeded = "succeeded"

// closesPlan reports whether the passed batch of run closes the plan the planner already declared complete
// (kinds.ClosesPlan), so its end writes no trigger. Only the ordinary delivery closes a plan so.
func (p pass) closesPlan(run store.NodeRun) bool {
	return p.ordinary && kinds.ClosesPlan(run, p.rows)
}

// completeIntegrated decides the end of an ordinary plan run whose kind ends it and whose walks have settled: built when
// every Requirement is claimed by integrated work (kinds.IntegratedUnbuilt), which the release then proves, and otherwise
// the park that wakes the planner with what is unbuilt. Nothing is recaptured: integration captures nothing.
func (p pass) completeIntegrated(run store.NodeRun, ends []store.NodeEnd) []Action {
	missing := kinds.IntegratedUnbuilt(p.rows)
	if len(missing) == 0 {
		return []Action{{Kind: ActEnd, Ends: ends, Built: true}}
	}
	reason := "epic not built: " + strings.Join(missing, "; ")
	id := store.NodeRunID(p.rows.Epic.ID, run.Path, run.Round, fmt.Sprintf("unbuilt after turn %d", p.highestTurn()))
	trigger := &store.NodeTrigger{ID: triggerPrefix + id, Cause: reason}
	return []Action{{Kind: ActParkEpic, Reason: reason, Trigger: trigger}}
}

// plannerTurns is what recordPlanned reads of a planner turn's step: the store's step row by id.
type plannerTurns interface {
	Step(ctx context.Context, id string) (store.StepRow, error)
}

// recordPlanned records the verification of act's target from the selection the planner returned
// (kinds.SettlePlannedVerification), with each Done gate's always-ness read as its check resolves it and within the
// scope of the target, as recordVerify records a step's choice. The selection is the verification of the latest
// succeeded planner turn that returned one (plannedSelection). No turn with one records the verification as unplanned,
// never the fallback, so the integrate run fails with why and the planner is woken to choose. A step that cannot be read
// returns its error, and the next pass tries again.
func (r *Runner) recordPlanned(
	ctx context.Context, epic store.ChangeRow, act Action, target verifyTarget, at time.Time,
) error {
	source, selection, err := plannedSelection(ctx, r.store, epic.Turns)
	if err != nil {
		return err
	}
	scope := kinds.VerifyScopeOf(act.Run, kinds.Rows{Epic: epic}, target.seq)
	var chosen kinds.Verification
	if source == "" {
		chosen = kinds.UnplannedVerification("planner", "no planner turn returned a verification selection")
	} else {
		chosen = kinds.SettlePlannedVerification(source, selection, doneGatesOf(r.resolveDoneGates(ctx, epic)), scope)
	}
	return r.storeVerification(ctx, epic, act, target, chosen, at)
}

// plannedSelection returns the latest succeeded planner turn of turns whose return carries a verification selection, named
// as `planner turn <seq> (step <id>)`, with that selection. A later turn that returned none, such as one that answered a
// question, leaves the earlier selection standing. It returns no source when no turn returned one.
func plannedSelection(ctx context.Context, steps plannerTurns, turns []store.EpicTurn) (string, string, error) {
	var latest *store.EpicTurn
	for {
		latest = nextTurn(turns, latest)
		if latest == nil {
			return "", "", nil
		}
		row, err := steps.Step(ctx, latest.Step)
		if errors.Is(err, store.ErrNoStep) {
			continue
		}
		if err != nil {
			return "", "", fmt.Errorf("read the step of planner turn %d: %w", latest.Seq, err)
		}
		var ret struct {
			Verification string `json:"verification"`
		}
		if json.Unmarshal([]byte(row.Result), &ret) != nil || strings.TrimSpace(ret.Verification) == "" {
			continue
		}
		return fmt.Sprintf("planner turn %d (step %s)", latest.Seq, latest.Step), ret.Verification, nil
	}
}

// nextTurn returns the succeeded turn of turns with a step that comes before after in seq, the highest such, and nil
// when there is none. A nil after starts from the highest.
func nextTurn(turns []store.EpicTurn, after *store.EpicTurn) *store.EpicTurn {
	var next *store.EpicTurn
	for i := range turns {
		turn := &turns[i]
		if turn.State != turnSucceeded || turn.Step == "" || (after != nil && turn.Seq >= after.Seq) {
			continue
		}
		if next == nil || turn.Seq > next.Seq {
			next = turn
		}
	}
	return next
}
