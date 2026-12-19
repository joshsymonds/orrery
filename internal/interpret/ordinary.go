package interpret

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// plannerTurns is what plannedSelection reads of a planner turn's step: the store's step row by id.
type plannerTurns interface {
	Step(ctx context.Context, id string) (store.StepRow, error)
}

// recordPlanned records the verification of act's target from the selection the planner returned
// (plannedVerification), with each Done gate's always-ness read as its check resolves it and within the scope of the
// target, as recordVerify records a step's choice. A store read that fails returns its error, and the next pass tries
// again.
func (r *Runner) recordPlanned(
	ctx context.Context, epic store.ChangeRow, act Action, target verifyTarget, at time.Time,
) error {
	scope := kinds.VerifyScopeOf(act.Run, kinds.Rows{Epic: epic}, target.seq)
	gates := func() []kinds.DoneGate { return doneGatesOf(r.resolveDoneGates(ctx, epic)) }
	chosen, err := plannedVerification(ctx, r.store, epic.Turns, act.Run.Result, gates, scope)
	if err != nil {
		return err
	}
	return r.storeVerification(ctx, epic, act, target, chosen, at)
}

// plannedVerification returns the verification of a target of the integrate run whose result is result, settled from
// the planner's selection (kinds.SettlePlannedVerification) against gates, read only when a selection is, and scope.
// The selection is read from the turn the run's first record read (kinds.PlannedTurn), so every record of one attempt
// runs under one selection, and otherwise from the latest succeeded turn that returned one (plannedSelection). A turn
// that cannot be read, or no turn with a selection, records the verification as unplanned with why, never the
// fallback, so the integrate run fails with it and the planner is woken to choose.
func plannedVerification(
	ctx context.Context, steps plannerTurns, turns []store.EpicTurn, result string, gates func() []kinds.DoneGate,
	scope kinds.VerifyScope,
) (kinds.Verification, error) {
	turn, selection, unplanned, err := plannedSelection(ctx, steps, turns, kinds.PlannedTurn(result))
	switch {
	case err != nil:
		return kinds.Verification{}, err
	case unplanned != "":
		source := "planner"
		switch {
		case turn.Step != "":
			source = kinds.PlannedSource(turn)
		case turn.Seq != 0:
			source = fmt.Sprintf("planner turn %d", turn.Seq)
		}
		return kinds.UnplannedVerification(source, unplanned), nil
	}
	return kinds.SettlePlannedVerification(turn, selection, gates(), scope), nil
}

// plannedSelection returns the planner turn whose selection governs a run, with that selection, or why none can be
// read. pinned is the turn an earlier record of the run read (kinds.PlannedTurn), 0 when none has: that turn governs,
// whatever turns came after it. Otherwise the latest succeeded turn whose return carries a selection governs; a later
// turn whose return selects none, such as one that answered a question, leaves the earlier selection standing. A turn
// whose step is not stored, or whose return does not decode, is why no selection can be read: it may have selected, so
// no older selection stands in for it. A store error other than a missing step is returned.
func plannedSelection(
	ctx context.Context, steps plannerTurns, turns []store.EpicTurn, pinned int64,
) (store.EpicTurn, string, string, error) {
	if pinned != 0 {
		i := slices.IndexFunc(turns, func(turn store.EpicTurn) bool { return turn.Seq == pinned })
		if i < 0 {
			return store.EpicTurn{Seq: pinned}, "", fmt.Sprintf(
				"planner turn %d, whose selection this run's earlier record read, is not stored", pinned), nil
		}
		selection, why, err := turnSelection(ctx, steps, turns[i])
		if err == nil && why == "" && strings.TrimSpace(selection) == "" {
			why = fmt.Sprintf("planner turn %d, whose selection this run's earlier record read, now returns none",
				pinned)
		}
		return turns[i], selection, why, err
	}
	for latest := nextTurn(turns, nil); latest != nil; latest = nextTurn(turns, latest) {
		selection, why, err := turnSelection(ctx, steps, *latest)
		if err != nil || why != "" || strings.TrimSpace(selection) != "" {
			return *latest, selection, why, err
		}
	}
	return store.EpicTurn{}, "", "no planner turn returned a verification selection", nil
}

// turnSelection returns the selection turn's return carries, "" when it carries none, or why its return cannot be read:
// its step is not stored, or its return does not decode. A store error other than a missing step is returned.
func turnSelection(ctx context.Context, steps plannerTurns, turn store.EpicTurn) (string, string, error) {
	row, err := steps.Step(ctx, turn.Step)
	if errors.Is(err, store.ErrNoStep) {
		return "", fmt.Sprintf("the step %s of planner turn %d is not stored", turn.Step, turn.Seq), nil
	}
	if err != nil {
		return "", "", fmt.Errorf("read the step of planner turn %d: %w", turn.Seq, err)
	}
	var ret struct {
		Verification string `json:"verification"`
	}
	if err = json.Unmarshal([]byte(row.Result), &ret); err != nil {
		return "", fmt.Sprintf("the return of planner turn %d does not decode: %v", turn.Seq, err), nil
	}
	return ret.Verification, "", nil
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
