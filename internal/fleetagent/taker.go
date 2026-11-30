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

// doneDir is the directory under Config.StateDir that holds one file per Work the agent has answered, or has started an
// install for. A file that holds a Result is the Result the agent answered with, as proto bytes. An empty file marks an
// UpdateOrrery whose install has started and which has no Result yet.
const doneDir = "fleet/done"

// Take holds the controller's Take stream open for the host and carries out each Work the stream delivers. A Work whose
// done file holds a Result is answered with that Result, and nothing is carried out. Any other Work is carried out. A
// Result it yields is stored in its done file before it is sent, and the Result is sent through Report, which settles
// the Work on the controller. A Work that yields no Result yet is left unanswered, and the stream goes on. A stream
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
func takeStream(ctx context.Context, cfg Config) error {
	stream, err := cfg.Fleet.Take(ctx, connect.NewRequest(&fleetv1.TakeRequest{}))
	if err != nil {
		return fmt.Errorf("fleetagent: open the take stream: %w", err)
	}
	defer func() {
		if closeErr := stream.Close(); closeErr != nil {
			cfg.Logger.DebugContext(ctx, "fleetagent: close the take stream", "error", closeErr)
		}
	}()
	for stream.Receive() {
		if workErr := takeWork(ctx, cfg, stream.Msg().GetWork()); workErr != nil {
			return workErr
		}
	}
	if err = stream.Err(); err != nil {
		return fmt.Errorf("fleetagent: take stream: %w", err)
	}
	return nil
}

// takeWork answers one Work that a Take stream delivered. When the Work's done file holds a Result, it sends that
// Result. Otherwise it carries the Work out. A Result the Work yields is stored in the done file, and then sent. A Work
// that yields no Result yet is left unanswered, and nothing is sent. A Work that cannot be answered is returned as an
// error, which ends the stream, so the controller sends the Work again on the next one.
func takeWork(ctx context.Context, cfg Config, work *fleetv1.Work) error {
	id := work.GetId()
	path, err := donePath(cfg.StateDir, id)
	if err != nil {
		return err
	}
	prior, err := readDone(path)
	if err != nil {
		return err
	}
	if prior.result != nil {
		return sendResult(ctx, cfg, prior.result)
	}
	cfg.Logger.InfoContext(ctx, "fleetagent: carrying out work", "id", id)
	result, answered, err := carryOut(ctx, cfg, work, path, prior.started)
	if err != nil {
		return err
	}
	if !answered {
		return nil
	}
	if storeErr := storeResult(path, result); storeErr != nil {
		return storeErr
	}
	return sendResult(ctx, cfg, result)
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
