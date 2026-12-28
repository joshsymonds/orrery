package fleethost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// Exec is the git and file-system operations of one remote host. It has the methods of hostexec.Host, which it runs
// through the host's inbox.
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
	return e.ReadRootedBounded(ctx, root, name, 0)
}

// ReadRootedBounded asks the node to enforce the byte limit before sending
// the file. A zero limit preserves ReadRooted's unlimited read.
func (e *Exec) ReadRootedBounded(ctx context.Context, root, name string, limit uint32) ([]byte, error) {
	spec := &fleetv1.FileSpec{
		Operation: fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED,
		MaxBytes:  limit,
		Root:      root,
		Name:      name,
	}
	answer, err := e.host.file(ctx, "read", spec, filepath.Join(root, name))
	if err != nil {
		return nil, err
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

// exitOf returns the holder.Exit that the exit record exit holds.
func exitOf(exit *fleetv1.Exit) holder.Exit {
	return holder.Exit{
		Reason:      holderReason(exit.GetExitReason()),
		Code:        int(exit.GetCode()),
		Signal:      exit.GetSignal(),
		StdoutEnd:   exit.GetStdoutEnd(),
		Stderr:      exit.GetStderr(),
		StderrBytes: exit.GetStderrBytes(),
		MemoryKills: int(exit.GetMemoryKills()),
	}
}

// holderReason returns the reason the holder's exit record gives for reason, which is "" when reason names none.
func holderReason(reason fleetv1.ExitReason) string {
	switch reason {
	case fleetv1.ExitReason_EXIT_REASON_EXITED:
		return holder.ReasonExited
	case fleetv1.ExitReason_EXIT_REASON_STOPPED:
		return holder.ReasonStopped
	default:
		return ""
	}
}

// RunCommand contacts one durable command spool through the authenticated inbox.
func (e *Exec) RunCommand(ctx context.Context, q *fleetv1.CommandWork) (*fleetv1.CommandAnswer, error) {
	res, err := e.host.call(ctx, "command", &fleetv1.Work{Kind: &fleetv1.Work_RunCommand{RunCommand: q}})
	if err != nil {
		return nil, err
	}
	if res.GetRunCommand() == nil {
		return nil, e.host.missing("command")
	}
	return res.GetRunCommand(), nil
}

// TakeKeeper can restrict calls to the connection on which a caller
// established the host identity.
type TakeKeeper interface {
	PinTake(context.Context, string) (context.Context, context.CancelFunc, error)
}

// PinTake ends the returned context on disconnect and prevents dispatch
// on any successor connection, even if the host name is unchanged.
func (e *Exec) PinTake(ctx context.Context) (context.Context, context.CancelFunc, error) {
	k, ok := e.host.cfg.Keeper.(TakeKeeper)
	if !ok {
		return nil, nil, errors.New("fleet keeper cannot pin connections")
	}
	bound, cancel, err := k.PinTake(ctx, e.host.cfg.Name)
	if err != nil {
		return nil, nil, e.host.opErr("pin connection", err)
	}
	return bound, cancel, nil
}
