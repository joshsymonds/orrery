package enginehost

import (
	"context"

	"github.com/joshsymonds/orrery/internal/node"
)

// stateLost is the state of an engine row whose session's process was lost with its host or its holder. A lost session
// is interrupted, not failed.
const stateLost = "lost"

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
