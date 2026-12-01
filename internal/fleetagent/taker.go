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
)

// reconnectWait is how long the agent waits after its Take stream breaks before it opens a new one.
const reconnectWait = 5 * time.Second

// unitWatch is how often the agent checks the units of the installs that its open Take stream has started and not yet
// answered, while the stream waits for its next Work. It is counted on cfg.Clock.
const unitWatch = 10 * time.Second

// doneDir is the directory under Config.StateDir that holds one file per Work the agent has answered, or has started an
// install for. A file that holds a Result is the Result the agent answered with, as proto bytes. An empty file marks an
// UpdateOrrery whose install has started and which has no Result yet.
const doneDir = "fleet/done"

// Take holds the controller's Take stream open for the host and carries out each Work the stream delivers. A Work whose
// done file holds a Result is answered with that Result, and nothing is carried out. Any other Work is carried out. A
// Result it yields is stored in its done file before it is sent, and the Result is sent through Report, which settles
// the Work on the controller. A started install that yields no Result yet is checked on its unit every unitWatch while
// its stream stays open, and is answered as soon as its unit has ended, with no new delivery. An install that would
// start waits, unanswered and with no done file, while the unit of any started install is active or activating. Waiting
// installs start one at a time, in id order, on the unitWatch tick once no such unit is active or activating. A stream
// that breaks, and an attempt that fails to answer a Work, is followed by a new stream after reconnectWait on
// cfg.Clock, with no count of tries, so a Work the controller sends again is answered again. Take returns nil when ctx
// ends. It returns an error at once when cfg has no state directory, since the done files would then be kept in the
// working directory.
func Take(ctx context.Context, cfg Config) error {
	if cfg.StateDir == "" {
		return errors.New("fleetagent: take: no state directory keeps the work the host has done")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	for {
		if err := takeStream(ctx, cfg); ctx.Err() == nil {
			cfg.Logger.WarnContext(ctx, "fleetagent: take stream ended", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-cfg.Clock.After(reconnectWait):
		}
	}
}

// takeStream holds one Take stream open and answers each Work it delivers, in order, until the stream ends, a Work cannot
// be answered, or ctx ends. It returns the error that ended the attempt, or nil when the controller ended the stream.
// The stream is received on its own goroutine, so that while it waits for its next Work, the started installs the
// stream delivered are checked every unitWatch and answered once their units have ended. Every Work is answered on the
// goroutine that serves the stream, so a Work is never answered twice at once, and a done file is never written by two
// answers at once.
func takeStream(ctx context.Context, cfg Config) error {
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
	return serveWorks(ctx, cfg, recv)
}

// streamReceiver receives one Take stream on its own goroutine. Each Work the stream delivers is sent on works. finished
// closes once the receive has ended, and err is then the error that ended the stream, or nil when the controller ended it.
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
// startNext starts it. It returns once the stream has ended, or with the error that ended it.
func serveWorks(ctx context.Context, cfg Config, recv *streamReceiver) error {
	// started holds the Works this stream delivered whose installs have started and have no Result yet, by id. waiting
	// holds the Works whose installs are delivered and have not started, by id. tick fires the next check, and is nil
	// while nothing is pending.
	started := map[string]*fleetv1.Work{}
	waiting := map[string]*fleetv1.Work{}
	var tick <-chan time.Time
	for {
		select {
		case work := <-recv.works:
			if err := answerDelivered(ctx, cfg, work, started, waiting); err != nil {
				return err
			}
		case <-tick:
			tick = nil
			if err := checkUnits(ctx, cfg, started); err != nil {
				return err
			}
		case <-recv.finished:
			if recv.err != nil {
				return fmt.Errorf("fleetagent: take stream: %w", recv.err)
			}
			return nil
		}
		if err := startNext(ctx, cfg, started, waiting); err != nil {
			return err
		}
		if tick == nil && (len(started) > 0 || len(waiting) > 0) {
			tick = cfg.Clock.After(unitWatch)
		}
	}
}

// answerDelivered answers work, which the stream delivered. An install that work starts when it is carried out waits in
// waiting, for startNext. Any other Work is answered by takeWork, and it is recorded in started when its install has
// started and yields no Result yet, and removed from started otherwise.
func answerDelivered(
	ctx context.Context, cfg Config, work *fleetv1.Work, started, waiting map[string]*fleetv1.Work,
) error {
	id := work.GetId()
	path, err := donePath(cfg.StateDir, id)
	if err != nil {
		return err
	}
	prior, err := readDone(path)
	if err != nil {
		return err
	}
	if prior.result == nil && !prior.started && waitsForInstall(cfg, work) {
		waiting[id] = work
		return nil
	}
	unanswered, err := takeWork(ctx, cfg, work, path, prior)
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
func startNext(ctx context.Context, cfg Config, started, waiting map[string]*fleetv1.Work) error {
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
	unanswered, err := settleWork(ctx, cfg, work, path, false)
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
func checkUnits(ctx context.Context, cfg Config, started map[string]*fleetv1.Work) error {
	for id, work := range started {
		path, err := donePath(cfg.StateDir, id)
		if err != nil {
			return err
		}
		unanswered, err := settleWork(ctx, cfg, work, path, true)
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
// the done file, and then sent. It returns whether the Work is still unanswered, which is so when its install has
// started and yields no Result yet, and nothing is sent then. A Work that cannot be answered is returned as an error,
// which ends the stream, so the controller sends the Work again on the next one.
func takeWork(ctx context.Context, cfg Config, work *fleetv1.Work, path string, prior doneState) (bool, error) {
	if prior.result != nil {
		return false, sendResult(ctx, cfg, prior.result)
	}
	cfg.Logger.InfoContext(ctx, "fleetagent: carrying out work", "id", work.GetId())
	return settleWork(ctx, cfg, work, path, prior.started)
}

// settleWork carries out work, whose done file is at path, and started is whether that file marks an install that has
// started. A Result the Work yields is stored in the done file, and then sent. It returns whether the Work is still
// unanswered, which is so when it yields no Result yet.
func settleWork(ctx context.Context, cfg Config, work *fleetv1.Work, path string, started bool) (bool, error) {
	result, answered, err := carryOut(ctx, cfg, work, path, started)
	if err != nil {
		return false, err
	}
	if !answered {
		return true, nil
	}
	if storeErr := storeResult(path, result); storeErr != nil {
		return false, storeErr
	}
	return false, sendResult(ctx, cfg, result)
}

// carryOut carries out one Work whose done file is at path. It returns the Result the Work answers with, which names
// the Work's id and the build this host runs, and whether the Work is answered at all: a Work that yields no Result yet
// is not answered. started is whether the done file marks an install that has started. A kind of Work that the host
// does not know answers a failed Result naming the kind.
func carryOut(
	ctx context.Context, cfg Config, work *fleetv1.Work, path string, started bool,
) (*fleetv1.Result, bool, error) {
	switch work.GetKind().(type) {
	case *fleetv1.Work_UpdateOrrery:
		return updateOrrery(ctx, cfg, work.GetId(), work.GetUpdateOrrery(), path, started)
	default:
		result := &fleetv1.Result{
			Id:     work.GetId(),
			Build:  cfg.Build,
			Detail: fmt.Sprintf("work kind %T is not known to this host", work.GetKind()),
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
