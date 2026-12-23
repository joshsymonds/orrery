package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// StepListing is a step as a list of steps reads it, from the step_session_listings view: the fields of its row a listed
// step carries, without the prompt, the schema, the agents, the owned paths, the checkout and the owner's words to the loop,
// and with its result cut to what a list reads of it: Summary, the result's string summary (see StepRow.Listing).
// Ended is zero while End is empty, LoopLimitResets is zero when the limit's reset is unknown, and LoopStageFrom is zero
// when the stage was stored with no start.
type StepListing struct {
	Harness         string
	Model           string
	ID              string
	Agent           string
	Workspace       string
	Revision        string
	Worktree        string
	ReadOnly        bool
	Started         time.Time
	Checks          []StepCheck
	Status          string
	End             string
	Reason          string
	Ended           time.Time
	Purpose         string
	LoopLimited     bool
	LoopLimitKind   string
	LoopLimitResets time.Time
	LoopStage       string
	LoopStageFrom   time.Time
	Caller          string
	Summary         string
	Host            string
}

// Listing returns the listing of row, as step_session_listings reads it from the stored row. The result is read as a JSON
// object: its summary is the string at its summary key, read at its last value when the key is held more than once. A
// result that does not parse, or is not an object, has no summary, and neither has one whose summary is not a string.
func (row StepRow) Listing() StepListing {
	return StepListing{
		Harness:         row.Harness,
		Model:           row.Model,
		ID:              row.ID,
		Agent:           row.Agent,
		Workspace:       row.Workspace,
		Revision:        row.Revision,
		Worktree:        row.Worktree,
		ReadOnly:        row.ReadOnly,
		Started:         row.Started,
		Checks:          row.Checks,
		Status:          row.Status,
		End:             row.End,
		Reason:          row.Reason,
		Ended:           row.Ended,
		Purpose:         row.Purpose,
		LoopLimited:     row.LoopLimited,
		LoopLimitKind:   row.LoopLimitKind,
		LoopLimitResets: row.LoopLimitResets,
		LoopStage:       row.LoopStage,
		LoopStageFrom:   row.LoopStageFrom,
		Caller:          row.Caller,
		Summary:         resultString(stepResultFields(row.Result), "summary"),
		Host:            row.Host,
	}
}

// StepListings returns the listings of every step, ordered by start time then id.
func (s *Store) StepListings(ctx context.Context) ([]StepListing, error) {
	rows, err := sqlcgen.New(s.read).ListStepListings(ctx)
	if err != nil {
		return nil, fmt.Errorf("list step listings: %w", err)
	}
	return convertInOrder(rows, stepListingOf)
}

// RunningStepListings returns the listings of the steps that have not ended, held ones among them, ordered by start time
// then id. It reads the open steps through their partial index, so no ended step's row is read.
func (s *Store) RunningStepListings(ctx context.Context) ([]StepListing, error) {
	rows, err := sqlcgen.New(s.read).ListOpenStepListings(ctx)
	if err != nil {
		return nil, fmt.Errorf("list running step listings: %w", err)
	}
	return convertInOrder(rows, stepListingOf)
}

// CallerStepListings returns the listings of the steps whose caller is the sessions row caller, ordered by start time
// then id. It keeps every one still running and the 20 that ended most recently, by end time then id, so a list holds at
// most 20 ended steps however many the caller started.
func (s *Store) CallerStepListings(ctx context.Context, caller string) ([]StepListing, error) {
	rows, err := sqlcgen.New(s.read).ListCallerStepListings(ctx, caller)
	if err != nil {
		return nil, fmt.Errorf("list caller step listings: %w", err)
	}
	return convertInOrder(rows, stepListingOf)
}

// stepListingOf returns the listing a step_session_listings row holds, its checks decoded.
func stepListingOf(row sqlcgen.StepSessionListing) (StepListing, error) {
	checks, err := decodeStepChecks(row.Checks)
	if err != nil {
		return StepListing{}, fmt.Errorf("decode checks of step %s: %w", row.ID, err)
	}
	listing := StepListing{
		Harness:       row.Harness,
		Model:         row.Model,
		ID:            row.ID,
		Agent:         row.Agent,
		Workspace:     row.Workspace,
		Revision:      row.Revision,
		Worktree:      row.Worktree,
		ReadOnly:      row.ReadOnly,
		Started:       time.Unix(row.Started, 0),
		Checks:        checks,
		Status:        row.Status,
		End:           row.EndValue,
		Reason:        row.Reason,
		Purpose:       row.Purpose,
		LoopLimited:   row.LoopLimited,
		LoopLimitKind: row.LoopLimitKind,
		LoopStage:     row.LoopStage,
		Caller:        row.Caller,
		Summary:       row.Summary,
		Host:          row.Host,
	}
	if row.EndValue != "" {
		listing.Ended = time.Unix(row.Ended, 0)
	}
	if row.LoopLimitResets != 0 {
		listing.LoopLimitResets = time.Unix(row.LoopLimitResets, 0)
	}
	if row.LoopStageFrom != 0 {
		listing.LoopStageFrom = time.Unix(row.LoopStageFrom, 0)
	}
	return listing, nil
}

// stepResultFields parses a step's result as a JSON object. A result that does not parse, or is not an object, has no
// fields. A key held more than once keeps its last value.
func stepResultFields(result string) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(result), &fields); err != nil {
		return nil
	}
	return fields
}

// resultString returns the string fields holds at key. A key fields does not hold, or one whose value is not a string,
// has none.
func resultString(fields map[string]json.RawMessage, key string) string {
	raw, ok := fields[key]
	if !ok {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return ""
	}
	return text
}
