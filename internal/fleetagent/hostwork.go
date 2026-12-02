package fleetagent

import (
	"context"
	"fmt"
	"net"
	"sync"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

// HostWork is the host's side of the host-work kinds of Work. Answer runs every kind except attach, gate_attach and gone,
// and returns the Result the Work answers with. Link runs those three over the holder link: it returns a failed Result
// without dialing when the link cannot start, and otherwise it dials with dial, runs the splice on its own goroutine, and
// returns the ok Result, which for gone carries the exit record.
type HostWork interface {
	// Answer runs work, a Work of a kind other than attach, gate_attach and gone, and returns its Result.
	Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result
	// Link runs work, a Work of kind attach, gate_attach or gone, over the connection dial returns.
	Link(ctx context.Context, work *fleetv1.Work, dial func(context.Context) (net.Conn, error)) *fleetv1.Result
}

// Compile-time check that the node Agent is the HostWork of its host.
var _ HostWork = (*node.Agent)(nil)

// isHostWork reports whether work is one of the kinds that Config.HostWork answers: those from launch on, except attach,
// gate_attach and gone, which Link runs.
func isHostWork(work *fleetv1.Work) bool {
	switch work.GetKind().(type) {
	case *fleetv1.Work_Launch, *fleetv1.Work_Stop, *fleetv1.Work_Kill, *fleetv1.Work_Clear, *fleetv1.Work_StopOrphan,
		*fleetv1.Work_Sessions, *fleetv1.Work_End, *fleetv1.Work_Git, *fleetv1.Work_Command, *fleetv1.Work_File,
		*fleetv1.Work_GateLaunch, *fleetv1.Work_GateStop, *fleetv1.Work_GateClear, *fleetv1.Work_ExitRecord,
		*fleetv1.Work_KillLeftovers, *fleetv1.Work_ProcessAlive, *fleetv1.Work_HolderAlive, *fleetv1.Work_HostState,
		*fleetv1.Work_WakePane, *fleetv1.Work_DeclinePane:
		return true
	default:
		return false
	}
}

// hostRun is one host-work run that a Take stream started. cancel ends its run's ctx.
type hostRun struct {
	cancel context.CancelFunc
}

// hostRuns holds the host-work runs that one Take stream started, by the id of their Work. A Withdraw that names an id
// cancels its run, and the run is removed when it returns. A run returns on its own goroutine, so mu guards runs.
type hostRuns struct {
	mu   sync.Mutex
	runs map[string]*hostRun
}

// newHostRuns returns the hostRuns of a Take stream that has started no run.
func newHostRuns() *hostRuns {
	return &hostRuns{runs: map[string]*hostRun{}}
}

// start carries out work, a host-work item that the stream delivered, on its own goroutine. Its run's ctx is derived from
// streamCtx, so it ends with the stream, and it is kept by the id of work until the run returns. A Withdraw that names the
// id ends it too.
func (r *hostRuns) start(ctx, streamCtx context.Context, cfg Config, work *fleetv1.Work) {
	runCtx, cancel := context.WithCancel(streamCtx)
	run := &hostRun{cancel: cancel}
	id := work.GetId()
	r.mu.Lock()
	r.runs[id] = run
	r.mu.Unlock()
	go func() {
		defer r.finish(id, run)
		answerHostWork(ctx, runCtx, cfg, work)
	}()
}

// finish removes run from the runs that are kept by id, unless a later run took its id, and cancels its ctx, which releases
// the ctx once run has returned.
func (r *hostRuns) finish(id string, run *hostRun) {
	r.mu.Lock()
	if r.runs[id] == run {
		delete(r.runs, id)
	}
	r.mu.Unlock()
	run.cancel()
}

// withdraw ends the run of the host-work item that id names, which a Withdraw of the stream names. An id with no running run
// is logged at Info and ignored, since the run has already returned.
func (r *hostRuns) withdraw(ctx context.Context, cfg Config, id string) {
	r.mu.Lock()
	run := r.runs[id]
	r.mu.Unlock()
	if run == nil {
		cfg.Logger.InfoContext(ctx, "fleetagent: withdrawn host work is not running", "id", id)
		return
	}
	cfg.Logger.InfoContext(ctx, "fleetagent: withdrawing host work", "id", id)
	run.cancel()
}

// answerHostWork carries out work, a host-work item, on runCtx, and sends the Result it answers with through Report on ctx.
// runCtx ends with the Take stream that delivered the item, or with a Withdraw that names it. A run that ended before it
// answered sends no Result, and a run that finished on its own sends its Result on ctx, which is not ended with the run, so
// the Result reaches the controller. A Result that cannot be sent is logged and dropped. A host-work kind keeps no done
// file, so a later delivery of the item answers it again.
func answerHostWork(ctx, runCtx context.Context, cfg Config, work *fleetv1.Work) {
	id := work.GetId()
	cfg.Logger.InfoContext(ctx, "fleetagent: carrying out host work", "id", id)
	result := hostWorkResult(runCtx, cfg, work)
	if runCtx.Err() != nil {
		cfg.Logger.InfoContext(ctx, "fleetagent: host work stopped, no result sent", "id", id)
		return
	}
	result.Build = cfg.Build
	if err := sendResult(ctx, cfg, result); err != nil {
		cfg.Logger.WarnContext(ctx, "fleetagent: host-work result not sent", "id", id, "error", err)
	}
}

// hostWorkResult returns the Result that answers work through cfg.HostWork. A host with no HostWork answers it failed with
// code unimplemented, and its detail names the kind.
func hostWorkResult(ctx context.Context, cfg Config, work *fleetv1.Work) *fleetv1.Result {
	if cfg.HostWork == nil {
		return &fleetv1.Result{
			Id:   work.GetId(),
			Code: connect.CodeUnimplemented.String(),
			Detail: fmt.Sprintf(
				"fleetagent: work kind %s is not served: this host has no HostWork", node.KindName(work),
			),
		}
	}
	return cfg.HostWork.Answer(ctx, work)
}
