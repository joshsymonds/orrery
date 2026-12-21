package store

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// triggerPending is the state of a trigger no turn has claimed yet.
const triggerPending = "pending"

// AcceptTask marks task seq of epic done with review in one write, when its stored build is from. The rung the build
// is on ends accepted too, with its own created time as the ended time, when the task has a row for that rung, as a
// task that climbed to it has; a task that never climbed has no ladder row. A task that is not open, or whose stored
// build is not from, is ErrTaskMoved and writes nothing.
func (s *Store) AcceptTask(ctx context.Context, epic string, seq int64, from TaskBuild, review string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		to := from
		to.Review = review
		if err := moveTask(ctx, queries, epic, seq, from, to); err != nil {
			return err
		}
		if err := setTaskStatus(ctx, queries, epic, seq, "done"); err != nil {
			return err
		}
		return acceptRung(ctx, queries, epic, seq, from.Attempt)
	})
}

// GrantTaskFiles adds the files of grant, in order, after the files of task seq of epic and stores to as its build,
// and stores grant as the task's next version, in one write, when its stored build is from. The version mints no epic
// decision. A file another task of the epic owns is added as well, since tasks may share a file. A task that is not
// open, or whose stored build is not from, is ErrTaskMoved and writes nothing.
func (s *Store) GrantTaskFiles(
	ctx context.Context,
	epic string,
	seq int64,
	from, to TaskBuild,
	grant TaskVersionInput,
	at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return grantFiles(ctx, queries, epic, seq, from, to, grant, "", at)
	})
}

// grantFiles adds the files of grant after the files of task seq of epic, stores to as its build, and stores grant as
// the task's next version applied by decision, in the caller's write, when its stored build is from.
func grantFiles(
	ctx context.Context,
	queries *sqlcgen.Queries,
	epic string,
	seq int64,
	from, to TaskBuild,
	grant TaskVersionInput,
	decision string,
	at time.Time,
) error {
	if moveErr := moveTask(ctx, queries, epic, seq, from, to); moveErr != nil {
		return moveErr
	}
	return appendTaskVersion(ctx, queries, epic, seq, decision, grant, at)
}

// SetTaskBuildTelling stores to as the build of task seq of epic and adds each of tells as a tell of epic for its
// audience, in one write, when the stored build is from, as SetTaskBuild does. A task that is not open, or whose stored
// build is not from, is ErrTaskMoved and adds no tell.
func (s *Store) SetTaskBuildTelling(
	ctx context.Context,
	epic string,
	seq int64,
	from, to TaskBuild,
	tells []Tell,
	at time.Time,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := moveTask(ctx, queries, epic, seq, from, to); err != nil {
			return err
		}
		return insertTellsOf(ctx, queries, epic, tells, at)
	})
}

// StopTask stores to as the build of task seq of epic and pauses the epic with the owner as its pause source, closing
// its due rows, in one write, when the stored build is from. A task that is not open, or whose stored build is not
// from, is ErrTaskMoved and pauses nothing.
func (s *Store) StopTask(ctx context.Context, epic string, seq int64, from, to TaskBuild) error {
	return s.writePausing(ctx, epic, func(queries *sqlcgen.Queries) error {
		if err := moveTask(ctx, queries, epic, seq, from, to); err != nil {
			return err
		}
		return pauseAsOwner(ctx, queries, epic)
	})
}

// ParkTask stores to as the build of task seq of epic and parks with reason as class, in one write, when the stored
// build is from. A task class (ParkClass.HoldsTask) is kept on task seq: it holds only that task, and the epic's park
// slot is left as it was. Any other class parks the epic in its park slot, which stops every task: a question class
// also adds reason as a tell and each of tells after it, for its audience, while a planner class adds neither, so its
// tells are dropped, and wakes the planner instead. A ref_move park, which the ref guard parks, is a planner class: the
// planner answers it, and its move tells are dropped. Reason is cut to TurnReasonMax bytes. A task that is not open, or
// whose stored build is not from, is ErrTaskMoved and parks nothing.
func (s *Store) ParkTask(
	ctx context.Context,
	epic string,
	seq int64,
	from, to TaskBuild,
	class ParkClass,
	reason string,
	at time.Time,
	tells ...Tell,
) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := moveTask(ctx, queries, epic, seq, from, to); err != nil {
			return err
		}
		if class.HoldsTask() {
			return parkTaskAs(ctx, queries, epic, seq, class, reason, at)
		}
		if err := parkEpicAs(ctx, queries, epic, class, taskSubject(seq), reason, at); err != nil {
			return err
		}
		if !class.OpensQuestion() {
			return nil
		}
		return insertTellsOf(ctx, queries, epic, tells, at)
	})
}

// ParkEpic parks epic with reason as class, in one write. A question class adds reason as a tell; a planner class wakes
// the planner. Reason is cut to TurnReasonMax bytes. An unknown epic is ErrNoEpic and writes nothing.
func (s *Store) ParkEpic(ctx context.Context, epic string, class ParkClass, reason string, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return parkEpicAs(ctx, queries, epic, class, "", reason, at)
	})
}

// SetEpicBranch stores state as the branch state of epic. An unknown epic is ErrNoEpic.
func (s *Store) SetEpicBranch(ctx context.Context, epic, state string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if _, err := epicHead(ctx, queries, epic); err != nil {
			return err
		}
		if err := queries.SetEpicBranch(ctx, sqlcgen.SetEpicBranchParams{Branch: state, ID: epic}); err != nil {
			return fmt.Errorf("set branch of epic %s: %w", epic, err)
		}
		return nil
	})
}

// moveTask stores to as the build of task seq of epic when the stored build is from, as SetTaskBuild does, and is
// ErrTaskMoved when the task is not open or its build differs from from. A move that leaves the build not held parked
// clears the task's park in the same write, so a task holds a park only while its build is held parked: a planner's
// action that answers the park moves the build off the hold this way.
func moveTask(ctx context.Context, queries *sqlcgen.Queries, epic string, seq int64, from, to TaskBuild) error {
	rows, err := queries.SetEpicTaskBuild(ctx, setEpicTaskBuildParams(epic, seq, from, to))
	if err != nil {
		return fmt.Errorf("set build of task %d of epic %s: %w", seq, epic, err)
	}
	if rows == 0 {
		return fmt.Errorf("task %d of epic %s: %w", seq, epic, ErrTaskMoved)
	}
	if to.Held == heldParked {
		return nil
	}
	return clearTaskPark(ctx, queries, epic, seq)
}

// setTaskStatus stores status as the status of task seq of epic.
func setTaskStatus(ctx context.Context, queries *sqlcgen.Queries, epic string, seq int64, status string) error {
	if err := queries.SetEpicTaskStatus(ctx, sqlcgen.SetEpicTaskStatusParams{
		Status: status, Epic: epic, Seq: seq,
	}); err != nil {
		return fmt.Errorf("set status of task %d of epic %s: %w", seq, epic, err)
	}
	return nil
}

// setTaskNeedsFiles stores paths as the files task seq of epic names as needed beyond its owned list, as a JSON array,
// and [] for none.
func setTaskNeedsFiles(ctx context.Context, queries *sqlcgen.Queries, epic string, seq int64, paths []string) error {
	encoded, err := encodeList(paths)
	if err != nil {
		return fmt.Errorf("encode needs files of task %d of epic %s: %w", seq, epic, err)
	}
	if err = queries.SetEpicTaskNeedsFiles(ctx, sqlcgen.SetEpicTaskNeedsFilesParams{
		NeedsFiles: encoded, Epic: epic, Seq: seq,
	}); err != nil {
		return fmt.Errorf("set needs files of task %d of epic %s: %w", seq, epic, err)
	}
	return nil
}

// insertTells adds each of texts to epic as tells, in order, as insertTell does.
func insertTells(ctx context.Context, queries *sqlcgen.Queries, epic string, texts []string, at time.Time) error {
	return insertTellsTo(ctx, queries, epic, texts, TellOwner, at)
}

// insertTellsTo adds each of texts to epic as a tell for audience, in order, as insertTellTo does.
func insertTellsTo(
	ctx context.Context, queries *sqlcgen.Queries, epic string, texts []string, audience TellAudience, at time.Time,
) error {
	for _, text := range texts {
		if err := insertTellTo(ctx, queries, epic, text, audience, at); err != nil {
			return err
		}
	}
	return nil
}

// insertTellsOf adds each of tells to epic as a tell for its audience, in order, as insertTellTo does.
func insertTellsOf(ctx context.Context, queries *sqlcgen.Queries, epic string, tells []Tell, at time.Time) error {
	for _, tell := range tells {
		if err := insertTellTo(ctx, queries, epic, tell.Text, tell.Audience, at); err != nil {
			return err
		}
	}
	return nil
}

// insertTell adds text to epic as its next tell for the owner (TellOwner), as insertTellTo does.
func insertTell(ctx context.Context, queries *sqlcgen.Queries, epic, text string, at time.Time) error {
	return insertTellTo(ctx, queries, epic, text, TellOwner, at)
}

// insertTellTo adds text to epic as its next tell for audience, numbered one past its highest, and not yet told or
// delivered to its steerer. The insert is marked a caller event, so the write calls the OnCallerEvent hook.
func insertTellTo(
	ctx context.Context, queries *sqlcgen.Queries, epic, text string, audience TellAudience, at time.Time,
) error {
	highest, err := queries.MaxEpicTellSeq(ctx, epic)
	if err != nil {
		return fmt.Errorf("read tells of epic %s: %w", epic, err)
	}
	if err = queries.InsertEpicTell(withEpicEvent(ctx), sqlcgen.InsertEpicTellParams{
		Epic: epic, Seq: highest + 1, Text: text, At: at.Unix(), Audience: string(audience),
	}); err != nil {
		return fmt.Errorf("insert tell of epic %s: %w", epic, err)
	}
	return nil
}

// insertQuestionTell adds text to epic as its next tell, as insertTell does, carrying question, the seq of the park
// question the tell belongs to. The insert is marked a caller event, as insertTell's is.
func insertQuestionTell(
	ctx context.Context, queries *sqlcgen.Queries, epic, text string, question int64, at time.Time,
) error {
	highest, err := queries.MaxEpicTellSeq(ctx, epic)
	if err != nil {
		return fmt.Errorf("read tells of epic %s: %w", epic, err)
	}
	if err = queries.InsertEpicQuestionTell(withEpicEvent(ctx), sqlcgen.InsertEpicQuestionTellParams{
		Epic: epic, Seq: highest + 1, Text: text, At: at.Unix(), Question: question,
	}); err != nil {
		return fmt.Errorf("insert tell of epic %s: %w", epic, err)
	}
	return nil
}
