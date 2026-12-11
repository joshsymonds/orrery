package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// dueNamespace starts the parts every due row id hashes, so the ids are this package's.
const dueNamespace = "orrery-due"

// dueKindStep is the kind of the due row a step's usage limit stores.
const dueKindStep = "step"

// DueResume is a due row that is still due: its kind, its target and the reset it waits for. A probe row is the row of
// a limit with no known reset: Probe is set, Resets is the zero time, Since is when the limit was stored, and Attempt
// counts the probe rows its target has had, this one included. The due pass resumes a probe row once a limit reading
// shows its account usable, and otherwise after the backoff of its attempt (enginehost.DuePass).
//
// Account is the account the due pass read for a probe row it resumed blind, with no reading showing the account
// usable, or the account a stuck row inherits. Stuck is set on a probe row whose target's previous probe row was
// resumed blind: the resume met the limit again with nothing showing the account usable, so the owner is told of it,
// once, and Told is set once that notice is routed.
type DueResume struct {
	ID      string
	Kind    string
	Target  string
	Resets  time.Time
	Probe   bool
	Since   time.Time
	Attempt int64
	Account string
	Stuck   bool
	Told    bool
	Chain   int64
}

// StepDueResumesClosed marks every due row of step ID done. It appends no event.
type StepDueResumesClosed struct {
	ID string
}

func (op StepDueResumesClosed) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	closed := sqlcgen.CloseDueResumesOfParams{Kind: dueKindStep, Target: op.ID}
	if err := queries.CloseDueResumesOf(ctx, closed); err != nil {
		return fmt.Errorf("close due resumes of step %s: %w", op.ID, err)
	}
	return nil
}

// DueResumes returns the due rows that are still due, oldest reset first.
func (s *Store) DueResumes(ctx context.Context) ([]DueResume, error) {
	rows, err := sqlcgen.New(s.read).ListDueResumes(ctx)
	if err != nil {
		return nil, fmt.Errorf("list due resumes: %w", err)
	}
	return mapInOrder(rows, dueResumeOf), nil
}

// dueResumeOf returns the DueResume a stored row reads as.
func dueResumeOf(row sqlcgen.DueResume) DueResume {
	due := DueResume{ID: row.ID, Kind: row.Kind, Target: row.Target, Resets: time.Unix(row.Resets, 0)}
	if row.Probe != 0 {
		due.Probe, due.Resets = true, time.Time{}
		due.Since, due.Attempt = time.Unix(row.Since, 0), row.Attempt
		due.Account, due.Stuck, due.Told, due.Chain = row.Account, row.Stuck != 0, row.Told != 0, max(row.Chain, 1)
	}
	return due
}

// MarkProbeBlind records, in one write, that the due pass resumes the probe row id with no reading showing account
// usable, so a limit its resume meets again is stuck (insertProbeDueResume). A row that is no probe row changes
// nothing.
func (s *Store) MarkProbeBlind(ctx context.Context, id, account string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.MarkProbeDueResumeBlind(ctx, sqlcgen.MarkProbeDueResumeBlindParams{
			Account: account, ID: id,
		}); err != nil {
			return fmt.Errorf("mark probe due resume %s blind: %w", id, err)
		}
		return nil
	})
}

// RearmProbeDueResume keeps the probe row id open, in one write, when the step of the row is still limited with no
// known reset: it has no end, its loop stage is limited, and its limit's reset is zero. Then it sets the row's since to
// at and its chain one higher, so the backoff the due pass reads next counts from at, and returns true. A row whose
// step has ended, whose step is not limited with no reset, or that is not a probe row of a step changes nothing and
// returns false.
func (s *Store) RearmProbeDueResume(ctx context.Context, id string, at time.Time) (bool, error) {
	var rearmed bool
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		affected, err := queries.RearmProbeDueResume(ctx, sqlcgen.RearmProbeDueResumeParams{Since: at.Unix(), ID: id})
		if err != nil {
			return fmt.Errorf("rearm probe due resume %s: %w", id, err)
		}
		rearmed = affected > 0
		return nil
	})
	return rearmed, err
}

// clearProbeBlind records, in the caller's write, that the step or epic of kind and target made progress after a blind
// resume of its probe rows: a turn ended past the limit. A limit after it starts a chain of its own, neither stuck nor
// told.
func clearProbeBlind(ctx context.Context, queries *sqlcgen.Queries, kind, target string) error {
	if err := queries.ClearProbeDueResumeBlind(ctx, sqlcgen.ClearProbeDueResumeBlindParams{
		Kind: kind, Target: target,
	}); err != nil {
		return fmt.Errorf("clear blind probe resumes of %s %s: %w", kind, target, err)
	}
	return nil
}

// StuckStepLimits returns the stuck due rows still due of the steps that are held under no epic, by step, which no
// epic's attention reads, so the owner is told of them as the step's own notice.
func (s *Store) StuckStepLimits(ctx context.Context) ([]DueResume, error) {
	rows, err := sqlcgen.New(s.read).ListStuckStepDueResumesWithoutEpic(ctx)
	if err != nil {
		return nil, fmt.Errorf("list stuck limits of steps with no epic: %w", err)
	}
	return mapInOrder(rows, dueResumeOf), nil
}

// MarkDueResumeTold records, in one write, that the owner was told of the stuck due row id.
func (s *Store) MarkDueResumeTold(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.MarkDueResumeTold(ctx, id); err != nil {
			return fmt.Errorf("mark due resume %s told: %w", id, err)
		}
		return nil
	})
}

// insertDueResume stores the due row of kind and target for the reset at the unix second resets. It stores nothing
// when a row of that kind and target already has a reset at or after resets, so a reset is resumed once, whatever
// state its row is in.
func insertDueResume(ctx context.Context, queries *sqlcgen.Queries, kind, target string, resets int64) error {
	if err := queries.InsertDueResume(ctx, sqlcgen.InsertDueResumeParams{
		ID: dueID(kind, target, resets), Kind: kind, Target: target, Resets: resets,
	}); err != nil {
		return fmt.Errorf("insert due resume of %s %s: %w", kind, target, err)
	}
	return nil
}

// insertProbeDueResume stores the probe row of kind and target for a limit with no known reset, stored at since: a due
// row with no reset, which the due pass resumes on a limit reading that shows the account usable, or after its backoff.
// Its attempt counts the probe rows of kind and target, this one included. It stores nothing while kind and target have
// a row that is still due, so one limit has one row. It is the no-progress check of a limit its resumes cannot clear:
// when the target's previous probe row was resumed blind, with no reading showing its account usable, the limit is back
// with nothing changed, so the row is stuck, with that row's account, and it keeps the told mark of a stuck row before
// it, so the owner is told of the limit once.
func insertProbeDueResume(ctx context.Context, queries *sqlcgen.Queries, kind, target string, since time.Time) error {
	earlier, err := queries.CountProbeDueResumesOf(
		ctx,
		sqlcgen.CountProbeDueResumesOfParams{Kind: kind, Target: target},
	)
	if err != nil {
		return fmt.Errorf("count probe due resumes of %s %s: %w", kind, target, err)
	}
	params := sqlcgen.InsertProbeDueResumeParams{
		ID: probeDueID(kind, target, earlier+1), Kind: kind, Target: target, Since: since.Unix(), Attempt: earlier + 1,
	}
	if earlier > 0 {
		previous, latestErr := queries.GetLatestProbeDueResumeOf(ctx, sqlcgen.GetLatestProbeDueResumeOfParams{
			Kind: kind, Target: target,
		})
		if latestErr != nil {
			return fmt.Errorf("read the latest probe due resume of %s %s: %w", kind, target, latestErr)
		}
		if previous.Blind != 0 {
			params.Stuck, params.Account, params.Chain = 1, previous.Account, max(previous.Chain, 1)+1
			if previous.Stuck != 0 {
				params.Told = previous.Told
			}
		}
	}
	if params.Chain == 0 {
		params.Chain = 1
	}
	if err = queries.InsertProbeDueResume(ctx, params); err != nil {
		return fmt.Errorf("insert probe due resume of %s %s: %w", kind, target, err)
	}
	return nil
}

// probeDueID returns the id of the probe row of kind and target at attempt, the count of its probe rows: the lowercase
// hex sha256 of the namespace, probe, kind, target and attempt joined with NUL, so each probe row of a target has an id
// of its own.
func probeDueID(kind, target string, attempt int64) string {
	parts := []string{dueNamespace, "probe", kind, target, strconv.FormatInt(attempt, 10)}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// dueID returns the id of the due row of kind and target for the reset at the unix second resets. It is the lowercase
// hex sha256 of the namespace, kind, target and reset joined with NUL.
func dueID(kind, target string, resets int64) string {
	parts := []string{dueNamespace, kind, target, strconv.FormatInt(resets, 10)}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// DueClaudeSession returns the claude_session of the step whose usage the due row row waits on, and whether it has one:
// for a step row, its step's, and for an epic row, the step of the epic's latest ended planner turn, which the limit
// freed. A step or turn with no sessions row, or a turn with no step, has none.
func (s *Store) DueClaudeSession(ctx context.Context, row DueResume) (string, bool, error) {
	queries := sqlcgen.New(s.read)
	step := row.Target
	if row.Kind == dueKindEpic {
		turn, err := queries.GetLatestEndedEpicTurn(ctx, row.Target)
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		if err != nil {
			return "", false, fmt.Errorf("read latest ended turn of epic %s: %w", row.Target, err)
		}
		step = turn.Step
	}
	if step == "" {
		return "", false, nil
	}
	claude, err := queries.GetSessionClaude(ctx, step)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read claude session of step %s: %w", step, err)
	}
	return claude, claude != "", nil
}
