package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// The check and the deadline a wait gets when its spec names none: how often the conditions are checked while the wait
// stands, and how long it may stand before its deadline asks the owner.
const (
	DefaultWaitCheck = 30 * time.Minute
	DefaultWaitMax   = 8 * time.Hour
)

// WaitDeadlineLabel is the label of the question a wait's deadline asks when its conditions have not held by then.
const WaitDeadlineLabel = "wait-deadline"

// WaitCondition is one condition a wait holds an epic for, written as a JSON object with the keys epic, repository, ref,
// contains, path and text.
type WaitCondition struct {
	Epic       string `json:"epic"`
	Repository string `json:"repository"`
	Ref        string `json:"ref"`
	Contains   string `json:"contains"`
	Path       string `json:"path"`
	Text       string `json:"text"`
}

// WaitSpec is a wait as a planner asks for it: the words it waits for, the conditions it holds the epic for, how often
// they are checked and how long the wait may stand. ReadWaitSpec reads it from its JSON object.
type WaitSpec struct {
	For   string
	Until []WaitCondition
	Check time.Duration
	Max   time.Duration
}

// Wait is a standing wait of an epic, as its row holds it: the spec it was made from, the decision that made it, when it
// started, when it is checked next and when its deadline falls, how many checks and wakes it has had, and its state.
// DeadlineQuestion is the seq of the question the deadline asked, 0 when none did.
type Wait struct {
	Epic             string
	Seq              int64
	For              string
	Until            []WaitCondition
	Decision         string
	Start            time.Time
	Check            time.Duration
	Max              time.Duration
	NextCheck        time.Time
	Deadline         time.Time
	Checks           int64
	Wakes            int64
	State            string
	DeadlineQuestion int64
}

// ReadWaitSpec reads text, a wait spec written as a JSON object with the keys for, until, check and max. Its body is
// written by a later change; until then it refuses every text, so no wait is made from one.
func ReadWaitSpec(_ string) (WaitSpec, []string) {
	return WaitSpec{}, []string{"wait: reading a wait spec is not carried out yet"}
}

// StandingWait returns the standing wait epic holds, and false when it holds none.
func (s *Store) StandingWait(ctx context.Context, epic string) (Wait, bool, error) {
	row, err := sqlcgen.New(s.read).GetStandingEpicWait(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return Wait{}, false, nil
	}
	if err != nil {
		return Wait{}, false, fmt.Errorf("read the standing wait of epic %s: %w", epic, err)
	}
	wait, err := waitOf(row)
	if err != nil {
		return Wait{}, false, err
	}
	return wait, true, nil
}

// StandingWaits returns the standing wait of every epic that holds one, ordered by epic.
func (s *Store) StandingWaits(ctx context.Context) ([]Wait, error) {
	rows, err := sqlcgen.New(s.read).ListStandingEpicWaits(ctx)
	if err != nil {
		return nil, fmt.Errorf("list standing waits: %w", err)
	}
	return convertInOrder(rows, waitOf)
}

// waitOf returns the wait a stored row holds. Its until is the JSON array of conditions the row stores, and its times
// and durations are the seconds the row stores.
func waitOf(row sqlcgen.EpicWait) (Wait, error) {
	var until []WaitCondition
	if err := json.Unmarshal([]byte(row.Until), &until); err != nil {
		return Wait{}, fmt.Errorf("until of wait %d of epic %s: %w", row.Seq, row.Epic, err)
	}
	return Wait{
		Epic: row.Epic, Seq: row.Seq, For: row.Words, Until: until, Decision: row.Decision,
		Start: time.Unix(row.Start, 0), Check: time.Duration(row.CheckEvery) * time.Second,
		Max: time.Duration(row.MaxWait) * time.Second, NextCheck: time.Unix(row.NextCheck, 0),
		Deadline: time.Unix(row.Deadline, 0), Checks: row.Checks, Wakes: row.Wakes, State: row.State,
		DeadlineQuestion: row.DeadlineQuestion,
	}, nil
}
