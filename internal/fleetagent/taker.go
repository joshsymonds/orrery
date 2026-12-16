package fleetagent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/rpcretry"
)

// unitWatch is how often the agent checks the units of the installs that its open Take stream has started and not yet
// answered, while the stream waits for its next Work. It is counted on cfg.Clock.
const unitWatch = 10 * time.Second

// Take holds the controller's Take stream open for the host and carries out each Work the stream delivers. Each Work is
// recorded before it is carried out: its started file holds the Work, and each Result it yields is stored in its done file
// before it is sent through Report. The controller settles a Work by the Result that Report stores, and once Report returns
// without error the Work's records are removed. A Work whose done file holds a Result is answered with that Result, and is
// not carried out again. Before each Take stream opens, the agent sends every Result it has recorded, and it answers each
// started Work that the kind decides must not be carried out again with an INTERRUPTED Result (see restartClassOf). A
// Work of any other kind that was started and has no Result is carried out again when it is delivered again.
//
// An UpdateOrrery keeps its install's done file, which is empty until the install has a Result. A started install is
// checked on its unit every unitWatch while its stream stays open, and is answered as soon as its unit has ended, with no
// new delivery. An install that would start waits, unanswered and with no done file, while the unit of any started install
// is active or activating. Waiting installs start one at a time, in id order, on the unitWatch tick once no such unit is
// active or activating. A host-work run keeps its run for the process, and it is answered when its run ends, whether or
// not a stream is open then. A stream that breaks, and an attempt that fails to answer a Work or send a recorded Result,
// is followed by a new stream after the RPC retry delay on cfg.Clock, with no count of tries. Take returns nil when ctx ends,
// once each host-work run has settled its item. It returns an error at once when cfg has no state directory, since the
// records would then be kept in the working directory.
func Take(ctx context.Context, cfg Config) error {
	if cfg.StateDir == "" {
		return errors.New("fleetagent: take: no state directory keeps the work the host has done")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	run := newRunner(cfg)
	runs := newHostRuns()
	defer runs.wait()
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	var delay time.Duration
	for {
		started := cfg.Now()
		err := takeStream(ctx, cfg, run, runs)
		if ctx.Err() != nil {
			return nil
		}
		// A long-lived attempt already spaced out reconnects by the full backoff.
		if cfg.Now().Sub(started) >= rpcretry.MaxBackoff {
			delay = 0
		}
		delay = rpcretry.NextBackoff(delay)
		cfg.Logger.WarnContext(ctx, "fleetagent: take stream ended", "error", err, "retry_in", delay)
		select {
		case <-ctx.Done():
			return nil
		case <-cfg.Clock.After(delay):
		}
	}
}

// takeStream resends recorded results before accepting new work. Folder checks
// can pass unrelated work. Other deliveries keep their order, including a
// launch and its cancellation. Host runs outlive the stream.
func takeStream(ctx context.Context, cfg Config, run *runner, runs *hostRuns) error {
	if err := recoverRecords(cfg, runs); err != nil {
		return err
	}
	if err := resendRecords(ctx, cfg, runs); err != nil {
		return err
	}
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := cfg.Fleet.Take(streamCtx, connect.NewRequest(&fleetv1.TakeRequest{}))
	if err != nil {
		return fmt.Errorf("fleetagent: open the take stream: %w", err)
	}
	recv := receiveStream(streamCtx, stream, func(work *fleetv1.Work) error {
		return answerDelivered(streamCtx, cfg, run, runs, work, nil, nil)
	})
	defer func() {
		cancel()
		recv.halt()
		if closeErr := stream.Close(); closeErr != nil {
			cfg.Logger.DebugContext(ctx, "fleetagent: close the take stream", "error", closeErr)
		}
	}()
	return serveWorks(ctx, cfg, run, runs, recv)
}

// streamReceiver hands ordered deliveries to serveWorks. Both the reader and
// the folder checks stop before the next stream can recover their records.
type streamReceiver struct {
	works    chan *fleetv1.Work
	readDone chan struct{}
	finished chan struct{}
	err      error
}

func receiveStream(ctx context.Context, stream *connect.ServerStreamForClient[fleetv1.TakeResponse],
	check func(*fleetv1.Work) error,
) *streamReceiver {
	recv := &streamReceiver{
		works:    make(chan *fleetv1.Work),
		readDone: make(chan struct{}),
		finished: make(chan struct{}),
	}
	incoming := make(chan *fleetv1.Work)
	go func() {
		defer close(recv.readDone)
		defer close(incoming)
		for stream.Receive() {
			select {
			case incoming <- stream.Msg().GetWork():
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		defer close(recv.finished)
		recv.err = routeWorks(ctx, incoming, recv.works, check)
		if recv.err == nil && ctx.Err() == nil {
			recv.err = stream.Err()
		}
	}()
	return recv
}

// routeWorks checks folders independently of the ordered worker, which can
// block on a previous Report. Only the reader of this stream handles these
// checks, so a redelivery still observes the previous check's records.
func routeWorks(ctx context.Context, incoming <-chan *fleetv1.Work, ordered chan<- *fleetv1.Work,
	check func(*fleetv1.Work) error,
) error {
	var pending []*fleetv1.Work
	for incoming != nil || len(pending) != 0 {
		var send chan<- *fleetv1.Work
		var next *fleetv1.Work
		if len(pending) != 0 {
			send, next = ordered, pending[0]
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("route host work: %w", ctx.Err())
		case work, ok := <-incoming:
			switch {
			case !ok:
				incoming = nil
			case work.GetCheckFolder() != nil:
				if err := check(work); err != nil {
					return err
				}
			default:
				pending = append(pending, work)
			}
		case send <- next:
			pending[0] = nil
			pending = pending[1:]
		}
	}
	return nil
}

// halt waits for both goroutines after the caller cancels the stream.
func (r *streamReceiver) halt() {
	<-r.readDone
	<-r.finished
}

// serveWorks answers the Works that recv delivers, in order, and checks the units of the installs they started every
// unitWatch on cfg.Clock while any is pending. An install that must wait for another to end is held in waiting, and
// startNext starts it. A host-work item runs on a ctx derived from ctx, the Take's, so it outlives the stream, and a cancel
// that the stream delivers ends its run. Every other Work runs on ctx. It returns once the stream has ended, or with the
// error that ended it.
func serveWorks(ctx context.Context, cfg Config, run *runner, runs *hostRuns, recv *streamReceiver) error {
	// started holds the Works this stream delivered whose installs have started and have no Result yet, by id. waiting
	// holds the Works whose installs are delivered and have not started, by id. tick fires the next check, and is nil
	// while nothing is pending.
	started := map[string]*fleetv1.Work{}
	waiting := map[string]*fleetv1.Work{}
	var tick <-chan time.Time
	for {
		select {
		case work := <-recv.works:
			if err := answerDelivered(ctx, cfg, run, runs, work, started, waiting); err != nil {
				return err
			}
		case <-tick:
			tick = nil
			if err := checkUnits(ctx, cfg, run, runs, started); err != nil {
				return err
			}
		case <-recv.finished:
			if recv.err != nil {
				return fmt.Errorf("fleetagent: take stream: %w", recv.err)
			}
			return nil
		}
		if err := startNext(ctx, cfg, run, runs, started, waiting); err != nil {
			return err
		}
		if tick == nil && (len(started) > 0 || len(waiting) > 0) {
			tick = cfg.Clock.After(unitWatch)
		}
	}
}

// answerDelivered answers work, which the stream delivered. A Work whose id names no record is declined: it is answered with a
// failed Result and keeps no record. A Work whose done file holds a Result is answered with that Result, as it was recorded.
// A host-work item whose run is live is joined to that run, which settles it. A write at or below the highest write of its
// follow that the agent has settled is answered failed and not carried out again (see hostRuns.settledWrite). Otherwise the
// Work starts by its kind: a cancel settles the item it names through runs.cancel, a host-work kind starts its run, and a
// watch starts on its own goroutine. Each of those keeps its own records and answers on its own. Any other Work is
// carried out by takeWork, and it is recorded in started when its install has started and yields no Result yet, and removed
// from started otherwise. An install that work starts when it is carried out waits in waiting, for startNext.
func answerDelivered(
	ctx context.Context, cfg Config, run *runner, runs *hostRuns, work *fleetv1.Work,
	started, waiting map[string]*fleetv1.Work,
) error {
	if err := recordable(work); err != nil {
		// A newer controller can send a Work this build cannot carry out, under an id it cannot store: a kind added after
		// this build, under a host-work id. The Work fails on its own and the stream goes on, so the controller's other
		// work still reaches this host.
		return sendResult(ctx, cfg, &fleetv1.Result{
			Id:         work.GetId(),
			Build:      cfg.Build,
			ResultCode: fleetv1.ResultCode_RESULT_CODE_UNIMPLEMENTED,
			Detail: fmt.Sprintf(
				"this build cannot carry out work %s (kind %T, build %s): %v",
				work.GetId(), work.GetKind(), cfg.Build, err,
			),
		})
	}
	id := work.GetId()
	prior, err := doneOf(cfg.StateDir, id)
	if err != nil {
		return err
	}
	if prior.result != nil {
		return sendRecorded(ctx, cfg, runs, id, prior.result)
	}
	if handled, joinErr := joinOrAnswerSettled(ctx, cfg, runs, work); handled || joinErr != nil {
		return joinErr
	}
	switch {
	case isCancel(work):
		return answerCancel(ctx, cfg, runs, work)
	case isHostWork(work):
		return runs.start(ctx, cfg, work)
	}
	if _, ok := work.GetKind().(*fleetv1.Work_WatchConversation); ok {
		return run.watch(ctx, cfg, runs, work)
	}
	if !prior.started && waitsForInstall(cfg, work) {
		waiting[id] = work
		return nil
	}
	unanswered, err := takeWork(ctx, cfg, run, runs, work, prior.started)
	if err != nil {
		return err
	}
	if unanswered && isUpdate(work) {
		started[id] = work
	} else {
		delete(started, id)
	}
	return nil
}

// joinOrAnswerSettled handles a delivered Work that needs no run of its own. A write whose write id has had its Result reported for
// its follow is answered ok as a duplicate and is not carried out again (see hostRuns.settledWrite): its holder may have forgotten
// the id, so carrying it out again would apply the write a second time, whichever item carries it. A copy that the controller
// resends after a restart is then stored as settled, since the write it copies is applied. This is checked before the live run,
// since a run that has reported its write's Result stays live until it ends, a moment after its records are removed; a copy
// delivered in that moment would join a run that answers nothing. A host-work item whose run is live is otherwise joined to that
// run, which settles it. A host-work item, or a cancel, whose Result the controller has stored is acked (see hostRuns.isAcked): the
// controller settled it and ignores a second Result for it, so the copy is answered with the already-settled Result (see
// settledResult) and is not carried out again. The copy still needs that answer, since a Work the controller delivered is
// complete only once it is answered. A Take may deliver an item it claimed before the Result was stored (see Keeper.Take), and
// carrying out a follow again would start a second tender on its holder, which cuts the tender that runs. It reports whether the
// Work was handled here.
func joinOrAnswerSettled(ctx context.Context, cfg Config, runs *hostRuns, work *fleetv1.Work) (bool, error) {
	id := work.GetId()
	write := work.GetWrite()
	if write != nil && runs.settledWrite(write.GetFollow(), write.GetWriteId()) {
		cfg.Logger.InfoContext(ctx, "fleetagent: write applied already, not carried out again", "id", id)
		return true, sendResult(ctx, cfg, &fleetv1.Result{
			Id:     id,
			Ok:     true,
			Build:  cfg.Build,
			Answer: &fleetv1.Result_Write{Write: &fleetv1.WriteAnswer{Duplicate: true}},
		})
	}
	if !isHostWork(work) && !isCancel(work) {
		return false, nil
	}
	if runs.live(id) {
		cfg.Logger.InfoContext(ctx, "fleetagent: host work is already running", "id", id)
		return true, nil
	}
	if runs.isAcked(id) {
		cfg.Logger.InfoContext(ctx, "fleetagent: host work was settled already, not carried out again", "id", id)
		return true, sendResult(ctx, cfg, settledResult(id, cfg.Build))
	}
	return false, nil
}

// answerCancel answers the cancel Work, which names a host-work item. The cancel is recorded as started, and runs.cancel settles
// the item it names. The cancel is then answered ok, and its Result is recorded before it is sent.
func answerCancel(ctx context.Context, cfg Config, runs *hostRuns, work *fleetv1.Work) error {
	if err := writeStarted(cfg.StateDir, work); err != nil {
		return err
	}
	if err := runs.cancel(ctx, cfg, work.GetCancel().GetWork()); err != nil {
		return err
	}
	_, err := settle(ctx, cfg, runs, work.GetId(), okResult(work.GetId(), cfg.Build))
	return err
}

// startNext starts the install of the waiting Work with the lowest id, once no started install's unit is active or
// activating. The units are read only here, when an install is about to start, and while one is running nothing
// starts. One install starts at a time, so the next waits for a later call, which comes on the next unitWatch tick or
// delivery. An install that starts is recorded in started, and is checked on its unit until it has ended.
func startNext(
	ctx context.Context, cfg Config, run *runner, runs *hostRuns, started, waiting map[string]*fleetv1.Work,
) error {
	if len(waiting) == 0 {
		return nil
	}
	id, err := lowestID(waiting)
	if err != nil {
		return err
	}
	running, err := installRunning(ctx, cfg)
	if err != nil {
		return err
	}
	if running {
		return nil
	}
	work := waiting[id]
	delete(waiting, id)
	cfg.Logger.InfoContext(ctx, "fleetagent: carrying out work", "id", id)
	unanswered, err := settleWork(ctx, cfg, run, runs, work, false)
	if err != nil {
		return err
	}
	if unanswered {
		started[id] = work
	}
	return nil
}

// lowestID returns the lowest id of the Works in waiting. Ids are decimal numbers, so they are compared as numbers.
func lowestID(waiting map[string]*fleetv1.Work) (string, error) {
	lowest, lowestN := "", int64(0)
	for id := range waiting {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil {
			return "", fmt.Errorf("fleetagent: work id %q is not a decimal id: %w", id, err)
		}
		if lowest == "" || n < lowestN {
			lowest, lowestN = id, n
		}
	}
	return lowest, nil
}

// checkUnits checks the unit of each started Work, whose install has started. A Work whose unit has stopped running is
// answered and stored as settleWork answers one, and is removed from started. A Work whose unit still runs stays
// started. A unit that cannot be read is returned as an error, which ends the stream.
func checkUnits(ctx context.Context, cfg Config, run *runner, runs *hostRuns, started map[string]*fleetv1.Work) error {
	for id, work := range started {
		unanswered, err := answerWork(ctx, cfg, run, runs, work, true)
		if err != nil {
			return err
		}
		if !unanswered {
			delete(started, id)
		}
	}
	return nil
}

// takeWork carries out one Work that a Take stream delivered, which is not answered from its records. It returns whether the
// Work is still unanswered, which is so when its install has started and yields no Result yet. A Work that cannot be answered
// is returned as an error, which ends the stream, so the controller sends the Work again on the next one.
func takeWork(
	ctx context.Context, cfg Config, run *runner, runs *hostRuns, work *fleetv1.Work, started bool,
) (bool, error) {
	cfg.Logger.InfoContext(ctx, "fleetagent: carrying out work", "id", work.GetId())
	return settleWork(ctx, cfg, run, runs, work, started)
}

// settleWork records work as started, then carries it out and settles the Result it yields. started is whether the
// Work's done file marks an install that has started. It returns whether the Work is still unanswered.
func settleWork(
	ctx context.Context, cfg Config, run *runner, runs *hostRuns, work *fleetv1.Work, started bool,
) (bool, error) {
	if err := writeStarted(cfg.StateDir, work); err != nil {
		return false, err
	}
	return answerWork(ctx, cfg, run, runs, work, started)
}

// answerWork carries out work, whose started file is already written, and settles the Result it yields. started is whether
// the Work's done file marks an install that has started. It returns whether the Work is still unanswered: which is so when
// it yields no Result yet, or when ctx has ended before it did.
func answerWork(
	ctx context.Context, cfg Config, run *runner, runs *hostRuns, work *fleetv1.Work, started bool,
) (bool, error) {
	id := work.GetId()
	path, err := donePath(cfg.StateDir, id)
	if err != nil {
		return false, err
	}
	result, answered, err := carryOut(ctx, cfg, run, work, path, started)
	if err != nil {
		return false, err
	}
	if !answered {
		return true, nil
	}
	sent, err := settle(ctx, cfg, runs, id, result)
	return !sent, err
}

// carryOut carries out one Work whose done file is at path. It returns the Result the Work answers with, which names
// the Work's id and the build this host runs, and whether the Work is answered at all: a Work that yields no Result yet
// is not answered. started is whether the done file marks an install that has started. A pane call goes through the
// host's Panes handler, which run holds, and a check_folder resolves against the host's roots. A kind of Work that the
// host does not know answers a failed Result naming the Work's id and this build.
func carryOut(
	ctx context.Context, cfg Config, run *runner, work *fleetv1.Work, path string, started bool,
) (*fleetv1.Result, bool, error) {
	id := work.GetId()
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_UpdateOrrery:
		return updateOrrery(ctx, cfg, id, kind.UpdateOrrery, path, started)
	case *fleetv1.Work_CheckFolder:
		return checkFolderResult(id, cfg.Build, cfg.Roots, kind.CheckFolder.GetDir()), true, nil
	case *fleetv1.Work_Screen:
		return callPane(ctx, cfg, run, id, kind.Screen, orreryv1connect.PanesClient.Screen, setScreen), true, nil
	case *fleetv1.Work_Conversation:
		return callPane(ctx, cfg, run, id, kind.Conversation, orreryv1connect.PanesClient.Conversation,
			setConversation), true, nil
	case *fleetv1.Work_SendText:
		return callPane(ctx, cfg, run, id, kind.SendText, orreryv1connect.PanesClient.SendText, setSendText), true, nil
	case *fleetv1.Work_SendKeys:
		return callPane(ctx, cfg, run, id, kind.SendKeys, orreryv1connect.PanesClient.SendKeys, setSendKeys), true, nil
	case *fleetv1.Work_MarkSeen:
		return callPane(ctx, cfg, run, id, kind.MarkSeen, orreryv1connect.PanesClient.MarkSeen, setMarkSeen), true, nil
	case *fleetv1.Work_Rename:
		return callPane(ctx, cfg, run, id, kind.Rename, orreryv1connect.PanesClient.Rename, setRename), true, nil
	case *fleetv1.Work_PullQueued:
		return callPane(ctx, cfg, run, id, kind.PullQueued, orreryv1connect.PanesClient.PullQueued, setPullQueued),
			true, nil
	case *fleetv1.Work_Older:
		return run.older(ctx, cfg, id, work.GetOlder()), true, nil
	default:
		result := &fleetv1.Result{
			Id:         id,
			Build:      cfg.Build,
			ResultCode: fleetv1.ResultCode_RESULT_CODE_UNKNOWN,
			Detail:     fmt.Sprintf("work %s is of a kind not known to this host, build %s", id, cfg.Build),
		}
		return result, true, nil
	}
}

// sendResult reports result through Report, which settles the Work it names on the controller.
func sendResult(ctx context.Context, cfg Config, result *fleetv1.Result) error {
	req := &fleetv1.ReportRequest{Body: &fleetv1.ReportRequest_Result{Result: result}}
	if _, err := cfg.Fleet.Report(ctx, connect.NewRequest(req)); err != nil {
		return fmt.Errorf("fleetagent: report the result of work %s: %w", result.GetId(), err)
	}
	return nil
}
