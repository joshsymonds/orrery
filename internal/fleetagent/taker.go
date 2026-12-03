package fleetagent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

// reconnectWait is how long the agent waits after its Take stream breaks before it opens a new one.
const reconnectWait = 5 * time.Second

// unitWatch is how often the agent checks the units of the installs that its open Take stream has started and not yet
// answered, while the stream waits for its next Work. It is counted on cfg.Clock.
const unitWatch = 10 * time.Second

// doneDir is the directory under Config.StateDir that holds one file per UpdateOrrery and send Work the agent has
// answered, or has started an install for. A file that holds a Result is the Result the agent answered with, as proto
// bytes. An empty file marks an UpdateOrrery whose install has started and which has no Result yet.
const doneDir = "fleet/done"

// Take holds the controller's Take stream open for the host and carries out each Work the stream delivers. A Work whose
// done file holds a Result is answered with that Result, and nothing is carried out. Any other Work is carried out. A
// Result it yields is stored in its done file before it is sent, and the Result is sent through Report, which settles
// the Work on the controller. Only an UpdateOrrery and a send keep a done file: a read, a watch or a folder check is
// carried out again when it is delivered again. A watch runs on its own goroutine, so the stream goes on past it, and so
// does each host-work kind, which keeps no done file. A started install that yields no Result yet is checked on its
// unit every unitWatch while its stream stays open, and is answered as soon as its unit has ended, with no new delivery.
// An install that would start waits, unanswered and with no done file, while the unit of any started install is active
// or activating. Waiting installs start one at a time, in id order, on the unitWatch tick once no such unit is active or
// activating. A stream that breaks, and an attempt that fails to answer a Work, is followed by a new stream after
// reconnectWait on cfg.Clock, with no count of tries, so a Work the controller sends again is answered again. Take
// returns nil when ctx ends. It returns an error at once when cfg has no state directory, since the done files would
// then be kept in the working directory.
func Take(ctx context.Context, cfg Config) error {
	if cfg.StateDir == "" {
		return errors.New("fleetagent: take: no state directory keeps the work the host has done")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	run := newRunner(cfg)
	runs := newHostRuns()
	for {
		if err := takeStream(ctx, cfg, run, runs); ctx.Err() == nil {
			cfg.Logger.WarnContext(ctx, "fleetagent: take stream ended", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-cfg.Clock.After(reconnectWait):
		}
	}
}

// takeStream holds one Take stream open and answers each Work it delivers, in order, until the stream ends, a Work
// cannot be answered, or ctx ends. It returns the error that ended the attempt, or nil when the controller ended the
// stream. The stream is received on its own goroutine, so that while it waits for its next Work, the started installs
// the stream delivered are checked every unitWatch and answered once their units have ended. Every Work is answered on
// the goroutine that serves the stream, so a Work is never answered twice at once, and a done file is never written by
// two answers at once. runs holds the host-work items of the process, which outlive the stream.
func takeStream(ctx context.Context, cfg Config, run *runner, runs *hostRuns) error {
	streamCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := cfg.Fleet.Take(streamCtx, connect.NewRequest(&fleetv1.TakeRequest{}))
	if err != nil {
		return fmt.Errorf("fleetagent: open the take stream: %w", err)
	}
	recv := receiveStream(stream)
	defer func() {
		cancel()
		recv.halt()
		if closeErr := stream.Close(); closeErr != nil {
			cfg.Logger.DebugContext(ctx, "fleetagent: close the take stream", "error", closeErr)
		}
	}()
	return serveWorks(ctx, cfg, run, runs, recv)
}

// streamReceiver receives one Take stream on its own goroutine. Each Work the stream delivers is sent on works.
// finished closes once the receive has ended, and err is then the error that ended the stream, or nil when the
// controller ended it.
type streamReceiver struct {
	works    chan *fleetv1.Work
	stop     chan struct{}
	finished chan struct{}
	err      error
}

// receiveStream starts receiving stream on its own goroutine, and returns the receiver of its Works.
func receiveStream(stream *connect.ServerStreamForClient[fleetv1.TakeResponse]) *streamReceiver {
	recv := &streamReceiver{works: make(chan *fleetv1.Work), stop: make(chan struct{}), finished: make(chan struct{})}
	go func() {
		defer close(recv.finished)
		for stream.Receive() {
			select {
			case recv.works <- stream.Msg().GetWork():
			case <-recv.stop:
				return
			}
		}
		recv.err = stream.Err()
	}()
	return recv
}

// halt stops the receiver and waits for its goroutine to return. The stream must be cancelled first, so that a Receive
// that waits on the controller returns.
func (r *streamReceiver) halt() {
	close(r.stop)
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
			if err := checkUnits(ctx, cfg, run, started); err != nil {
				return err
			}
		case <-recv.finished:
			if recv.err != nil {
				return fmt.Errorf("fleetagent: take stream: %w", recv.err)
			}
			return nil
		}
		if err := startNext(ctx, cfg, run, started, waiting); err != nil {
			return err
		}
		if tick == nil && (len(started) > 0 || len(waiting) > 0) {
			tick = cfg.Clock.After(unitWatch)
		}
	}
}

// answerDelivered answers work, which the stream delivered. A cancel names a host-work item: runs.cancel settles that item
// canceled unless it has its Result already, and the cancel is answered ok. A host-work kind is carried out by runs.start,
// which keeps its run by id for the process, so a run goes on past the stream and a Work for a live run starts nothing.
// Neither a cancel nor a host-work kind keeps a done file, so these checks come before donePath. A link Work, an attach,
// gate_attach or gone, starts over its holder link on its own goroutine, and keeps no done file either: its id is a
// host-work id, which donePath does not take. A watch starts on its own goroutine, which answers it when it ends. Either
// way answerDelivered returns at once. An install that work starts when it is carried out waits in waiting, for startNext.
// Any other Work is answered by takeWork, and it is recorded in started when its install has started and yields no Result
// yet, and removed from started otherwise. Only a Work that keeps a done file has its file read.
func answerDelivered(
	ctx context.Context, cfg Config, run *runner, runs *hostRuns, work *fleetv1.Work,
	started, waiting map[string]*fleetv1.Work,
) error {
	if _, ok := work.GetKind().(*fleetv1.Work_Cancel); ok {
		if err := runs.cancel(ctx, cfg, work.GetCancel().GetWork()); err != nil {
			return err
		}
		return sendResult(ctx, cfg, &fleetv1.Result{Id: work.GetId(), Ok: true, Build: cfg.Build})
	}
	if isHostWork(work) {
		runs.start(ctx, cfg, work)
		return nil
	}
	if isLink(work) {
		startLink(ctx, cfg, work)
		return nil
	}
	id := work.GetId()
	path, err := donePath(cfg.StateDir, id)
	if err != nil {
		// A newer controller can send a Work this build cannot carry out, under an id it cannot store: a kind added after
		// this build, under a host-work id. The Work fails on its own and the stream goes on, so the controller's other
		// work still reaches this host.
		return sendResult(ctx, cfg, &fleetv1.Result{
			Id:    id,
			Build: cfg.Build,
			Detail: fmt.Sprintf(
				"this build cannot carry out work %s (kind %T, build %s): %v", id, work.GetKind(), cfg.Build, err,
			),
		})
	}
	if _, ok := work.GetKind().(*fleetv1.Work_WatchConversation); ok {
		run.watch(ctx, cfg, work)
		return nil
	}
	var prior doneState
	if keepsDone(work) {
		if prior, err = readDone(path); err != nil {
			return err
		}
	}
	if prior.result == nil && !prior.started && waitsForInstall(cfg, work) {
		waiting[id] = work
		return nil
	}
	unanswered, err := takeWork(ctx, cfg, run, work, path, prior)
	if err != nil {
		return err
	}
	if unanswered {
		started[id] = work
	} else {
		delete(started, id)
	}
	return nil
}

// startNext starts the install of the waiting Work with the lowest id, once no started install's unit is active or
// activating. The units are read only here, when an install is about to start, and while one is running nothing
// starts. One install starts at a time, so the next waits for a later call, which comes on the next unitWatch tick or
// delivery. An install that starts is recorded in started, and is checked on its unit until it has ended.
func startNext(ctx context.Context, cfg Config, run *runner, started, waiting map[string]*fleetv1.Work) error {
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
	path, err := donePath(cfg.StateDir, id)
	if err != nil {
		return err
	}
	cfg.Logger.InfoContext(ctx, "fleetagent: carrying out work", "id", id)
	unanswered, err := settleWork(ctx, cfg, run, work, path, false)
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
func checkUnits(ctx context.Context, cfg Config, run *runner, started map[string]*fleetv1.Work) error {
	for id, work := range started {
		path, err := donePath(cfg.StateDir, id)
		if err != nil {
			return err
		}
		unanswered, err := settleWork(ctx, cfg, run, work, path, true)
		if err != nil {
			return err
		}
		if !unanswered {
			delete(started, id)
		}
	}
	return nil
}

// takeWork answers one Work that a Take stream delivered, whose done file is at path and holds prior. When the done
// file holds a Result, it sends that Result. Otherwise it carries the Work out. A Result the Work yields is stored in
// the done file when the Work keeps one, and then sent. It returns whether the Work is still unanswered, which is so
// when its install has started and yields no Result yet, and nothing is sent then. A Work that cannot be answered is
// returned as an error, which ends the stream, so the controller sends the Work again on the next one.
func takeWork(
	ctx context.Context, cfg Config, run *runner, work *fleetv1.Work, path string, prior doneState,
) (bool, error) {
	if prior.result != nil {
		return false, sendResult(ctx, cfg, prior.result)
	}
	cfg.Logger.InfoContext(ctx, "fleetagent: carrying out work", "id", work.GetId())
	return settleWork(ctx, cfg, run, work, path, prior.started)
}

// settleWork carries out work, whose done file is at path, and started is whether that file marks an install that has
// started. A Result the Work yields is stored in the done file when the Work keeps one, and then sent. It returns
// whether the Work is still unanswered, which is so when it yields no Result yet.
func settleWork(
	ctx context.Context, cfg Config, run *runner, work *fleetv1.Work, path string, started bool,
) (bool, error) {
	result, answered, err := carryOut(ctx, cfg, run, work, path, started)
	if err != nil {
		return false, err
	}
	if !answered {
		return true, nil
	}
	if keepsDone(work) {
		if storeErr := storeResult(path, result); storeErr != nil {
			return false, storeErr
		}
	}
	return false, sendResult(ctx, cfg, result)
}

// keepsDone reports whether the agent keeps a done file for work. An UpdateOrrery keeps one, so that its install is not
// run twice, and so do the send kinds, so that a send does not land twice. A read, a watch or a folder check keeps
// none.
func keepsDone(work *fleetv1.Work) bool {
	switch work.GetKind().(type) {
	case *fleetv1.Work_UpdateOrrery, *fleetv1.Work_SendText, *fleetv1.Work_SendKeys, *fleetv1.Work_MarkSeen,
		*fleetv1.Work_Rename:
		return true
	default:
		return false
	}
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
		_, roots := cfg.Folders()
		return checkFolderResult(id, cfg.Build, roots, kind.CheckFolder.GetDir()), true, nil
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
			Id:     id,
			Build:  cfg.Build,
			Detail: fmt.Sprintf("work %s is of a kind not known to this host, build %s", id, cfg.Build),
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

// donePath returns the done file of the Work that id names, under stateDir. The id must be a decimal number, since the
// controller names each Work by its inbox id in decimal, and a decimal id makes a file name that stays in the done
// directory.
func donePath(stateDir, id string) (string, error) {
	if _, err := strconv.ParseInt(id, 10, 64); err != nil {
		return "", fmt.Errorf("fleetagent: work id %q is not a decimal id: %w", id, err)
	}
	return filepath.Join(stateDir, doneDir, id), nil
}

// doneState is what the done file of a Work holds. result is the Result the Work was answered with, or nil. started is
// whether the file is empty, which marks an install that has started and has no Result yet. A Work with no done file
// has neither.
type doneState struct {
	result  *fleetv1.Result
	started bool
}

// readDone returns the state that the done file at path holds. A file that cannot be read or decoded is an error, since
// the agent cannot tell what it answered or started. An answered Work's Result always names the Work's id, so it is
// never empty, and an empty file is an install that has started.
func readDone(path string) (doneState, error) {
	//nolint:gosec // G304: the path is the done file of a decimal id under the state directory, which donePath builds.
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return doneState{}, nil
	}
	if err != nil {
		return doneState{}, fmt.Errorf("fleetagent: read the done file %s: %w", path, err)
	}
	if len(data) == 0 {
		return doneState{started: true}, nil
	}
	result := &fleetv1.Result{}
	if err = proto.Unmarshal(data, result); err != nil {
		return doneState{}, fmt.Errorf("fleetagent: decode the done file %s: %w", path, err)
	}
	return doneState{result: result}, nil
}

// storeResult stores result as the done file at path, so that the agent answers it again after a restart.
func storeResult(path string, result *fleetv1.Result) error {
	data, err := proto.Marshal(result)
	if err != nil {
		return fmt.Errorf("fleetagent: encode the result of work %s: %w", result.GetId(), err)
	}
	return writeDone(path, data)
}

// writeDone stores data as the done file at path, so that the state it holds survives a restart. The data is written to
// a temporary file in the same directory, synced, and renamed into place, so a file at path is always whole, and empty
// data marks a started install. The directory is made when it is missing. A failure removes the temporary file.
func writeDone(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("fleetagent: create the done directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".done-*")
	if err != nil {
		return fmt.Errorf("fleetagent: create a temporary done file in %s: %w", dir, err)
	}
	_, writeErr := tmp.Write(data)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if err = errors.Join(writeErr, syncErr, closeErr); err != nil {
		return errors.Join(fmt.Errorf("fleetagent: write the done file %s: %w", path, err), os.Remove(tmp.Name()))
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return errors.Join(fmt.Errorf("fleetagent: rename the done file into place at %s: %w", path, err),
			os.Remove(tmp.Name()))
	}
	return nil
}
