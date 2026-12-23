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

// dueKindStep separates step retry IDs from other event IDs.
const dueKindStep = "step"

// DueResume is an automatic resume of a limited step. Target is the step ID. A probe has no known reset:
// Since is when the limit was stored, Attempt counts the step's probe rows, and Chain counts consecutive
// blind retries for backoff. Progress resets the chain, not the attempt number.
type DueResume struct {
	ID      string
	Target  string
	Resets  time.Time
	Probe   bool
	Since   time.Time
	Attempt int64
	Chain   int64
}

// StepDueResumesClosed marks every due row of step ID done. It appends no event.
type StepDueResumesClosed struct {
	ID string
}

func (op StepDueResumesClosed) applyEngine(ctx context.Context, queries *sqlcgen.Queries, _ time.Time) error {
	if err := queries.CloseDueResumesOf(ctx, op.ID); err != nil {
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
	due := DueResume{ID: row.ID, Target: row.Target, Resets: time.Unix(row.Resets, 0)}
	if row.Probe != 0 {
		due.Probe, due.Resets = true, time.Time{}
		due.Since, due.Attempt = time.Unix(row.Since, 0), row.Attempt
		due.Chain = max(row.Chain, 1)
	}
	return due
}

// MarkProbeBlind records a retry without a reading showing the account usable. If the limit recurs
// before the step makes progress, the next probe waits one backoff interval longer.
func (s *Store) MarkProbeBlind(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.MarkProbeDueResumeBlind(ctx, id); err != nil {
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

// clearProbeBlind resets backoff when a step makes progress past its limit.
func clearProbeBlind(ctx context.Context, queries *sqlcgen.Queries, target string) error {
	if err := queries.ClearProbeDueResumeBlind(ctx, target); err != nil {
		return fmt.Errorf("clear blind probe resumes of step %s: %w", target, err)
	}
	return nil
}

// insertDueResume records a reset once, unless the step already has a row for that or a later reset.
func insertDueResume(ctx context.Context, queries *sqlcgen.Queries, target string, resets int64) error {
	if err := queries.InsertDueResume(ctx, sqlcgen.InsertDueResumeParams{
		ID: dueID(target, resets), Target: target, Resets: resets,
	}); err != nil {
		return fmt.Errorf("insert due resume of step %s: %w", target, err)
	}
	return nil
}

// insertProbeDueResume records a limit without a known reset. Only consecutive blind retries extend the backoff.
func insertProbeDueResume(ctx context.Context, queries *sqlcgen.Queries, target string, since time.Time) error {
	earlier, err := queries.CountProbeDueResumesOf(ctx, target)
	if err != nil {
		return fmt.Errorf("count probe due resumes of step %s: %w", target, err)
	}
	params := sqlcgen.InsertProbeDueResumeParams{
		ID: probeDueID(target, earlier+1), Target: target, Since: since.Unix(), Attempt: earlier + 1, Chain: 1,
	}
	if earlier > 0 {
		previous, latestErr := queries.GetLatestProbeDueResumeOf(ctx, target)
		if latestErr != nil {
			return fmt.Errorf("read the latest probe due resume of step %s: %w", target, latestErr)
		}
		if previous.Blind != 0 {
			params.Chain = max(previous.Chain, 1) + 1
		}
	}
	if err = queries.InsertProbeDueResume(ctx, params); err != nil {
		return fmt.Errorf("insert probe due resume of step %s: %w", target, err)
	}
	return nil
}

// probeDueID returns the ID of the probe row for a step at attempt, the count of its probe rows: the lowercase
// hex sha256 of the namespace, probe, kind, target and attempt joined with NUL, so each probe row of a target has an id
// of its own.
func probeDueID(target string, attempt int64) string {
	parts := []string{dueNamespace, "probe", dueKindStep, target, strconv.FormatInt(attempt, 10)}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// dueID returns the ID of the due row for a step for the reset at the unix second resets. It is the lowercase
// hex sha256 of the namespace, kind, target and reset joined with NUL.
func dueID(target string, resets int64) string {
	parts := []string{dueNamespace, dueKindStep, target, strconv.FormatInt(resets, 10)}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// CloseDueResume marks the due row id done in one write. It resumes nothing.
func (s *Store) CloseDueResume(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.CloseDueResume(ctx, id); err != nil {
			return fmt.Errorf("close due resume %s: %w", id, err)
		}
		return nil
	})
}

// DueClaudeSession returns the ledger key of the step whose usage the due row waits on, and whether it has one. A step
// with no sessions row has none.
func (s *Store) DueClaudeSession(ctx context.Context, row DueResume) (string, bool, error) {
	claude, err := sqlcgen.New(s.read).GetSessionClaude(ctx, row.Target)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read ledger key of step %s: %w", row.Target, err)
	}
	return claude, claude != "", nil
}
