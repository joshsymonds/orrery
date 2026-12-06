package enginehost

import (
	"context"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/node"
	"github.com/joshsymonds/orrery/internal/store"
)

// RunControl is the part of the grant broker that carries out the rulings on exceptional runs: StopRun ends or moves a
// granted run, and LookAgain asks the watch to look at a run again later. *grants.Broker satisfies it.
type RunControl interface {
	StopRun(grants.RunStop) error
	LookAgain(grant string, after time.Duration) error
}

// ExceptionalChoice is what the owner or the planner decides to do with a run that has passed an exceptional point.
// ExceptionalLetRun lets the run go on. ExceptionalRerun reruns it on its own host, ExceptionalMove reruns it on
// another host, and ExceptionalSendBack sends its task back.
type ExceptionalChoice string

// The choices made on an exceptional run.
const (
	ExceptionalLetRun   ExceptionalChoice = "let_run"
	ExceptionalRerun    ExceptionalChoice = "rerun"
	ExceptionalMove     ExceptionalChoice = "move"
	ExceptionalSendBack ExceptionalChoice = "send_back"
)

// ExceptionalRun is a run that has passed one of its exceptional points, as the planner is asked about it. Host is the
// host it runs on, and Run is its entry on that host's board. Purpose says what the run is for. History holds the past
// runs of its command, newest first, and Newest is the newest line the run has printed. KeyLines are the lines of its
// output that name what it is doing. Load is the load of its host, and LoadErr says why the load could not be read.
// Choices are the choices the ruling may make, and only those are carried out.
type ExceptionalRun struct {
	Host     string
	Run      grants.BoardRun
	Purpose  string
	History  []store.ProcessRun
	Newest   string
	KeyLines []string
	Load     node.Load
	LoadErr  string
	Choices  []ExceptionalChoice
}

// ExceptionalTasks carries out the ruling on an exceptional run. Exceptional asks the planner what to do with run and
// carries out the ruling it returns, and it returns an error when the ruling cannot be carried out. *build.Runner
// satisfies it.
type ExceptionalTasks interface {
	Exceptional(ctx context.Context, run ExceptionalRun) error
}
