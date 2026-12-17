package fleethost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
)

// holdersName is the directory under a state directory that holds the session holders, as holder and node name it.
const holdersName = "holders"

// opBound is how long an op that has no context of its own waits for the host. It is the Bound that node.Client defaults to.
const opBound = node.DefaultBound

// Exec is the git, file-system and process operations of one remote host. It has the methods of hostexec.Host, which it
// runs through the host's inbox.
type Exec struct {
	host *Host
}

// Git runs the git run call describes on the host, and returns its stdout untrimmed. A git that exits non-zero, or is
// killed, returns a *hostexec.GitError with the stdout and stderr it wrote. A git that could not start returns an error
// that is not one.
func (e *Exec) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	spec := &fleetv1.GitSpec{
		Dir:       call.Dir,
		Args:      call.Args,
		Env:       call.Env,
		Stdin:     call.Stdin,
		Remote:    call.Remote,
		WaitDelay: int64(call.WaitDelay),
	}
	res, err := e.host.call(ctx, "git", &fleetv1.Work{Kind: &fleetv1.Work_Git{Git: &fleetv1.Git{Git: spec}}})
	if err != nil {
		return nil, err
	}
	answer := res.GetGit()
	switch {
	case answer == nil:
		return nil, e.host.missing("git")
	case !answer.GetStarted():
		return nil, e.host.opErr("git", errors.New(res.GetDetail()))
	case answer.GetExitCode() != 0:
		code := int(answer.GetExitCode())
		return answer.GetStdout(), &hostexec.GitError{
			Args:     call.Args,
			ExitCode: code,
			Stdout:   answer.GetStdout(),
			Stderr:   answer.GetStderr(),
			Err:      gitCause(code),
		}
	}
	return answer.GetStdout(), nil
}

// gitCause returns the cause that a GitError of the host's run carries. The host reports the exit code only, so the cause
// names the code, or says that a signal killed git when the code is -1.
func gitCause(code int) error {
	if code < 0 {
		return errors.New("git was killed by a signal")
	}
	return fmt.Errorf("exit status %d", code)
}

// Command runs the program run call describes on the host, and returns its stdout untrimmed. A program that exits non-zero,
// or is killed, returns a *hostexec.CommandError with the stdout and stderr it wrote. A program that could not start returns
// an error that is not one.
func (e *Exec) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	spec := &fleetv1.CommandSpec{Dir: call.Dir, Argv: call.Argv}
	work := &fleetv1.Work{Kind: &fleetv1.Work_Command{Command: &fleetv1.Command{Command: spec}}}
	res, err := e.host.call(ctx, "command", work)
	if err != nil {
		return nil, err
	}
	answer := res.GetCommand()
	switch {
	case answer == nil:
		return nil, e.host.missing("command")
	case !answer.GetStarted():
		return nil, e.host.opErr("command", errors.New(res.GetDetail()))
	case answer.GetExitCode() != 0:
		code := int(answer.GetExitCode())
		return answer.GetStdout(), &hostexec.CommandError{
			Argv:     call.Argv,
			ExitCode: code,
			Stdout:   answer.GetStdout(),
			Stderr:   answer.GetStderr(),
			Err:      commandCause(code),
		}
	}
	return answer.GetStdout(), nil
}

// commandCause returns the cause that a CommandError of the host's run carries. The host reports the exit code only, so the
// cause names the code, or says that a signal ended the program when the code is -1.
func commandCause(code int) error {
	if code < 0 {
		return errors.New("command was killed by a signal")
	}
	return fmt.Errorf("exit status %d", code)
}

// ReadFile reads the file at path on the host.
func (e *Exec) ReadFile(ctx context.Context, path string) ([]byte, error) {
	spec := &fleetv1.FileSpec{Operation: fleetv1.FileOperation_FILE_OPERATION_READ, Path: path}
	answer, err := e.host.file(ctx, "read", spec, path)
	if err != nil {
		return nil, err
	}
	return answer.GetData(), nil
}

// ReadRooted reads the regular file name inside root on the host. A file that is not regular fails with an error matching
// hostexec.ErrNotRegular.
func (e *Exec) ReadRooted(ctx context.Context, root, name string) ([]byte, error) {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED,
		Root:      root,
		Name:      name,
	}
	answer, err := e.host.file(ctx, "read", spec, filepath.Join(root, name))
	if err != nil {
		return nil, err
	}
	return answer.GetData(), nil
}

// ReadRootedChunk reads the regular file name inside root on the host. A file that is not regular fails with an error matching
// hostexec.ErrNotRegular.
func (e *Exec) ReadRootedChunk(ctx context.Context, root, name string, offset, size int64) ([]byte, error) {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED_CHUNK, Offset: offset, FileSize: size,
		Root: root,
		Name: name,
	}
	answer, err := e.host.file(ctx, "read", spec, filepath.Join(root, name))
	if err != nil {
		return nil, err
	}
	if offset < 0 || size < offset ||
		int64(len(answer.GetData())) != min(int64(hostexec.RootedChunkSize), size-offset) {
		return nil, fmt.Errorf("fleethost: invalid file chunk at offset %d of %d", offset, size)
	}
	return answer.GetData(), nil
}

// Stat describes the file at path on the host, following symlinks.
func (e *Exec) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	return e.host.info(ctx, "stat", &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_STAT,
		Path:      path,
	}, path)
}

// Lstat describes the file at path on the host without following a final symlink.
func (e *Exec) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	return e.host.info(ctx, "lstat", &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_LSTAT,
		Path:      path,
	}, path)
}

// ReadDir lists the directory at path on the host.
func (e *Exec) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	spec := &fleetv1.FileSpec{Operation: fleetv1.FileOperation_FILE_OPERATION_READ_DIR, Path: path}
	answer, err := e.host.file(ctx, "readdir", spec, path)
	if err != nil {
		return nil, err
	}
	infos := answer.GetEntries()
	entries := make([]fs.DirEntry, 0, len(infos))
	for _, info := range infos {
		entries = append(entries, fileEntry{info: fileInfo{info: info}})
	}
	return entries, nil
}

// WriteFile writes data to the file at path on the host, creating it with perm when it is missing.
func (e *Exec) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_WRITE,
		Path:      path,
		Data:      data,
		Perm:      uint32(perm),
	}
	_, err := e.host.file(ctx, "write", spec, path)
	return err
}

// Symlink makes link a symbolic link to target on the host.
func (e *Exec) Symlink(ctx context.Context, target, link string) error {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_SYMLINK,
		Path:      link,
		Target:    target,
	}
	_, err := e.host.file(ctx, "symlink", spec, link)
	return err
}

// MkdirTemp makes a new directory in dir on the host, named from pattern, and returns its path.
func (e *Exec) MkdirTemp(ctx context.Context, dir, pattern string) (string, error) {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_MKDIR_TEMP,
		Path:      dir,
		Pattern:   pattern,
	}
	answer, err := e.host.file(ctx, "mkdirtemp", spec, dir)
	if err != nil {
		return "", err
	}
	return answer.GetPath(), nil
}

// MkdirAll makes path and any missing parents of it on the host.
func (e *Exec) MkdirAll(ctx context.Context, path string, perm fs.FileMode) error {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL,
		Path:      path,
		Perm:      uint32(perm),
	}
	_, err := e.host.file(ctx, "mkdir", spec, path)
	return err
}

// Remove removes the file or empty directory at path on the host.
func (e *Exec) Remove(ctx context.Context, path string) error {
	_, err := e.host.file(ctx, "remove", &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_REMOVE,
		Path:      path,
	}, path)
	return err
}

// RemoveAll removes path and everything under it on the host. A path that does not exist is not an error.
func (e *Exec) RemoveAll(ctx context.Context, path string) error {
	_, err := e.host.file(ctx, "removeall", &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_REMOVE_ALL,
		Path:      path,
	}, path)
	return err
}

// EvalSymlinks returns path on the host with every symlink in it resolved.
func (e *Exec) EvalSymlinks(ctx context.Context, path string) (string, error) {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS,
		Path:      path,
	}
	answer, err := e.host.file(ctx, "evalsymlinks", spec, path)
	if err != nil {
		return "", err
	}
	return answer.GetPath(), nil
}

// SessionDir returns the directory of session's holder files under holders on the host, as holder.SessionDir computes it.
// The hosts share the state layout, so the path is the same on the host.
func (e *Exec) SessionDir(holders, session string) (string, error) {
	dir, err := holder.SessionDir(holders, session)
	if err != nil {
		return "", fmt.Errorf("fleethost: session dir of %s on %s: %w", session, e.host.cfg.Name, err)
	}
	return dir, nil
}

// Launch starts the child cfg describes under a holder on the host, and returns it once the gate's follow is queued after the
// launch. A launch needs a state directory, which the holder's directory is computed from, and it fails on a LimitSignal, which
// is a test seam that does not travel to the host, or on a stall point run count the GateSpec cannot carry. The stall point
// travels in the GateSpec, in microseconds and as a count. A host whose gate holder of the session is live already answers
// RESULT_CODE_HOLDER_LIVE, and Launch follows that holder under cfg's scope rather than failing.
func (e *Exec) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	host := e.host
	switch {
	case cfg.StateDir == "":
		return nil, fmt.Errorf("fleethost: launch of %s on %s names no state directory", cfg.Session, host.cfg.Name)
	case cfg.LimitSignal != "":
		return nil, fmt.Errorf("fleethost: launch of %s on %s names a limit signal, which a remote launch cannot carry",
			cfg.Session, host.cfg.Name)
	case cfg.StallPointRuns < 0 || cfg.StallPointRuns > math.MaxInt32:
		return nil, fmt.Errorf("fleethost: launch of %s on %s names %d stall point runs, outside the range of int32",
			cfg.Session, host.cfg.Name, cfg.StallPointRuns)
	}
	dir, err := holder.SessionDir(filepath.Join(cfg.StateDir, holdersName), cfg.Session)
	if err != nil {
		return nil, fmt.Errorf("fleethost: launch of %s on %s: %w", cfg.Session, host.cfg.Name, err)
	}
	if clearErr := host.clearGate(ctx, dir); clearErr != nil {
		return nil, clearErr
	}
	spec := &fleetv1.GateSpec{
		Scope:          cfg.Scope,
		StateDir:       cfg.StateDir,
		Session:        cfg.Session,
		Path:           cfg.Path,
		Args:           cfg.Args,
		Dir:            cfg.Dir,
		Env:            cfg.Env,
		Limit:          int64(cfg.Limit),
		Tail:           int64(cfg.Tail),
		StallPointUsec: cfg.StallPoint.Microseconds(),
		StallPointRuns: int32(cfg.StallPointRuns),
	}
	work := &fleetv1.Work{Kind: &fleetv1.Work_GateLaunch{GateLaunch: &fleetv1.GateLaunch{Gate: spec}}}
	res, err := host.call(ctx, "gate launch", work)
	if res.GetResultCode() == fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE {
		return e.Reattach(ctx, dir, cfg.Scope)
	}
	if err != nil {
		return nil, err
	}
	hold, err := host.startGateFollow(ctx, dir)
	if err != nil {
		// The failed follow stops the gate's holder, and dir stays. A child that ended before the follow has its exit record in
		// dir, and the engine reads the gate's outcome from that record when its launch fails, so clearing dir would turn a gate
		// that ran into a launch that never did. The engine clears dir itself when the record shows no outcome.
		cleanCtx, cancel := host.bound(context.WithoutCancel(ctx))
		defer cancel()
		return nil, errors.Join(host.opErr("launch "+cfg.Session, err), host.stopGate(cleanCtx, dir))
	}
	return hold, nil
}

// Reattach takes over the gate holder that serves dir on the host, through a follow of the gate. The follow is queued at once,
// so Reattach does not wait for the host: a holder the host does not have settles the follow GONE, and the held's Wait returns
// an error matching hostexec.ErrGone. The follow names no scope, since the host's node ends a holder's scope under the scope
// the node itself runs with.
func (e *Exec) Reattach(ctx context.Context, dir string, _ string) (hostexec.Held, error) {
	hold, err := e.host.startGateFollow(ctx, dir)
	if err != nil {
		return nil, err
	}
	return hold, nil
}

// Stop ends the holder that serves dir on the host and leaves dir in place. A dir with no holder is not an error.
func (e *Exec) Stop(ctx context.Context, dir string) error {
	return e.host.stopGate(ctx, dir)
}

// Kill ends the holder that serves dir on the host without asking it, and leaves dir in place. A dir with no holder is not
// an error.
func (e *Exec) Kill(ctx context.Context, dir string) error {
	return e.host.killGate(ctx, dir)
}

// Clear stops the holder that serves dir on the host, if one does, and removes dir with everything in it.
func (e *Exec) Clear(ctx context.Context, dir string) error {
	return e.host.clearGate(ctx, dir)
}

// ExitRecord returns the exit record that the holder of dir left on the host, and false when it left none. An answer that
// fails reads as no record, and the failure is logged.
func (e *Exec) ExitRecord(dir string) (hostexec.Exit, bool) {
	ctx, cancel := e.host.bound(context.Background())
	defer cancel()
	exit, found, err := e.host.exitRecord(ctx, dir)
	if err != nil {
		e.host.cfg.Logger.Warn("fleethost: exit record", "host", e.host.cfg.Name, "dir", dir, "err", err)
		return hostexec.Exit{}, false
	}
	return exit, found
}

// KillLeftovers kills the processes that the child of the gate holder dir left running on the host. The call takes no ctx,
// so the host is asked within opBound.
func (e *Exec) KillLeftovers(dir string) error {
	ctx, cancel := e.host.bound(context.Background())
	defer cancel()
	return e.KillLeftoversContext(ctx, dir)
}

// KillLeftoversContext keeps a single inbox item across disconnects. The
// holder's durable exit remains available until the controller clears it.
func (e *Exec) KillLeftoversContext(ctx context.Context, dir string) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_KillLeftovers{KillLeftovers: &fleetv1.KillLeftovers{HolderDir: dir}}}
	_, err := e.host.call(ctx, "kill leftovers", work)
	return err
}

// call runs work for op on the host through the Keeper, and returns the Result the host gives it. The Keeper stores the Work
// whether or not the host holds an open Take and whether or not it is behind, and the call waits for the host's answer however
// long the host is away, so it ends only when the host answers or ctx ends. A Result that is not ok is returned with the error
// it names, so a caller may accept a failed Result that carries an answer it adopts. A recent report distinguishes a missing answer
// from a host that has stopped reporting.
func (h *Host) call(ctx context.Context, op string, work *fleetv1.Work) (*fleetv1.Result, error) {
	res, err := h.cfg.Keeper.CallHost(ctx, h.cfg.Name, work)
	if err != nil {
		return nil, h.opErr(op, err)
	}
	if res.GetOk() {
		return res, nil
	}
	return res, h.failure(op, res)
}

// failure returns the error of a Result that is not ok, for op on the host. The result_code of the Result names a holder class,
// and the error wraps the holder error of that class, as the node Client's respErr does. Any other result_code leaves the
// error the Result's Detail.
func (h *Host) failure(op string, res *fleetv1.Result) error {
	detail := res.GetDetail()
	switch res.GetResultCode() {
	case fleetv1.ResultCode_RESULT_CODE_GONE:
		return h.opErr(op, fmt.Errorf("%s: %w", detail, holder.ErrGone))
	case fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE:
		return h.opErr(op, fmt.Errorf("%s: %w", detail, holder.ErrUnattachable))
	case fleetv1.ResultCode_RESULT_CODE_NO_ANSWER:
		return h.opErr(op, fmt.Errorf("%s: %w: %w", detail, holder.ErrUnattachable, holder.ErrNoAnswer))
	default:
		return h.opErr(op, errors.New(detail))
	}
}

// opErr names the op and the host in err.
func (h *Host) opErr(op string, err error) error {
	return fmt.Errorf("fleethost: %s on %s: %w", op, h.cfg.Name, err)
}

// missing returns the error of an answer that carries no result of op's kind.
func (h *Host) missing(op string) error {
	return h.opErr(op, errors.New("the answer names no result of its kind"))
}

// bound returns a context that ends once opBound has passed on the clock, or once parent ends, and the func that releases
// it.
func (h *Host) bound(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	timer := h.cfg.Clock.After(opBound)
	go func() {
		select {
		case <-timer:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// file runs the file op spec on the host, which calls the method op names, and returns its answer. An fs error the host names
// in the answer's Errno is returned as the error of that kind on where, so errors.Is matches it as it matches Local's.
func (h *Host) file(ctx context.Context, op string, spec *fleetv1.FileSpec, where string) (*fleetv1.FileAnswer, error) {
	res, err := h.call(ctx, op, &fleetv1.Work{Kind: &fleetv1.Work_File{File: &fleetv1.File{File: spec}}})
	if err != nil {
		return nil, err
	}
	answer := res.GetFile()
	if answer == nil {
		return nil, h.missing(op)
	}
	if errno := answer.GetError(); errno != fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED {
		return nil, h.errnoErr(op, where, errno)
	}
	return answer, nil
}

// errnoErr returns the error of the fs kind that errno names, for op on where, as os returns it, or hostexec.ErrNotRegular.
func (h *Host) errnoErr(op, where string, errno fleetv1.FileErrno) error {
	var kind error
	switch errno {
	case fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST:
		kind = fs.ErrNotExist
	case fleetv1.FileErrno_FILE_ERRNO_EXIST:
		kind = fs.ErrExist
	case fleetv1.FileErrno_FILE_ERRNO_PERMISSION:
		kind = fs.ErrPermission
	case fleetv1.FileErrno_FILE_ERRNO_NOT_REGULAR:
		return fmt.Errorf("%w: %s", hostexec.ErrNotRegular, where)
	default:
		return h.opErr(op, fmt.Errorf("%s: the host names an unknown errno %v", where, errno))
	}
	return &fs.PathError{Op: op, Path: where, Err: kind}
}

// info runs the file op spec, which describes a file, and returns the fs.FileInfo that the host answers with.
func (h *Host) info(ctx context.Context, op string, spec *fleetv1.FileSpec, where string) (fs.FileInfo, error) {
	answer, err := h.file(ctx, op, spec, where)
	if err != nil {
		return nil, err
	}
	if answer.GetInfo() == nil {
		return nil, h.opErr(op, fmt.Errorf("%s: the answer names no file info", where))
	}
	return fileInfo{info: answer.GetInfo()}, nil
}

// fileInfo is the fs.FileInfo of a file the host described.
type fileInfo struct {
	info *fleetv1.FileInfo
}

// Name returns the base name of the file.
func (i fileInfo) Name() string { return i.info.GetName() }

// Size returns the length of the file in bytes.
func (i fileInfo) Size() int64 { return i.info.GetSize() }

// Mode returns the file mode bits of the file.
func (i fileInfo) Mode() fs.FileMode { return fs.FileMode(i.info.GetMode()) }

// ModTime returns the modification time of the file.
func (i fileInfo) ModTime() time.Time { return i.info.GetModTime().AsTime() }

// IsDir reports whether the file is a directory.
func (i fileInfo) IsDir() bool { return i.info.GetIsDir() }

// Sys returns nil, since the host sends no underlying system data.
func (i fileInfo) Sys() any { return nil }

// fileEntry is the fs.DirEntry of an entry the host listed.
type fileEntry struct {
	info fileInfo
}

// Name returns the base name of the entry.
func (e fileEntry) Name() string { return e.info.Name() }

// IsDir reports whether the entry is a directory.
func (e fileEntry) IsDir() bool { return e.info.IsDir() }

// Type returns the type bits of the entry's mode.
func (e fileEntry) Type() fs.FileMode { return e.info.Mode().Type() }

// Info returns the file info that the host described for the entry.
func (e fileEntry) Info() (fs.FileInfo, error) { return e.info, nil }

// stopGate ends the gate holder that serves dir on the host, and leaves dir in place.
func (h *Host) stopGate(ctx context.Context, dir string) error {
	return h.gateStop(ctx, "gate stop", dir, false)
}

// killGate ends the gate holder that serves dir on the host without asking it, and leaves dir in place.
func (h *Host) killGate(ctx context.Context, dir string) error {
	return h.gateStop(ctx, "gate kill", dir, true)
}

// gateStop sends the host a gate_stop Work for dir, which asks the holder to stop, or ends it without asking when kill is
// set, as op names it.
func (h *Host) gateStop(ctx context.Context, op, dir string, kill bool) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_GateStop{GateStop: &fleetv1.GateStop{HolderDir: dir, Kill: kill}}}
	_, err := h.call(ctx, op, work)
	return err
}

// clearGate stops the gate holder that serves dir on the host, if one does, and removes dir.
func (h *Host) clearGate(ctx context.Context, dir string) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_GateClear{GateClear: &fleetv1.GateClear{HolderDir: dir}}}
	_, err := h.call(ctx, "gate clear", work)
	return err
}

// exitRecord asks the host for the exit record that the holder of dir left, and reports whether it left one.
func (h *Host) exitRecord(ctx context.Context, dir string) (holder.Exit, bool, error) {
	work := &fleetv1.Work{Kind: &fleetv1.Work_ExitRecord{ExitRecord: &fleetv1.ExitRecord{HolderDir: dir}}}
	res, err := h.call(ctx, "exit record", work)
	if err != nil {
		return holder.Exit{}, false, err
	}
	exit := res.GetExitRecord().GetExit()
	if exit == nil {
		return holder.Exit{}, false, nil
	}
	return exitOf(exit), true, nil
}

// exitOf returns the holder.Exit that the exit record exit holds.
func exitOf(exit *fleetv1.Exit) holder.Exit {
	out := holder.Exit{
		Reason:      holderReason(exit.GetExitReason()),
		Code:        int(exit.GetCode()),
		Signal:      exit.GetSignal(),
		StdoutEnd:   exit.GetStdoutEnd(),
		Stdout:      exit.GetStdout(),
		StdoutBytes: exit.GetStdoutBytes(),
		Stderr:      exit.GetStderr(),
		StderrBytes: exit.GetStderrBytes(),
		KeyLines:    exit.GetKeyLines(),
		MemoryKills: int(exit.GetMemoryKills()),
		CostUnread:  exit.GetCostUnread(),
	}
	if cost := exit.GetCost(); cost != nil {
		out.Cost = &holder.GateCost{
			Execution:        cost.GetExecution(),
			CPUUsec:          cost.GetCpuUsec(),
			PeakBytes:        cost.GetPeakBytes(),
			GPU:              gpuUseOf(cost.GetGpu()),
			LongestStallUsec: cost.LongestStallUsec,
			HeldUsec:         cost.HeldUsec,
		}
	}
	return out
}

// gpuUseOf returns the holder.GPUUse that the fleet/v1 GPUUse use holds, or nil for no GPU use.
func gpuUseOf(use *fleetv1.GPUUse) *holder.GPUUse {
	if use == nil {
		return nil
	}
	return &holder.GPUUse{GPUUsec: use.GetGpuUsec(), PeakVRAMBytes: use.GetPeakVramBytes()}
}

// holderReason returns the reason the holder's exit record gives for reason, which is "" when reason names none.
func holderReason(reason fleetv1.ExitReason) string {
	switch reason {
	case fleetv1.ExitReason_EXIT_REASON_EXITED:
		return holder.ReasonExited
	case fleetv1.ExitReason_EXIT_REASON_STOPPED:
		return holder.ReasonStopped
	case fleetv1.ExitReason_EXIT_REASON_LIMIT:
		return holder.ReasonLimit
	default:
		return ""
	}
}

// ReadRootedBatch extends a single rooted read. A peer predating the
// extension only answers the first file. Never infer empty files from it.
func (e *Exec) ReadRootedBatch(ctx context.Context, root string, files []hostexec.RootedFile) ([][]byte, error) {
	if !hostexec.FitsRootedBatch(files) {
		return nil, errors.New("fleethost: invalid rooted batch")
	}
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED_CHUNK,
		Root:      root,
		Name:      files[0].Name,
		FileSize:  files[0].Size,
	}
	for _, f := range files[1:] {
		spec.AdditionalFiles = append(spec.AdditionalFiles, &fleetv1.RootedFile{Name: f.Name, Size: f.Size})
	}
	answer, err := e.host.file(ctx, "read", spec, root)
	if err != nil {
		return nil, err
	}
	if len(answer.GetAdditionalData()) == 0 {
		return nil, nil
	}
	data := append([][]byte{answer.GetData()}, answer.GetAdditionalData()...)
	if len(data) != len(files) {
		return nil, errors.New("fleethost: incomplete rooted batch")
	}
	for i, d := range data {
		if int64(len(d)) != files[i].Size {
			return nil, fmt.Errorf("fleethost: invalid size for batch file %d", i)
		}
	}
	return data, nil
}
