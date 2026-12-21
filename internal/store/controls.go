package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// ErrNoTurn reports that the epic has no turn with the seq asked for.
var ErrNoTurn = errors.New("no turn")

// ErrNoDueResume reports that no due row has the id asked for.
var ErrNoDueResume = errors.New("no due resume")

// RefusalError is the error a control returns when the epic is outside the state the control needs. The control
// writes nothing, and the text says why.
type RefusalError string

// Error returns the reason the control was refused.
func (r RefusalError) Error() string {
	return string(r)
}

// writePausing excludes launches only on the Change this write can pause.
// An empty id denotes a write that cannot set a pause.
func (s *Store) writePausing(ctx context.Context, epic string, fn func(*sqlcgen.Queries) error) error {
	if epic == "" {
		return s.write(ctx, fn)
	}
	release, err := s.models.acquire(ctx, epic, math.MaxInt64)
	if err != nil {
		return err
	}
	err = s.writeScoped(ctx, "", func(db sqlcgen.DBTX) error {
		return fn(sqlcgen.New(db))
	}, release)
	if err != nil {
		release()
	}
	return err
}

// PauseEpic pauses epic in one write, so the planner starts no turn for it, records the owner as its pause source, and
// flags its running turn to stop, as StopEpic does, so the planner stops the turn's step once it has one. An epic a
// usage limit paused is accepted and becomes the owner's pause, and its due rows close in the same write, so no reset
// resumes it. The write appends one pause action made by maker at at. An unknown epic is ErrNoEpic, and an epic the
// owner already paused, or paused with no recorded source, is a RefusalError.
func (s *Store) PauseEpic(ctx context.Context, epic string, maker Maker, at time.Time) error {
	return s.writePausing(ctx, epic, func(queries *sqlcgen.Queries) error {
		head, err := epicHead(ctx, queries, epic)
		if err != nil {
			return err
		}
		if head.Paused != 0 && head.PauseSource != pauseLimit {
			return RefusalError(fmt.Sprintf("epic %s is already paused", epic))
		}
		_, _, err = flagRunningTurn(ctx, queries, epic)
		if err != nil {
			return err
		}
		err = pauseAsOwner(ctx, queries, epic)
		if err != nil {
			return err
		}
		_, err = appendEpicAction(ctx, queries, epic, ActionPause, maker, "", "", at)
		return err
	})
}

// ResumeEpic clears the pause of epic and closes its due rows in one write and leaves any park in place. The write
// appends one resume action made by maker at at. An unknown epic is ErrNoEpic. An epic that is not paused is a
// RefusalError, and a parked one names retry, since only retry ends a park.
func (s *Store) ResumeEpic(ctx context.Context, epic string, maker Maker, at time.Time) error {
	release, drainErr := s.BeginPauseDrain(ctx, epic)
	if drainErr != nil {
		return drainErr
	}
	defer release()
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		head, err := epicHead(ctx, queries, epic)
		if err != nil {
			return err
		}
		if head.Paused == 0 {
			if head.Parked != "" {
				return RefusalError(fmt.Sprintf("epic %s is parked, not paused; retry ends a park", epic))
			}
			return RefusalError(fmt.Sprintf("epic %s is not paused", epic))
		}
		err = resumeEpic(ctx, queries, epic)
		if err != nil {
			return err
		}
		_, err = appendEpicAction(ctx, queries, epic, ActionResume, maker, "", "", at)
		return err
	})
}

// ResumeDueEpic resumes the epic of the due row id in one write. The row must be a due row of an epic, and an unknown
// row is ErrNoDueResume. When the row is still due and its epic is paused by a usage limit, the write clears the pause
// as ResumeEpic does, closes the epic's due rows, and reports true. Otherwise the write marks the row done and reports
// false.
func (s *Store) ResumeDueEpic(ctx context.Context, id string) (bool, error) {
	var resumed bool
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		row, err := queries.GetDueResume(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("due resume %s: %w", id, ErrNoDueResume)
		}
		if err != nil {
			return fmt.Errorf("get due resume %s: %w", id, err)
		}
		if row.Kind != dueKindEpic {
			return fmt.Errorf("due resume %s is of kind %s, not %s", id, row.Kind, dueKindEpic)
		}
		if row.State != "due" {
			return closeDueResume(ctx, queries, id)
		}
		head, err := epicHead(ctx, queries, row.Target)
		if err != nil {
			return err
		}
		if head.Paused == 0 || head.PauseSource != pauseLimit {
			return closeDueResume(ctx, queries, id)
		}
		resumed = true
		return resumeEpic(ctx, queries, row.Target)
	})
	if err != nil {
		return false, err
	}
	return resumed, nil
}

// CloseDueResume marks the due row id done in one write. It resumes nothing and leaves the pause of its epic as it is.
func (s *Store) CloseDueResume(ctx context.Context, id string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		return closeDueResume(ctx, queries, id)
	})
}

// StopEpic pauses epic as its owner's, closes its due rows, and flags its running turn to stop, in one write, and
// returns the turn's step, empty while the turn has none. The turn keeps its claimed triggers. An epic with no running
// turn whose release is running or stopped records the owner's stop of the release in one write instead, and returns
// the id of its release step that has no end, or "" when none runs. An epic stopped by its release also takes the park
// class release_owner_stop. Neither write pauses the epic or changes its phase. Either write appends one stop action
// made by maker at at. An unknown epic is ErrNoEpic, and an epic with no running turn whose release is neither running
// nor stopped is a RefusalError.
func (s *Store) StopEpic(ctx context.Context, epic string, maker Maker, at time.Time) (string, error) {
	var step string
	err := s.writePausing(ctx, epic, func(queries *sqlcgen.Queries) error {
		head, err := epicHead(ctx, queries, epic)
		if err != nil {
			return err
		}
		var running bool
		step, running, err = flagRunningTurn(ctx, queries, epic)
		if err != nil {
			return err
		}
		if running {
			err = pauseAsOwner(ctx, queries, epic)
		} else {
			step, err = stopRelease(ctx, queries, head, at)
		}
		if err != nil {
			return err
		}
		_, err = appendEpicAction(ctx, queries, epic, ActionStop, maker, "", "", at)
		return err
	})
	if err != nil {
		return "", err
	}
	return step, nil
}

// RetryEpic ends the park of epic in one write and leaves its triggers pending. It stores the epic's highest turn seq
// as its retried seq, so a park that a turn claimed before the retry decides is void (parkVoided). Each loop of epic
// parked by ParkLoop turns running with one more granted round. Each parked node run that an open park question names
// turns running at its next attempt, and each open park question of epic is answered retry, in the same write. The write
// appends one retry action made by maker at at. An unknown epic is ErrNoEpic, an epic that is not parked is a
// RefusalError. An epic in phase stopped is retried by replanning its release, whatever stopped it, and whoever stopped
// it, which sends its release back to planning (retryStoppedRelease). A stopped epic with no parked release run is a
// RefusalError that changes nothing.
// An epic with a standing wait has the wait ended in the same write, and a retry that is refused then adds the
// pending trigger wait-retry:<seq>, which wakes the planner, in place of the refusal (retryWaitingEpic).
func (s *Store) RetryEpic(ctx context.Context, epic string, maker Maker, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := retryWaitingEpic(ctx, queries, epic, maker, at); err != nil {
			return err
		}
		_, err := appendEpicAction(ctx, queries, epic, ActionRetry, maker, "", "", at)
		return err
	})
}

// retryEpicIn ends the park of epic in the caller's write, as RetryEpic does. A stopped epic's release is replanned
// instead (retryStoppedRelease), whoever stopped it. The park it ends is the epic's slot only: a task park is released
// by retry_task, so an epic whose slot is empty is refused, and the refusal names its parked tasks
// (epicNotParkedRefusal).
func retryEpicIn(ctx context.Context, queries *sqlcgen.Queries, epic string, at time.Time) error {
	head, err := epicHead(ctx, queries, epic)
	if err != nil {
		return err
	}
	if head.Phase == PhaseStopped {
		return retryStoppedRelease(ctx, queries, head, at)
	}
	if head.Parked == "" {
		return epicNotParkedRefusal(ctx, queries, epic)
	}
	err = rerunOpenParkRuns(ctx, queries, epic)
	if err != nil {
		return err
	}
	err = closeParkQuestions(ctx, queries, epic)
	if err != nil {
		return err
	}
	return endPark(ctx, queries, epic)
}

// epicNotParkedRefusal returns the RefusalError of a retry_epic on epic whose slot is empty. When tasks of epic are
// parked, it names them and says retry_task releases each one; otherwise it says only that epic is not parked.
func epicNotParkedRefusal(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	parked, err := parkedTasksOf(ctx, queries, epic)
	if err != nil {
		return err
	}
	if parked == "" {
		return RefusalError(fmt.Sprintf("epic %s is not parked", epic))
	}
	return RefusalError(fmt.Sprintf(
		"epic %s is not parked; its parked tasks are %s, and retry_task releases each one", epic, parked))
}

// rerunOpenParkRuns turns each parked node run that an open park question of epic names running at its next attempt,
// in the caller's write. A park question that names no run changes nothing.
func rerunOpenParkRuns(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	open, err := queries.ListOpenEpicParkQuestions(ctx, epic)
	if err != nil {
		return fmt.Errorf("read open park questions of epic %s: %w", epic, err)
	}
	for _, question := range open {
		err = rerunParkQuestionRun(ctx, queries, epic, question.Seq)
		if err != nil {
			return err
		}
	}
	return nil
}

// rerunParkQuestionRun turns the parked node run that the park question with seq question of epic names running at its
// next attempt, in the caller's write. A question that names no run changes nothing.
func rerunParkQuestionRun(ctx context.Context, queries *sqlcgen.Queries, epic string, question int64) error {
	path, err := queries.GetEpicParkQuestionRun(
		ctx, sqlcgen.GetEpicParkQuestionRunParams{Epic: epic, Question: question},
	)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("read the run of park question %d of epic %s: %w", question, epic, err)
	}
	_, err = rerunParkedRun(ctx, queries, epic, path)
	return err
}

// endPark ends the park of epic in the caller's write: the epic's highest turn seq becomes its retried seq, so a park
// that a turn claimed before the retry decides is void (parkVoided), and each loop of epic parked by ParkLoop turns
// running with one more granted round.
func endPark(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	highest, err := queries.MaxEpicTurnSeq(ctx, epic)
	if err != nil {
		return fmt.Errorf("read turn count of epic %s: %w", epic, err)
	}
	if err = queries.RetryEpic(ctx, sqlcgen.RetryEpicParams{Retried: highest, ID: epic}); err != nil {
		return fmt.Errorf("retry epic %s: %w", epic, err)
	}
	return grantParkedLoops(ctx, queries, epic)
}

// closeParkQuestions answers each open park question of epic with retry in the caller's write. Ending a park by retry
// takes the retry the question recommends.
func closeParkQuestions(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	open, err := queries.ListOpenEpicParkQuestions(ctx, epic)
	if err != nil {
		return fmt.Errorf("read open park questions of epic %s: %w", epic, err)
	}
	for _, question := range open {
		if err = queries.SetEpicQuestionAnswered(ctx, sqlcgen.SetEpicQuestionAnsweredParams{
			Choice: ChoiceRetry, Epic: epic, Seq: question.Seq,
		}); err != nil {
			return fmt.Errorf("answer park question %d of epic %s: %w", question.Seq, epic, err)
		}
	}
	return nil
}

// EndedPhase reports whether phase is one an epic ends in, which a kick is refused for and no build runs in. The store
// keeps its own list, since the kinds package that reads the phases imports the store. The closed phases are ended too
// (IsClosedPhase), and so is verifying, a landed release that its planner or owner reads again rather than works on.
func EndedPhase(phase string) bool {
	switch phase {
	case "clean", "ended_with_gaps", "released", "done", "stopped", PhaseVerifying:
		return true
	}
	return IsClosedPhase(phase)
}

// KickEpic records text on epic as a decision and adds a pending trigger whose cause carries text, in one write. For an
// owner maker the decision's id is `owner-kick:<seq>` and the trigger's cause is `owner kick: <text>`; for any other
// maker they are `kick:<seq>` and `kick by <maker.Phrase()>: <text>`. The seq is the decision's, which the store
// assigns, and the trigger has the decision's id, so the planner claims it at the epic's next plan run and its turn
// prompt shows text. An unknown epic is ErrNoEpic. An epic in an ended phase, a paused epic and an epic whose park is
// held for the owner or the steerer (a question class, release_owner_stop or orchestrator) are refused and write
// nothing; the refusal for such a park names what ends it: answering its question, or orrery change retry for a park
// that opens none. A planner-class park takes the kick, since the planner answers that park and claims the kick's
// trigger with the park's own. The decision records maker as who made it.
func (s *Store) KickEpic(ctx context.Context, epic, text string, maker Maker, at time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		head, err := epicHead(ctx, queries, epic)
		if err != nil {
			return err
		}
		switch {
		case EndedPhase(head.Phase):
			return RefusalError(fmt.Sprintf("epic %s is %s, an ended phase, and takes no kick", epic, head.Phase))
		case head.Paused != 0:
			return RefusalError(fmt.Sprintf("epic %s is paused; resume it before kicking it", epic))
		case questionPark(head.Parked, head.ParkClass) != "" && ParkClass(head.ParkClass).OpensQuestion():
			return RefusalError(fmt.Sprintf(
				"epic %s is parked on a question the planner does not answer, so no turn claims a kick until the park "+
					"ends; answer the park question with change_answer, or end the park with orrery change retry %s, then kick it",
				epic, epic,
			))
		case questionPark(head.Parked, head.ParkClass) != "":
			return RefusalError(fmt.Sprintf(
				"epic %s is parked, so no turn claims a kick until the park ends; end the park with orrery change "+
					"retry %s, then kick it",
				epic, epic,
			))
		}
		next, err := queries.MaxEpicDecisionSeq(ctx, epic)
		if err != nil {
			return fmt.Errorf("read decision count of epic %s: %w", epic, err)
		}
		id, cause := fmt.Sprintf("owner-kick:%d", next+1), "owner kick: "+text
		if maker.By != MakerOwner {
			id, cause = fmt.Sprintf("kick:%d", next+1), "kick by "+maker.Phrase()+": "+text
		}
		owed, err := ownerRecipient(ctx, queries, epic, maker)
		if err != nil {
			return err
		}
		if _, err = appendDecision(ctx, queries, epic, id, text, 0, maker, owed, at); err != nil {
			return err
		}
		return insertTrigger(ctx, queries, epic, id, cause, at)
	})
}

// TurnStopped reports whether turn seq of epic was flagged to stop. A turn that does not exist is an error matching
// ErrNoTurn.
func (s *Store) TurnStopped(ctx context.Context, epic string, seq int64) (bool, error) {
	stop, err := sqlcgen.New(s.read).GetEpicTurnStop(ctx, sqlcgen.GetEpicTurnStopParams{Epic: epic, Seq: seq})
	if errors.Is(err, sql.ErrNoRows) {
		return false, fmt.Errorf("turn %d of epic %s: %w", seq, epic, ErrNoTurn)
	}
	if err != nil {
		return false, fmt.Errorf("read stop of turn %d of epic %s: %w", seq, epic, err)
	}
	return stop != 0, nil
}

// epicHead returns the stored head of epic. An unknown epic is ErrNoEpic.
func epicHead(ctx context.Context, queries *sqlcgen.Queries, epic string) (sqlcgen.Epic, error) {
	head, err := queries.GetEpic(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return sqlcgen.Epic{}, fmt.Errorf("epic %s: %w", epic, ErrNoEpic)
	}
	if err != nil {
		return sqlcgen.Epic{}, fmt.Errorf("get epic %s: %w", epic, err)
	}
	return head, nil
}

// flagRunningTurn flags the running turn of epic to stop in the caller's write. It returns the turn's step, empty while
// the turn has none, and whether epic has a running turn. An epic with no running turn gives "" and false, and writes
// nothing.
func flagRunningTurn(ctx context.Context, queries *sqlcgen.Queries, epic string) (string, bool, error) {
	running, err := queries.GetRunningEpicTurn(ctx, epic)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read running turn of epic %s: %w", epic, err)
	}
	if err = queries.SetEpicTurnStop(ctx, sqlcgen.SetEpicTurnStopParams{Epic: epic, Seq: running.Seq}); err != nil {
		return "", false, fmt.Errorf("stop turn %d of epic %s: %w", running.Seq, epic, err)
	}
	return running.Step, true, nil
}

// pauseAsOwner pauses epic with the owner as its pause source and closes its due rows in the caller's write, so no
// reset that is still due resumes it.
func pauseAsOwner(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	if err := pauseEpicAs(ctx, queries, epic, pauseOwner); err != nil {
		return err
	}
	return closeEpicDueResumes(ctx, queries, epic)
}

// resumeEpic clears the pause of epic and closes its due rows in the caller's write, so no reset that is still due
// resumes it later.
func resumeEpic(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	if err := queries.ResumeEpic(ctx, epic); err != nil {
		return fmt.Errorf("resume epic %s: %w", epic, err)
	}
	return closeEpicDueResumes(ctx, queries, epic)
}

// closeEpicDueResumes marks every due row of epic done in the caller's write.
func closeEpicDueResumes(ctx context.Context, queries *sqlcgen.Queries, epic string) error {
	closed := sqlcgen.CloseDueResumesOfParams{Kind: dueKindEpic, Target: epic}
	if err := queries.CloseDueResumesOf(ctx, closed); err != nil {
		return fmt.Errorf("close due resumes of epic %s: %w", epic, err)
	}
	return nil
}

// closeDueResume marks the due row id done in the caller's write.
func closeDueResume(ctx context.Context, queries *sqlcgen.Queries, id string) error {
	if err := queries.CloseDueResume(ctx, id); err != nil {
		return fmt.Errorf("close due resume %s: %w", id, err)
	}
	return nil
}
