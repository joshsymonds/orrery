package store

import (
	"context"
	"fmt"
	"strings"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ParkHistory is the history of the planner park an epic holds, which the turn that answers the park reads. Seq and
// Park are the seq and reason of the held park. Earlier holds the reason of each earlier park of its chain, in park
// order. Actions holds one line for each planner action taken or refused on the chain, as actionLines gives it. Changes
// holds what moved in the epic since the chain's previous park, as changeLines gives it, and is nil when the park is
// the first of its chain. Streak is how many planner parks came in a row before the held one with no progress since
// (parkStreak). The history decides nothing: the planner reads it. The zero ParkHistory is no planner park held.
type ParkHistory struct {
	Seq     int64
	Park    string
	Earlier []string
	Actions []string
	Changes []string
	Streak  int
}

// ParkHistory returns the history of the planner park epic holds, or the zero ParkHistory when it holds none. A planner
// park stored before 00051_park_bound.sql has no row, so it has no history either. An unknown epic is ErrNoEpic.
func (s *Store) ParkHistory(ctx context.Context, epic string) (ParkHistory, error) {
	queries := sqlcgen.New(s.read)
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return ParkHistory{}, err
	}
	held, found, err := heldPlannerPark(ctx, queries, epic, head)
	if err != nil || !found {
		return ParkHistory{}, err
	}
	return readParkHistory(ctx, queries, epic, head, held)
}

// TaskParkHistory returns the history of the park task seq of epic holds, as ParkHistory gives the epic's planner park:
// the park row the task holds, its chain, the actions on that chain and what changed since its previous park. It returns
// the zero ParkHistory when the task holds no park, or holds one with no row. An unknown epic is ErrNoEpic.
func (s *Store) TaskParkHistory(ctx context.Context, epic string, seq int64) (ParkHistory, error) {
	queries := sqlcgen.New(s.read)
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return ParkHistory{}, err
	}
	held, found, err := heldTaskParkRow(ctx, queries, epic, seq)
	if err != nil || !found {
		return ParkHistory{}, err
	}
	return readParkHistory(ctx, queries, epic, head, held)
}

// readParkHistory returns the history of held, a planner park row of epic whose head row is head, as ParkHistory
// describes it.
func readParkHistory(
	ctx context.Context, queries *sqlcgen.Queries, epic string, head sqlcgen.Epic, held sqlcgen.EpicPark,
) (ParkHistory, error) {
	parks, err := queries.ListEpicChainParks(ctx, sqlcgen.ListEpicChainParksParams{Epic: epic, Chain: held.Chain})
	if err != nil {
		return ParkHistory{}, fmt.Errorf("list parks of chain %d of epic %s: %w", held.Chain, epic, err)
	}
	history := ParkHistory{Seq: held.Seq, Park: held.Reason}
	var previous sqlcgen.EpicPark
	for _, park := range parks {
		if park.Seq < held.Seq {
			history.Earlier = append(history.Earlier, park.Reason)
			previous = park
		}
	}
	actions, err := chainActions(ctx, queries, epic, held.Chain)
	if err != nil {
		return ParkHistory{}, err
	}
	if history.Actions, err = actionLines(actions); err != nil {
		return ParkHistory{}, err
	}
	if previous.Seq != 0 {
		if history.Changes, err = changeLines(ctx, queries, epic, previous, held); err != nil {
			return ParkHistory{}, err
		}
	}
	if history.Streak, err = parkStreak(ctx, queries, epic, head, held.Seq); err != nil {
		return ParkHistory{}, err
	}
	return history, nil
}

// parkStreak returns how many of the epic's planner parks before park held came in a row with no progress since.
// Walking back from the row before held, each row counts until a row the epic has made progress since: a node run ended
// passed or a release step passed after the row was stored, or the epic's stored base is not the one the row recorded.
// Every planner park counts, of whatever class or chain, a release_step park among them. head is the epic's head row.
func parkStreak(
	ctx context.Context, queries *sqlcgen.Queries, epic string, head sqlcgen.Epic, held int64,
) (int, error) {
	passed, err := queries.LatestEpicPass(ctx, epic)
	if err != nil {
		return 0, fmt.Errorf("read the latest pass of epic %s: %w", epic, err)
	}
	parks, err := queries.ListEpicParksBefore(ctx, sqlcgen.ListEpicParksBeforeParams{Epic: epic, Seq: held})
	if err != nil {
		return 0, fmt.Errorf("list the parks of epic %s before park %d: %w", epic, held, err)
	}
	streak := 0
	for _, park := range parks {
		if passed > park.Created || park.StoredBase != head.StoredBase {
			break
		}
		streak++
	}
	return streak, nil
}

// actionLines returns one line per stored action, naming it as actionSummary does, with the planner's reason and its
// outcome: taken, or refused with the refusal. An action of a kind no planner returns now, such as one stored before
// 00130_drop_park_bound.sql, is named by its kind.
func actionLines(actions []sqlcgen.PlannerAction) ([]string, error) {
	lines := make([]string, 0, len(actions))
	for _, row := range actions {
		action, err := plannerActionOf(row)
		if err != nil {
			return nil, err
		}
		outcome := actionTaken
		if row.State == actionRefused {
			outcome = "refused: " + row.Refusal
		}
		lines = append(lines, fmt.Sprintf("%s: %s (%s)", actionSummary(action), action.Reason, outcome))
	}
	return lines, nil
}

// changeLines returns what moved in epic between park previous and park held, as the store records it: the stored base
// and the candidate each park recorded, then the node runs that ended passed after previous was stored, by path, then
// the release steps that passed after it, by position and attempt. A head that did not move is named as unchanged, and
// an empty one as none.
func changeLines(
	ctx context.Context, queries *sqlcgen.Queries, epic string, previous, held sqlcgen.EpicPark,
) ([]string, error) {
	passed, err := queries.ListEpicNodeRunsPassedAfter(ctx, sqlcgen.ListEpicNodeRunsPassedAfterParams{
		Epic: epic, After: previous.Created,
	})
	if err != nil {
		return nil, fmt.Errorf("list node runs of epic %s passed since park %d: %w", epic, previous.Seq, err)
	}
	steps, err := queries.ListEpicReleaseStepsPassedAfter(ctx, sqlcgen.ListEpicReleaseStepsPassedAfterParams{
		Epic: epic, After: previous.Created,
	})
	if err != nil {
		return nil, fmt.Errorf("list release steps of epic %s passed since park %d: %w", epic, previous.Seq, err)
	}
	released := make([]string, 0, len(steps))
	for _, step := range steps {
		released = append(released, fmt.Sprintf("step %d at attempt %d", step.Position, step.Attempt))
	}
	return []string{
		headLine("stored base", previous.StoredBase, held.StoredBase),
		headLine("candidate", previous.Candidate, held.Candidate),
		"node runs passed since: " + joinedOrNone(passed),
		"release steps passed since: " + joinedOrNone(released),
	}, nil
}

// headLine returns the line that names head as it was at the earlier park, then, and at the held park, now: unchanged
// when the two are the same, and each as none when it is empty.
func headLine(head, then, now string) string {
	if then == now {
		return fmt.Sprintf("%s: unchanged at %s", head, commitOrNone(now))
	}
	return fmt.Sprintf("%s: %s then, %s now", head, commitOrNone(then), commitOrNone(now))
}

// commitOrNone returns commit, or none when it is empty.
func commitOrNone(commit string) string {
	if commit == "" {
		return "none"
	}
	return commit
}

// joinedOrNone returns items joined by commas, or none when there are none.
func joinedOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
