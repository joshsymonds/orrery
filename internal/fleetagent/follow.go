package fleetagent

import (
	"context"
	"fmt"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

// writeSettler is the part of a HostWork that keeps the write ids of its follows. SettleWrite names a write whose Result
// the controller has stored, so that the holder of the follow named follow forgets the write's id. A HostWork without
// it keeps no write ids, so no write is settled for it.
type writeSettler interface {
	SettleWrite(follow, write string)
}

// Compile-time check that the node Agent settles the writes of its follows.
var _ writeSettler = (*node.Agent)(nil)

// followResult runs work, a follow Work, through cfg.HostWork.Follow, with each push of the holder's stdout sent through
// outputPush. It returns the Result that settles the follow.
func followResult(ctx context.Context, cfg Config, work *fleetv1.Work) *fleetv1.Result {
	return cfg.HostWork.Follow(ctx, work, outputPush(cfg))
}

// outputPush returns the push that a follow sends each piece of a holder's stdout through. Each push goes to the
// controller as a Report whose body is the Output, and the ReportResponse of that Report is returned, so that its need
// and hold reach the follow's tender. A Report that fails returns its error.
func outputPush(cfg Config) func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error) {
	return func(ctx context.Context, out *fleetv1.Output) (*fleetv1.ReportResponse, error) {
		req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Output{Output: out}}
		resp, err := cfg.Fleet.Report(ctx, connect.NewRequest(req))
		if err != nil {
			return nil, fmt.Errorf("fleetagent: report output of follow %s: %w", out.GetFollow(), err)
		}
		return resp.Msg, nil
	}
}

// settleWrite tells the follow of the write Work that the write's Result has been reported, so that its holder forgets
// the write's id. It is called once the controller has stored that Result. It tells nothing when cfg.HostWork keeps no
// write ids.
func settleWrite(cfg Config, work *fleetv1.Work) {
	settler, ok := cfg.HostWork.(writeSettler)
	if !ok {
		return
	}
	write := work.GetWrite()
	settler.SettleWrite(write.GetFollow(), write.GetWriteId())
}
