package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// stateLost is the state of an engine row whose session's process was lost with its holder while its host answered. A
// lost session is interrupted, not failed.
const stateLost = "lost"

// lossClass is how a session whose holder ended with no exit record is recorded: its state, interrupted or lost, and
// the reason the row and the owner are given.
type lossClass struct {
	state  string
	reason string
}

// lostExit is the exit of a live session whose holder ended with no exit record. row is the session's row as it was
// before the exit, and class is how the exit is recorded.
type lostExit struct {
	row   store.EngineRow
	class lossClass
}

// noExitRecord reports whether ev ended with no exit record (see holder.ErrNoExitRecord). Such an exit is a loss, not a
// failure: the holder wrote no record of how its child ended.
func noExitRecord(ev session.Exited) bool {
	return errors.Is(ev.ExitErr, holder.ErrNoExitRecord)
}

// classifyLoss returns how the exit ev of a session whose row was row before the exit is recorded. The session is
// interrupted when its host went away with the record, which the error reports as HostGone, or when the row's host
// reads unreachable now. Otherwise the host answered and the holder left no record, so the session is lost.
func (m *Manager) classifyLoss(row store.EngineRow, ev session.Exited) lossClass {
	var noRecord holder.NoExitRecordError
	hostGone := errors.As(ev.ExitErr, &noRecord) && noRecord.HostGone
	if hostGone || !m.rowReachable(row) {
		reason := fmt.Sprintf("the host %s went away during the turn", row.Host)
		return lossClass{state: stateInterrupted, reason: reason}
	}
	return lossClass{state: stateLost, reason: fmt.Sprintf("its holder ended with no exit record on %s", row.Host)}
}

// rowReachable reports whether the host row names reads reachable now. A host that names no host this controller runs
// sessions on reads unreachable.
func (m *Manager) rowReachable(row store.EngineRow) bool {
	place, err := m.hostOf(row)
	return err == nil && hostReachable(place.host)
}

// changes returns the state change a lost exit writes: its state and reason, and no question, as a restart's
// interruption writes it.
func (l lostExit) changes() store.EngineChanges {
	question := ""
	return store.EngineChanges{State: &l.class.state, Question: &question, Reason: &l.class.reason}
}

// settleLoss tells the owner of row, the session of a lost exit, its state and reason in class. It is the one place a
// loss notice is sent, so a recovery that replaces the notice is made here. A step is told nothing (see tellOwner).
func (m *Manager) settleLoss(ctx context.Context, row store.EngineRow, class lossClass) {
	m.notify(ctx, row.ID, row.Dir, class.state, class.reason)
}

// LossChoice is what a LossJudge decides to do with a lost session.
type LossChoice string

// The choices a LossJudge can make about a lost session.
const (
	// LossResumeNow resumes the session at once.
	LossResumeNow LossChoice = "resume_now"
	// LossResumeWhenRoom resumes the session once its host has room: a load and memory below the verdict's
	// MaxLoadPercent and MaxMemoryPercent.
	LossResumeWhenRoom LossChoice = "resume_when_room"
	// LossTellOwner leaves the session lost and tells its owner.
	LossTellOwner LossChoice = "tell_owner"
)

// LossFacts is what a LossJudge is shown about a lost session. Session and Host name the session and the host it ran
// on. Ended is how its holder ended: the exit error and the stderr tail. Load is the host's latest load and memory, and
// LoadErr says why they could not be read, when they could not. Tail is the newest conversation text of the session's
// row.
type LossFacts struct {
	Session string
	Host    string
	Ended   string
	Load    node.Load
	LoadErr string
	Tail    []string
}

// LossVerdict is a LossJudge's decision about a lost session. Choice is what to do. MaxLoadPercent and MaxMemoryPercent
// are the host load and memory a LossResumeWhenRoom waits for. Reason says why the judge chose as it did.
type LossVerdict struct {
	Choice           LossChoice
	MaxLoadPercent   float64
	MaxMemoryPercent float64
	Reason           string
}

// LossJudge decides what happens to a session whose process was lost. It judges from the facts it is given, and returns
// an error when it reaches no verdict.
type LossJudge interface {
	JudgeLoss(ctx context.Context, facts LossFacts) (LossVerdict, error)
}
