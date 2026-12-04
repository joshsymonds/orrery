package fleetagent

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"sync"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

// HostWork is the host's side of the host-work kinds of Work. Answer runs every kind except attach, gate_attach, gone
// and follow, and returns the Result the Work answers with. Link runs those three over the holder link: it returns a
// failed Result without dialing when the link cannot start, and otherwise it dials with dial, runs the splice on its own
// goroutine, and returns the ok Result, which for gone carries the exit record. Follow runs a follow, and its Result
// settles the follow.
type HostWork interface {
	// Answer runs work, a Work of a kind other than attach, gate_attach, gone and follow, and returns its Result.
	Answer(ctx context.Context, work *fleetv1.Work) *fleetv1.Result
	// Link runs work, a Work of kind attach, gate_attach or gone, over the connection dial returns.
	Link(ctx context.Context, work *fleetv1.Work, dial func(context.Context) (net.Conn, error)) *fleetv1.Result
	// Follow runs work, a Work of kind follow, until the follow settles, and returns its Result. Each push of the holder's
	// stdout goes to push, which returns the ReportResponse of the report that carried it.
	Follow(
		ctx context.Context, work *fleetv1.Work,
		push func(context.Context, *fleetv1.Output) (*fleetv1.ReportResponse, error),
	) *fleetv1.Result
}

// Compile-time check that the node Agent is the HostWork of its host.
var _ HostWork = (*node.Agent)(nil)

// isHostWork reports whether work is one of the kinds that Config.HostWork answers: those from launch on, except attach,
// gate_attach and gone, which Link runs, and the follow, write and cursor kinds.
func isHostWork(work *fleetv1.Work) bool {
	switch work.GetKind().(type) {
	case *fleetv1.Work_Launch, *fleetv1.Work_Stop, *fleetv1.Work_Kill, *fleetv1.Work_Clear, *fleetv1.Work_StopOrphan,
		*fleetv1.Work_Sessions, *fleetv1.Work_End, *fleetv1.Work_Git, *fleetv1.Work_Command, *fleetv1.Work_File,
		*fleetv1.Work_GateLaunch, *fleetv1.Work_GateStop, *fleetv1.Work_GateClear, *fleetv1.Work_ExitRecord,
		*fleetv1.Work_KillLeftovers, *fleetv1.Work_ProcessAlive, *fleetv1.Work_HolderAlive, *fleetv1.Work_WakePane,
		*fleetv1.Work_DeclinePane, *fleetv1.Work_Follow, *fleetv1.Work_Write, *fleetv1.Work_Cursor:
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
// items that are live, by the id of their Work: a run that is carried out, and one whose Result is being reported. given
// holds, by id, the Result that has been reported for each item whose run has ended, so a copy of the item delivered again is
// answered with that Result and never carried out again (see givenResult). settled holds, by follow, the highest id of a write
// whose Result has been reported for that follow, so a write delivered again at or below it is not carried out again (see
// settledWrite). A run returns on its own goroutine, so mu guards the maps and the fields of each hostRun. wg counts the runs,
// so that Take returns only once each has settled its item.
type hostRuns struct {
	mu      sync.Mutex
	runs    map[string]*hostRun
	given   map[string]*fleetv1.Result
	settled map[string]int64
	wg      sync.WaitGroup
}

// newHostRuns returns the hostRuns of a node process that has carried out no host work.
func newHostRuns() *hostRuns {
	return &hostRuns{runs: map[string]*hostRun{}, given: map[string]*fleetv1.Result{}, settled: map[string]int64{}}
}

// live reports whether the item id has a live run.
func (r *hostRuns) live(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs[id] != nil
}

// givenResult returns the Result that the item id was given, or nil when its run has not reported one. Its Result is what the
// controller stored, so a copy of the item that is delivered again is answered with it.
func (r *hostRuns) givenResult(id string) *fleetv1.Result {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.given[id]
}

// settledWrite reports whether the write Work id, of the follow named follow, is at or below the highest write of that follow
// whose Result has been reported. The host makes the writes of one follow one at a time, each after the Result of the one before
// it, and the controller stores each Work in id order. So a copy of a write at or below that id is delivered before the agent can
// see a write that was queued after the settled one, and the agent answers it rather than carrying it out again. A follow with no
// settled write has none, so nothing is answered that way.
func (r *hostRuns) settledWrite(follow, id string) bool {
	writeNum, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	highest, ok := r.settled[follow]
	return ok && writeNum <= highest
}

// raiseSettled raises the settled mark of follow to the write id, the Work id of a write whose Result the controller has stored,
// so that a copy of that write at or below id is answered and not carried out again. A mark only rises: a write below it leaves it
// as it is. settleRecordedWrite calls it once the Result is sent, before it tells the follow's holder to forget the write, so a
// write is never forgotten by the holder without its mark.
func (r *hostRuns) raiseSettled(follow, id string) {
	writeNum, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if highest, ok := r.settled[follow]; !ok || writeNum > highest {
		r.settled[follow] = writeNum
	}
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
		r.end(id, nil)
	case !sent:
		cfg.Logger.InfoContext(ctx, "fleetagent: host work stopped, no result sent", "id", id)
		r.end(id, nil)
	default:
		if run.followRun {
			r.forgetFollow(id)
		}
		if cfg.AfterSettle != nil {
			cfg.AfterSettle(work)
		}
		r.end(id, result)
	}
}

// end removes the live run of the item id. result is the Result the item was given, which is recorded in given, or nil when
// the item was not given one.
func (r *hostRuns) end(id string, result *fleetv1.Result) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.runs, id)
	if result != nil {
		r.given[id] = result
	}
}

// cancel settles the item that a cancel Work names, id, as the controller cancelled it. A live run is stopped, and its finish
// settles the item canceled. A run whose Answer has returned has its Result on its way, and an item that has been given its
// Result is settled already, so neither is answered again. An item whose Result its records hold is answered when that Result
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
	given := r.given[id]
	r.mu.Unlock()
	if given != nil {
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
	sent, err := settle(ctx, cfg, r, id, result)
	if err != nil || !sent {
		r.end(id, nil)
		return err
	}
	r.end(id, result)
	return nil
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
