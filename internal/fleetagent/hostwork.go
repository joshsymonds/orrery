package fleetagent

import (
	"context"
	"fmt"
	"net"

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

// answerHostWork answers work, a host-work item, and sends the Result it answers with through Report. It runs on its own
// goroutine, so a long git, command or end does not hold the Take stream. A Result that cannot be sent is logged and
// dropped. A host-work kind keeps no done file, so a later delivery of the item answers it again.
func answerHostWork(ctx context.Context, cfg Config, work *fleetv1.Work) {
	id := work.GetId()
	cfg.Logger.InfoContext(ctx, "fleetagent: carrying out host work", "id", id)
	result := hostWorkResult(ctx, cfg, work)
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
