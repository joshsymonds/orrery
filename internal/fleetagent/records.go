package fleetagent

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// startedDir is the directory under Config.StateDir that holds one file per Work the agent has begun to carry out and has
// not answered. A file holds the marshaled Work, and it is written before the Work is carried out.
const startedDir = "fleet/started"

// doneDir is the directory under Config.StateDir that holds one file per Work the agent has answered, or has started an
// install for. A file that holds a Result is the Result the agent answered with, as proto bytes. An empty file marks an
// UpdateOrrery whose install has started and which has no Result yet.
const doneDir = "fleet/done"

// A Work's records are its started file and its done file, both named by its id. Each is removed once the controller has
// stored the Work's Result. So a record that is still there is a Work the controller has not settled, and every record a
// restart finds is read here.

// restartClass is what the agent does with a started Work that has no Result when it starts again, or is delivered again.
type restartClass int

const (
	// restartRerun is a Work that is carried out again when it is delivered again: a read, a watch, a folder check, a
	// cancel, a follow, a write, a cursor, and the host-work kinds that change nothing.
	restartRerun restartClass = iota
	// restartInterrupt is a Work that changes the host and may already have done so. It is answered with an INTERRUPTED
	// Result when the agent starts, and it is never carried out again, which includes each send.
	restartInterrupt
	// restartInstall is an UpdateOrrery, whose install is checked on its unit as its done file marks it, and not carried
	// out again.
	restartInstall
)

// isReadOp reports whether operation is a file operation that reads and changes nothing, so a Work for it is carried out
// again when it is delivered again. Any other file operation changes the host, so it is interrupted.
func isReadOp(operation fleetv1.FileOperation) bool {
	switch operation {
	case fleetv1.FileOperation_FILE_OPERATION_READ,
		fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED,
		fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED_CHUNK,
		fleetv1.FileOperation_FILE_OPERATION_STAT,
		fleetv1.FileOperation_FILE_OPERATION_LSTAT,
		fleetv1.FileOperation_FILE_OPERATION_READ_DIR,
		fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS:
		return true
	default:
		return false
	}
}

// restartClassOf returns what the agent does with work when it starts again with work started and unanswered. Each kind it
// does not name changes nothing, so it is carried out again, as is a kind this build does not know.
func restartClassOf(work *fleetv1.Work) restartClass {
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_UpdateOrrery:
		return restartInstall
	case *fleetv1.Work_SendText, *fleetv1.Work_SendKeys, *fleetv1.Work_MarkSeen, *fleetv1.Work_Rename,
		*fleetv1.Work_Launch, *fleetv1.Work_Stop, *fleetv1.Work_Kill, *fleetv1.Work_Clear, *fleetv1.Work_StopOrphan,
		*fleetv1.Work_Git, *fleetv1.Work_Command, *fleetv1.Work_GateLaunch, *fleetv1.Work_GateStop,
		*fleetv1.Work_GateClear, *fleetv1.Work_WakePane, *fleetv1.Work_DeclinePane:
		return restartInterrupt
	case *fleetv1.Work_File:
		if isReadOp(kind.File.GetFile().GetOperation()) {
			return restartRerun
		}
		return restartInterrupt
	case *fleetv1.Work_Follow, *fleetv1.Work_Write, *fleetv1.Work_Cursor:
		// A follow attaches again and pushes from its replay_from. A write is answered from the holder's record of its id,
		// which the holder applies once. A cursor only acks the holder. None of them changes the host by being carried out
		// again.
		return restartRerun
	default:
		return restartRerun
	}
}

// isUpdate reports whether work is an UpdateOrrery.
func isUpdate(work *fleetv1.Work) bool {
	return work.GetUpdateOrrery() != nil
}

// isCancel reports whether work is a cancel Work.
func isCancel(work *fleetv1.Work) bool {
	_, ok := work.GetKind().(*fleetv1.Work_Cancel)
	return ok
}

// hostLikeKind reports whether work is a kind whose id the controller may give as h followed by a decimal: a host-work
// kind, or a cancel, which names a host-work item. Every other kind's id is a decimal.
func hostLikeKind(work *fleetv1.Work) bool {
	return isCancel(work) || isHostWork(work)
}

// validRecordID reports whether id names a record file: a decimal id, optionally with the h that a host-work id carries. A
// name of any other form could leave the record directories, so it names no record.
func validRecordID(id string) bool {
	_, err := strconv.ParseUint(strings.TrimPrefix(id, "h"), 10, 64)
	return err == nil
}

// recordable returns an error when work's id cannot name its records: an id that is not a decimal, or, for a host-work kind
// or a cancel, an h followed by a decimal. A Work whose id names no record is declined, and nothing is recorded for it.
func recordable(work *fleetv1.Work) error {
	id := work.GetId()
	if hostLikeKind(work) {
		if validRecordID(id) {
			return nil
		}
		return fmt.Errorf("fleetagent: work id %q is not a decimal id, or an h followed by one", id)
	}
	if _, err := strconv.ParseUint(id, 10, 64); err != nil {
		return fmt.Errorf("fleetagent: work id %q is not a decimal id: %w", id, err)
	}
	return nil
}

// donePath returns the done file of the Work that id names, under stateDir.
func donePath(stateDir, id string) (string, error) {
	return recordPath(stateDir, doneDir, id)
}

// startedPath returns the started file of the Work that id names, under stateDir.
func startedPath(stateDir, id string) (string, error) {
	return recordPath(stateDir, startedDir, id)
}

// recordPath returns the file that the Work id names in the record directory dir under stateDir.
func recordPath(stateDir, dir, id string) (string, error) {
	if !validRecordID(id) {
		return "", fmt.Errorf("fleetagent: work id %q names no record file", id)
	}
	return filepath.Join(stateDir, dir, id), nil
}

// doneState is what the done file of a Work holds. result is the Result the Work was answered with, or nil. started is
// whether the file is empty, which marks an install that has started and has no Result yet. A Work with no done file has
// neither.
type doneState struct {
	result  *fleetv1.Result
	started bool
}

// readDone returns the state that the done file at path holds. A file that cannot be read or decoded is an error, since
// the agent cannot tell what it answered or started. An answered Work's Result always names the Work's id, so it is never
// empty, and an empty file is an install that has started.
func readDone(path string) (doneState, error) {
	//nolint:gosec // G304: the path is the done file of a valid id under the state directory, which donePath builds.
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

// doneOf returns the done state of the Work that id names under stateDir. An id that names no record has none.
func doneOf(stateDir, id string) (doneState, error) {
	if !validRecordID(id) {
		return doneState{}, nil
	}
	path, err := donePath(stateDir, id)
	if err != nil {
		return doneState{}, err
	}
	return readDone(path)
}

// storeResult stores result as the done file at path, so that the agent answers it again after a restart.
func storeResult(path string, result *fleetv1.Result) error {
	data, err := proto.Marshal(result)
	if err != nil {
		return fmt.Errorf("fleetagent: encode the result of work %s: %w", result.GetId(), err)
	}
	return writeDone(path, data)
}

// writeStarted records work as started: its started file holds the marshaled Work, and it is written before the Work is
// carried out, so a restart finds the Work started.
func writeStarted(stateDir string, work *fleetv1.Work) error {
	path, err := startedPath(stateDir, work.GetId())
	if err != nil {
		return err
	}
	data, err := proto.Marshal(work)
	if err != nil {
		return fmt.Errorf("fleetagent: encode work %s: %w", work.GetId(), err)
	}
	return writeDone(path, data)
}

// readStarted returns the Work that the started file at path holds, and whether there is one. A file that is gone is not
// an error: the Work was answered since it was listed.
func readStarted(path string) (*fleetv1.Work, bool, error) {
	//nolint:gosec // G304: the path is the started file of a valid id under the state directory, which startedPath builds.
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("fleetagent: read the started file %s: %w", path, err)
	}
	work := &fleetv1.Work{}
	if err = proto.Unmarshal(data, work); err != nil {
		return nil, false, fmt.Errorf("fleetagent: decode the started file %s: %w", path, err)
	}
	return work, true, nil
}

// writeDone stores data as the done file at path, so that the state it holds survives a restart. The data is written to
// a temporary file in the same directory, synced, and renamed into place, so a file at path is always whole, and empty
// data marks a started install. The directory is made when it is missing. A failure removes the temporary file.
func writeDone(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("fleetagent: create the record directory %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".record-*")
	if err != nil {
		return fmt.Errorf("fleetagent: create a temporary record file in %s: %w", dir, err)
	}
	_, writeErr := tmp.Write(data)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if err = errors.Join(writeErr, syncErr, closeErr); err != nil {
		return errors.Join(fmt.Errorf("fleetagent: write the record %s: %w", path, err), os.Remove(tmp.Name()))
	}
	if err = os.Rename(tmp.Name(), path); err != nil {
		return errors.Join(fmt.Errorf("fleetagent: rename the record into place at %s: %w", path, err),
			os.Remove(tmp.Name()))
	}
	return nil
}

// removeRecords removes the started and done files of the Work that id names. An id that names no record has none to remove.
func removeRecords(stateDir, id string) error {
	if !validRecordID(id) {
		return nil
	}
	var errs []error
	for _, dir := range []string{startedDir, doneDir} {
		path, err := recordPath(stateDir, dir, id)
		if err != nil {
			return err
		}
		if err = os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("fleetagent: remove the record %s: %w", path, err))
		}
	}
	return errors.Join(errs...)
}

// recordIDs returns the ids of the record files in dir under stateDir, sorted. A file whose name is not an id, such as a
// temporary file that writeDone is writing, is skipped. A missing directory has none.
func recordIDs(stateDir, dir string) ([]string, error) {
	path := filepath.Join(stateDir, dir)
	entries, err := os.ReadDir(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fleetagent: read the record directory %s: %w", path, err)
	}
	var ids []string
	for _, entry := range entries {
		if validRecordID(entry.Name()) {
			ids = append(ids, entry.Name())
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// interruptedResult returns the Result that answers the Work id when the agent restarted during it: its result_code is
// INTERRUPTED, and its detail says the node restarted during it.
func interruptedResult(id, build string) *fleetv1.Result {
	return &fleetv1.Result{
		Id:         id,
		Build:      build,
		ResultCode: fleetv1.ResultCode_RESULT_CODE_INTERRUPTED,
		Detail:     fmt.Sprintf("the node restarted during work %s, so it was not carried out again", id),
	}
}

// recoverRecords answers, on this host, each started Work that has no Result and whose kind must not be carried out again:
// its done file gets an INTERRUPTED Result, which resendRecords sends. A Work of a kind that is carried out again, and an
// install, keep their started file, and are carried out when they are delivered again. A Work that a live run of runs
// carries out is left to that run. It runs before each Take stream opens.
func recoverRecords(cfg Config, runs *hostRuns) error {
	ids, err := recordIDs(cfg.StateDir, startedDir)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if recErr := recoverRecord(cfg, runs, id); recErr != nil {
			return recErr
		}
	}
	return nil
}

// recoverRecord answers the started Work id as recoverRecords describes.
func recoverRecord(cfg Config, runs *hostRuns, id string) error {
	if runs.live(id) {
		return nil
	}
	prior, err := doneOf(cfg.StateDir, id)
	if err != nil {
		return err
	}
	if prior.result != nil {
		return nil
	}
	path, err := startedPath(cfg.StateDir, id)
	if err != nil {
		return err
	}
	work, ok, err := readStarted(path)
	if err != nil {
		return err
	}
	if !ok || restartClassOf(work) != restartInterrupt {
		return nil
	}
	doneFile, err := donePath(cfg.StateDir, id)
	if err != nil {
		return err
	}
	return storeResult(doneFile, interruptedResult(id, cfg.Build))
}

// resendRecords sends each Result that a done file holds, and removes the records of each one the controller stores. It runs
// before each Take stream opens, so the controller has every Result the host has recorded before it delivers any Work again,
// and a Work it settles is not delivered again. A Result that a live run of runs holds is sent by that run.
func resendRecords(ctx context.Context, cfg Config, runs *hostRuns) error {
	ids, err := recordIDs(cfg.StateDir, doneDir)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if sendErr := resendRecord(ctx, cfg, runs, id); sendErr != nil {
			return sendErr
		}
	}
	return nil
}

// resendRecord sends the Result that the done file of the Work id holds, if it holds one, as resendRecords describes.
func resendRecord(ctx context.Context, cfg Config, runs *hostRuns, id string) error {
	if runs.live(id) {
		return nil
	}
	prior, err := doneOf(cfg.StateDir, id)
	if err != nil {
		return err
	}
	if prior.result == nil {
		return nil
	}
	return sendRecorded(ctx, cfg, runs, id, prior.result)
}

// sendRecorded sends result, which the done file of the Work id holds, through Report. Once Report returns without
// error, the controller has stored result: the follow of a successful write is told the write is settled, and the Work's
// started and done files are removed, and then cfg.RecordsRemoved, when it is set, is called with id. Every path that
// settles a write comes through here, so runs has the write's follow mark raised before its holder forgets the write
// (see settleRecordedWrite). Once Report returns without error the controller has stored result, so id is acked on runs (see
// hostRuns.isAcked): a copy of the Work is then answered as already settled. An unsent result acks nothing.
func sendRecorded(ctx context.Context, cfg Config, runs *hostRuns, id string, result *fleetv1.Result) error {
	if err := sendResult(ctx, cfg, result); err != nil {
		return err
	}
	runs.ack(id)
	// A failed Work item is complete, but its write was never acknowledged.
	// In particular a write sent before Follow attaches comes back under a
	// new Work id with the same write id. It must still reach the holder.
	if result.GetOk() {
		if err := settleRecordedWrite(cfg, runs, id); err != nil {
			return err
		}
	}
	if err := removeRecords(cfg.StateDir, id); err != nil {
		return err
	}
	if cfg.RecordsRemoved != nil {
		cfg.RecordsRemoved(id)
	}
	return nil
}

// settleRecordedWrite tells the follow of the write that the started file of the Work id holds that the write's Result
// has been reported. The started file is still there, since it is removed only after the Result is sent. The follow's
// settled mark is raised first, so that a copy of the write delivered later is answered and not carried out again, and
// only then does the holder forget the write's id. A Work that is not a write, or whose started file is gone, has no write
// to settle.
func settleRecordedWrite(cfg Config, runs *hostRuns, id string) error {
	path, err := startedPath(cfg.StateDir, id)
	if err != nil {
		return err
	}
	work, ok, err := readStarted(path)
	if err != nil {
		return err
	}
	if ok && work.GetWrite() != nil {
		runs.raiseSettled(work.GetWrite().GetFollow(), work.GetWrite().GetWriteId())
		settleWrite(cfg, work)
	}
	return nil
}

// settle answers the Work id with result. While ctx is live, it stores result as the Work's done file, then sends it, and
// removes the Work's records once the controller has stored it. It returns false, and stores and sends nothing, when ctx has
// ended: the Work is then unanswered, and its started file stays. An id that names no record is sent with none. runs keeps
// the settled marks of the follows (see sendRecorded).
func settle(ctx context.Context, cfg Config, runs *hostRuns, id string, result *fleetv1.Result) (bool, error) {
	select {
	case <-ctx.Done():
		return false, nil
	default:
	}
	if !validRecordID(id) {
		return true, sendResult(ctx, cfg, result)
	}
	path, err := donePath(cfg.StateDir, id)
	if err != nil {
		return false, err
	}
	if storeErr := storeResult(path, result); storeErr != nil {
		return false, storeErr
	}
	return true, sendRecorded(ctx, cfg, runs, id, result)
}
