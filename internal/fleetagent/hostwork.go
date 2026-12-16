package fleetagent

import (
	"context"
	"fmt"
	"sync"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

// HostWork is the host's side of the host-work kinds of Work. Answer runs every kind except follow, and returns the Result
// the Work answers with. Follow runs a follow, and its Result settles the follow.
type HostWork interface {
	// Answer runs work, a Work of a kind other than follow, and returns its Result.
	Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result
	// Follow runs work, a Work of kind follow, until the follow settles, and returns its Result. Each push of the holder's
	// stdout goes to push, which returns the ReportResponse of the report that carried it.
	Follow(
		ctx context.Context, work *fleetv1.Work,
		push func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error),
	) *fleetv1.Result
}

// Compile-time check that the node Agent is the HostWork of its host.
var _ HostWork = (*node.Agent)(nil)

// isHostWork reports whether work is one of the kinds that Config.HostWork answers: those from launch on, including the
// follow, write and cursor kinds.
func isHostWork(work *fleetv1.Work) bool {
	switch work.GetKind().(type) {
	case *fleetv1.Work_Launch, *fleetv1.Work_Stop, *fleetv1.Work_Kill, *fleetv1.Work_Clear, *fleetv1.Work_StopOrphan,
		*fleetv1.Work_Sessions, *fleetv1.Work_Git, *fleetv1.Work_Command, *fleetv1.Work_File,
		*fleetv1.Work_GateLaunch, *fleetv1.Work_GateStop, *fleetv1.Work_GateClear, *fleetv1.Work_ExitRecord,
		*fleetv1.Work_KillLeftovers, *fleetv1.Work_ProcessAlive, *fleetv1.Work_HolderAlive, *fleetv1.Work_WakePane,
		*fleetv1.Work_DeclinePane, *fleetv1.Work_Follow, *fleetv1.Work_Write, *fleetv1.Work_Cursor,
		*fleetv1.Work_OpenPane, *fleetv1.Work_AgentFolder:
		return true
	default:
		return false
	}
}

// hostRun is one host-work run that the node carries out. cancel ends its run's ctx. canceled is whether a cancel Work named
// the item while the run was live. returned is whether the run's Answer has returned, so that the Result it settles the
// item with is on its way and no cancel may settle the item again. followRun is whether the run is a follow.
type hostRun struct {
	cancel    context.CancelFunc
	canceled  bool
	returned  bool
	followRun bool
}

// hostRuns holds the host-work items of the node process, which every Take stream of the process shares. runs holds the
// items that are live, by the id of their Work: a run that is carried out, and one whose Result is being reported. acked holds
// the ids of the Works whose Result the controller has stored (see ackedIDs). A copy of such a Work is answered as already
// settled and is not carried out again, since the controller settled it (see isAcked).
// settled holds, by follow, the write ids of the writes whose Result has been reported for that follow, so a copy of such a
// write, under any item, is answered as a duplicate and not carried out again (see settledWrite). A run returns on its own
// goroutine, so mu guards the maps and the fields of each hostRun. wg counts the runs, so that Take returns only once each has
// settled its item.
type hostRuns struct {
	mu      sync.Mutex
	runs    map[string]*hostRun
	acked   *ackedIDs
	settled map[string]map[string]bool
	wg      sync.WaitGroup
}

// newHostRuns returns the hostRuns of a node process that has carried out no host work.
func newHostRuns() *hostRuns {
	return &hostRuns{
		runs:    map[string]*hostRun{},
		acked:   newAckedIDs(),
		settled: map[string]map[string]bool{},
	}
}

// live reports whether the item id has a live run.
func (r *hostRuns) live(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs[id] != nil
}

// isAcked reports whether the controller has stored the Result of the Work id. Such a Work is settled on the controller, which
// ignores a second Result for it, so a copy of it that is delivered is answered already settled (see settledResult) and runs
// nothing.
func (r *hostRuns) isAcked(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.acked.has(id)
}

// ack records that the controller has stored the Result of the Work id. sendRecorded calls it once Report returns without
// error, and nothing else does, so an id is never acknowledged before the controller has its Result.
func (r *hostRuns) ack(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.acked.add(id)
}

// settledWrite reports whether the write id of the follow named follow has had its Result reported. A write id is the controller's
// id of a write, and it is the same on every Work that carries the write, so a copy of a settled write under a later item is
// answered and not carried out again. Its holder may have forgotten the id by then (see settleRecordedWrite), so carrying the copy
// out would apply the write a second time. A follow with no settled write has none, so nothing is answered that way.
func (r *hostRuns) settledWrite(follow, writeID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.settled[follow][writeID]
}

// raiseSettled records that the write writeID of the follow named follow has had its Result stored, so that a copy of it is
// answered and not carried out again (see settledWrite). settleRecordedWrite calls it once the Result is sent, before it tells the
// follow's holder to forget the write, so a write is never forgotten by the holder without its mark.
func (r *hostRuns) raiseSettled(follow, writeID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.settled[follow] == nil {
		r.settled[follow] = map[string]bool{}
	}
	r.settled[follow][writeID] = true
}

// forgetFollow drops the settled mark of the follow that the follow run of the item id ran. A follow that has ended has no tender
// to write to, so a write to it is not applied, and its mark goes with it.
func (r *hostRuns) forgetFollow(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.settled, id)
}

// wait returns once every run that start has begun has settled its item.
func (r *hostRuns) wait() {
	r.wg.Wait()
}

// start records work, a host-work item that a Take stream delivered, as started, and carries it out on its own goroutine. The
// run's ctx derives from ctx, the Take's, so the run goes on past the stream that delivered it, and it ends only with a cancel
// that names the item or with the Take. The caller has checked that the item has no live run.
func (r *hostRuns) start(ctx context.Context, cfg Config, work *fleetv1.Work) error {
	id := work.GetId()
	if err := writeStarted(cfg.StateDir, work); err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	run := &hostRun{cancel: cancel}
	_, run.followRun = work.GetKind().(*fleetv1.Work_Follow)
	r.mu.Lock()
	r.runs[id] = run
	r.mu.Unlock()
	cfg.Logger.InfoContext(ctx, "fleetagent: carrying out host work", "id", id)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer cancel()
		r.finish(ctx, cfg, work, run, hostWorkResult(runCtx, cfg, work))
	}()
	return nil
}

// finish settles the run of the work's item, whose Answer returned result. A cancel that named the item while the run was live
// settles it canceled, whatever the Answer returned. Otherwise result is the Result of the item, and it is stored and sent as
// settle does, on ctx, the Take's, so it reaches the controller on whichever stream is open then. When the Take ended first,
// nothing is stored or sent: the item stays unanswered, and the controller sends it again to the next Take. A Result that
// cannot be sent is logged, and the item's records stay for the next Take to send. A write's follow mark is raised by settle,
// with the write's settlement; a follow run's settlement drops its follow's mark here. Once the Result is sent and its records
// are removed, cfg.AfterSettle, when it is set, is called before the run ends.
func (r *hostRuns) finish(ctx context.Context, cfg Config, work *fleetv1.Work, run *hostRun, result *fleetv1.Result) {
	id := work.GetId()
	r.mu.Lock()
	run.returned = true
	canceled := run.canceled
	r.mu.Unlock()
	if canceled {
		result = canceledResult(id)
	}
	result.Build = cfg.Build
	sent, err := settle(ctx, cfg, r, id, result)
	switch {
	case err != nil:
		cfg.Logger.WarnContext(ctx, "fleetagent: host-work result not sent", "id", id, "error", err)
		r.end(id)
	case !sent:
		cfg.Logger.InfoContext(ctx, "fleetagent: host work stopped, no result sent", "id", id)
		r.end(id)
	default:
		if run.followRun {
			r.forgetFollow(id)
		}
		if cfg.AfterSettle != nil {
			cfg.AfterSettle(work)
		}
		r.end(id)
	}
}

// end removes the live run of the item id. The item's Result is kept by no run: once the controller has stored it, its id is
// acked (see sendRecorded), and a Result that was not stored is kept by its done file, so nothing is held here.
func (r *hostRuns) end(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, id)
}

// cancel settles the item that a cancel Work names, id, as the controller cancelled it. A live run is stopped, and its finish
// settles the item canceled. A run whose Answer has returned has its Result on its way, and an item whose Result the controller
// has stored is acked, so neither is answered again. An item whose Result its records hold is answered when that Result
// is sent. Any other item is one the node has not run, and it is answered canceled here, through settle on ctx. While that
// Result is sent, a Work delivered for the item joins the placeholder run, as it would join a live run, and starts nothing. A
// Result that cannot be sent is returned, and the item is answered again when the controller sends the cancel again.
func (r *hostRuns) cancel(ctx context.Context, cfg Config, id string) error {
	r.mu.Lock()
	if run := r.runs[id]; run != nil {
		if !run.returned {
			run.canceled = true
			run.cancel()
		}
		r.mu.Unlock()
		return nil
	}
	acked := r.acked.has(id)
	r.mu.Unlock()
	if acked {
		return nil
	}
	prior, err := doneOf(cfg.StateDir, id)
	if err != nil {
		return err
	}
	if prior.result != nil {
		return nil
	}
	r.mu.Lock()
	r.runs[id] = &hostRun{returned: true}
	r.mu.Unlock()
	result := canceledResult(id)
	result.Build = cfg.Build
	_, err = settle(ctx, cfg, r, id, result)
	r.end(id)
	return err
}

// settledResult returns the Result that answers a copy of the host-work item id, delivered after the controller stored the
// item's Result. Nothing is carried out for the copy, and the controller ignores a second Result for an item it has settled, so
// the answer is not ok, its result_code is already exists, and it carries no answer of its own. It sends none of the Result
// that was stored.
func settledResult(id, build string) *fleetv1.Result {
	return &fleetv1.Result{
		Id:         id,
		Build:      build,
		ResultCode: fleetv1.ResultCode_RESULT_CODE_ALREADY_EXISTS,
		Detail:     fmt.Sprintf("fleetagent: work %s was settled already, so it was not carried out again", id),
	}
}

// canceledResult returns the Result that answers the host-work item id as the controller cancelled it. It is not ok, its
// result_code is canceled, and its detail says the controller cancelled it.
func canceledResult(id string) *fleetv1.Result {
	return &fleetv1.Result{
		Id:         id,
		ResultCode: fleetv1.ResultCode_RESULT_CODE_CANCELED,
		Detail:     fmt.Sprintf("fleetagent: the controller cancelled work %s", id),
	}
}

// hostWorkResult returns the Result that answers work through cfg.HostWork: a follow runs through its Follow, and every
// other kind through its Answer. A host with no HostWork answers it failed with result_code unimplemented, and its detail
// names the kind.
func hostWorkResult(ctx context.Context, cfg Config, work *fleetv1.Work) *fleetv1.Result {
	if cfg.HostWork == nil {
		return &fleetv1.Result{
			Id:         work.GetId(),
			ResultCode: fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED,
			Detail: fmt.Sprintf(
				"fleetagent: work kind %s is not served: this host has no HostWork", node.KindName(work),
			),
		}
	}
	if _, ok := work.GetKind().(*fleetv1.Work_Follow); ok {
		return followResult(ctx, cfg, work)
	}
	return cfg.HostWork.Answer(ctx, work)
}
