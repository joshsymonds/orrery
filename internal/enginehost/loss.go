package enginehost

import (
	"context"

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
// before the exit, class is how the exit is recorded, and ended is how its holder ended, for a LossJudge (see endedOf).
type lostExit struct {
	row   store.EngineRow
	class lossClass
	ended string
	// unstopped is set when the host reported the holder could not be attached and the stop of the holder failed, so the
	// holder may still run and nothing resumes the session beside it (see stopUnattached).
	unstopped bool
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

// settleLoss tells the owner of lost.row, the session of a lost exit that live ran, its state and reason in lost.class.
// It is the one place a loss notice is sent, so a recovery that replaces the notice is made here. A step is told nothing
// (see tellOwner). A session whose turn was working, and that resumableOf accepts, is recovered. A lost one is settled
// by settleLost. An interrupted one, interrupted by its host's absence, is resumed once live's pump has ended when the
// host reads reachable now. Otherwise it is held pending on the host until the host's reach returns (see holdHostBack),
// and the owner is told of the interruption now.
func (m *Manager) settleLoss(ctx context.Context, live *liveSession, lost lostExit) {
	row, class := lost.row, lost.class
	place, err := m.hostOf(row)
	if err != nil || lost.unstopped || !m.resumableOf(ctx, row, class) {
		m.notify(ctx, row.ID, row.Dir, class.state, class.reason)
		return
	}
	if class.state == stateLost {
		m.settleLost(ctx, live, place, lost)
		return
	}
	reachable, changed := place.host.Reach()
	if !reachable {
		m.holdHostBack(ctx, place, row, changed)
		m.notify(ctx, row.ID, row.Dir, class.state, class.reason)
		return
	}
	m.resumes.Add(1)
	go m.resumeAfterPump(context.WithoutCancel(ctx), live.done, place, row, class)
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
