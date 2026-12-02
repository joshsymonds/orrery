package fleethost

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"path/filepath"
	"sync"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
)

// holdersName is the directory under a state directory that holds the session holders, as holder and node name it.
const holdersName = "holders"

// opBound is how long an op that has no context of its own waits for the host. It is the Bound that node.Client defaults to.
const opBound = node.DefaultBound

// retryWait is how long the end watch of a gate waits before it asks the host again, unless the gate's connection closes
// first. It is the interval node.Client waits between its retries, which is its Bound divided by five.
const retryWait = node.DefaultBound / 5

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
	spec := &fleetv1.FileSpec{Op: string(node.FileRead), Path: path}
	answer, err := e.host.file(ctx, "read", spec, path)
	if err != nil {
		return nil, err
	}
	return answer.GetData(), nil
}

// ReadRooted reads the regular file name inside root on the host. A file that is not regular fails with an error matching
// hostexec.ErrNotRegular.
func (e *Exec) ReadRooted(ctx context.Context, root, name string) ([]byte, error) {
	spec := &fleetv1.FileSpec{Op: string(node.FileReadRooted), Root: root, Name: name}
	answer, err := e.host.file(ctx, "read", spec, filepath.Join(root, name))
	if err != nil {
		return nil, err
	}
	return answer.GetData(), nil
}

// Stat describes the file at path on the host, following symlinks.
func (e *Exec) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	return e.host.info(ctx, "stat", &fleetv1.FileSpec{Op: string(node.FileStat), Path: path}, path)
}

// Lstat describes the file at path on the host without following a final symlink.
func (e *Exec) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	return e.host.info(ctx, "lstat", &fleetv1.FileSpec{Op: string(node.FileLstat), Path: path}, path)
}

// ReadDir lists the directory at path on the host.
func (e *Exec) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	spec := &fleetv1.FileSpec{Op: string(node.FileReadDir), Path: path}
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
	spec := &fleetv1.FileSpec{Op: string(node.FileWrite), Path: path, Data: data, Perm: uint32(perm)}
	_, err := e.host.file(ctx, "write", spec, path)
	return err
}

// Symlink makes link a symbolic link to target on the host.
func (e *Exec) Symlink(ctx context.Context, target, link string) error {
	spec := &fleetv1.FileSpec{Op: string(node.FileSymlink), Path: link, Target: target}
	_, err := e.host.file(ctx, "symlink", spec, link)
	return err
}

// MkdirTemp makes a new directory in dir on the host, named from pattern, and returns its path.
func (e *Exec) MkdirTemp(ctx context.Context, dir, pattern string) (string, error) {
	spec := &fleetv1.FileSpec{Op: string(node.FileMkdirTemp), Path: dir, Pattern: pattern}
	answer, err := e.host.file(ctx, "mkdirtemp", spec, dir)
	if err != nil {
		return "", err
	}
	return answer.GetPath(), nil
}

// MkdirAll makes path and any missing parents of it on the host.
func (e *Exec) MkdirAll(ctx context.Context, path string, perm fs.FileMode) error {
	spec := &fleetv1.FileSpec{Op: string(node.FileMkdirAll), Path: path, Perm: uint32(perm)}
	_, err := e.host.file(ctx, "mkdir", spec, path)
	return err
}

// Remove removes the file or empty directory at path on the host.
func (e *Exec) Remove(ctx context.Context, path string) error {
	_, err := e.host.file(ctx, "remove", &fleetv1.FileSpec{Op: string(node.FileRemove), Path: path}, path)
	return err
}

// RemoveAll removes path and everything under it on the host. A path that does not exist is not an error.
func (e *Exec) RemoveAll(ctx context.Context, path string) error {
	_, err := e.host.file(ctx, "removeall", &fleetv1.FileSpec{Op: string(node.FileRemoveAll), Path: path}, path)
	return err
}

// EvalSymlinks returns path on the host with every symlink in it resolved.
func (e *Exec) EvalSymlinks(ctx context.Context, path string) (string, error) {
	spec := &fleetv1.FileSpec{Op: string(node.FileEvalSymlinks), Path: path}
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

// Launch starts the child cfg describes under a holder on the host, and returns it once the holder is attached. A launch
// needs a state directory, which the holder's directory is computed from, and it fails on a LimitSignal, which is a test seam
// that does not travel to the host. A host whose gate holder of the session is live already answers RESULT_CODE_HOLDER_LIVE,
// and Launch reattaches that holder under cfg's scope rather than failing.
func (e *Exec) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	host := e.host
	switch {
	case cfg.StateDir == "":
		return nil, fmt.Errorf("fleethost: launch of %s on %s names no state directory", cfg.Session, host.cfg.Name)
	case cfg.LimitSignal != "":
		return nil, fmt.Errorf("fleethost: launch of %s on %s names a limit signal, which a remote launch cannot carry",
			cfg.Session, host.cfg.Name)
	}
	dir, err := holder.SessionDir(filepath.Join(cfg.StateDir, holdersName), cfg.Session)
	if err != nil {
		return nil, fmt.Errorf("fleethost: launch of %s on %s: %w", cfg.Session, host.cfg.Name, err)
	}
	if clearErr := host.clearGate(ctx, dir); clearErr != nil {
		return nil, clearErr
	}
	spec := &fleetv1.GateSpec{
		Scope:    cfg.Scope,
		StateDir: cfg.StateDir,
		Session:  cfg.Session,
		Path:     cfg.Path,
		Args:     cfg.Args,
		Dir:      cfg.Dir,
		Env:      cfg.Env,
		Limit:    int64(cfg.Limit),
		Tail:     int64(cfg.Tail),
	}
	work := &fleetv1.Work{Kind: &fleetv1.Work_GateLaunch{GateLaunch: &fleetv1.GateLaunch{Gate: spec}}}
	res, err := host.call(ctx, "gate launch", work)
	if res.GetResultCode() == fleetv1.ResultCode_RESULT_CODE_HOLDER_LIVE {
		return e.Reattach(ctx, dir, cfg.Scope)
	}
	if err != nil {
		return nil, err
	}
	process, err := host.attachGate(ctx, host.newGateLink(dir, cfg.Scope))
	if err != nil {
		// The failed attach stops the gate's holder, and dir stays. A child that ended before the attach has its exit record in
		// dir, and the engine reads the gate's outcome from that record when its launch fails, so clearing dir would turn a gate
		// that ran into a launch that never did. The engine clears dir itself when the record shows no outcome.
		cleanCtx, cancel := host.bound(context.WithoutCancel(ctx))
		defer cancel()
		return nil, errors.Join(host.opErr("launch "+cfg.Session, err), host.stopGate(cleanCtx, dir))
	}
	return process, nil
}

// Reattach takes over the gate holder that serves dir on the host, launched under scope, through a gate_attach link. It fails
// with an error matching hostexec.ErrGone when no holder holds the session.
func (e *Exec) Reattach(ctx context.Context, dir, scope string) (hostexec.Held, error) {
	process, err := e.host.attachGate(ctx, e.host.newGateLink(dir, scope))
	if err != nil {
		return nil, fmt.Errorf("fleethost: reattach %s on %s: %w", dir, e.host.cfg.Name, err)
	}
	return process, nil
}

// Stop ends the holder that serves dir on the host and leaves dir in place. A dir with no holder is not an error.
func (e *Exec) Stop(ctx context.Context, dir string) error {
	return e.host.stopGate(ctx, dir)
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
	work := &fleetv1.Work{Kind: &fleetv1.Work_KillLeftovers{KillLeftovers: &fleetv1.KillLeftovers{HolderDir: dir}}}
	_, err := e.host.call(ctx, "kill leftovers", work)
	return err
}

// send runs work for op on the host once, through the Keeper, and returns the Result the host gives it. A Result that is not
// ok is returned with the error it names, so a caller may accept a failed Result that carries an answer it adopts.
func (h *Host) send(ctx context.Context, op string, work *fleetv1.Work) (*fleetv1.Result, error) {
	res, err := h.cfg.Keeper.CallHost(ctx, h.cfg.Name, work)
	if err != nil {
		return nil, h.opErr(op, err)
	}
	if res.GetOk() {
		return res, nil
	}
	return res, h.failure(op, res)
}

// call runs work for op on the host, and while the Keeper refuses it because the host holds no open Take or is behind, waits
// until the host is ready and asks again. The call ends only when the host answers or ctx ends: a host that reads offline is
// waited for like any other, so a caller that cannot end its ctx is held until its host returns or the caller stops. A failure
// the host gave ends the call with that failure, returned with the Result that carries it. When ctx ends first, the error is
// the refusal that matches holderhost.ErrUnreachable, joined with ctx's error.
func (h *Host) call(ctx context.Context, op string, work *fleetv1.Work) (*fleetv1.Result, error) {
	for {
		res, err := h.send(ctx, op, work)
		if !errors.Is(err, holderhost.ErrUnreachable) {
			return res, err
		}
		if waitErr := h.awaitReady(ctx); waitErr != nil {
			return nil, errors.Join(err, waitErr)
		}
	}
}

// failure returns the error of a Result that is not ok, for op on the host. The Code of the Result names a holder class, as
// node.Code names it, and the error wraps the holder error of that class, as the node Client's respErr does. Any other Code
// leaves the error the Result's Detail.
func (h *Host) failure(op string, res *fleetv1.Result) error {
	detail := res.GetDetail()
	switch res.GetCode() {
	case string(node.CodeGone):
		return h.opErr(op, fmt.Errorf("%s: %w", detail, holder.ErrGone))
	case string(node.CodeUnattachable):
		return h.opErr(op, fmt.Errorf("%s: %w", detail, holder.ErrUnattachable))
	case string(node.CodeNoAnswer):
		return h.opErr(op, fmt.Errorf("%s: %w: %w", detail, holder.ErrUnattachable, holder.ErrNoAnswer))
	}
	return h.opErr(op, errors.New(detail))
}

// opErr names the op and the host in err.
func (h *Host) opErr(op string, err error) error {
	return fmt.Errorf("fleethost: %s on %s: %w", op, h.cfg.Name, err)
}

// missing returns the error of an answer that carries no result of op's kind.
func (h *Host) missing(op string) error {
	return h.opErr(op, errors.New("the answer names no result of its kind"))
}

// awaitReady waits until the Keeper reports the host ready to take work, and returns nil then. It returns ctx's error, wrapped,
// when ctx ends first. A host that is ready at the call is returned at once, so the caller asks it again with no wait.
func (h *Host) awaitReady(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("fleethost: wait for %s: %w", h.cfg.Name, err)
	}
	ready, changed := h.cfg.Keeper.Ready(h.cfg.Name)
	if ready {
		return nil
	}
	select {
	case <-ctx.Done():
		return fmt.Errorf("fleethost: wait for %s to be ready: %w", h.cfg.Name, ctx.Err())
	case <-changed:
		return nil
	}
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
	if errno := answer.GetErrno(); errno != "" {
		return nil, h.errnoErr(op, where, errno)
	}
	return answer, nil
}

// errnoErr returns the error of the fs kind that errno names, for op on where, as os returns it, or hostexec.ErrNotRegular.
func (h *Host) errnoErr(op, where, errno string) error {
	var kind error
	switch errno {
	case string(node.ErrnoNotExist):
		kind = fs.ErrNotExist
	case string(node.ErrnoExist):
		kind = fs.ErrExist
	case string(node.ErrnoPermission):
		kind = fs.ErrPermission
	case string(node.ErrnoNotRegular):
		return fmt.Errorf("%w: %s", hostexec.ErrNotRegular, where)
	default:
		return h.opErr(op, fmt.Errorf("%s: the host names an unknown errno %q", where, errno))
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
	work := &fleetv1.Work{Kind: &fleetv1.Work_GateStop{GateStop: &fleetv1.GateStop{HolderDir: dir}}}
	_, err := h.call(ctx, "gate stop", work)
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
		Reason:      exit.GetReason(),
		Code:        int(exit.GetCode()),
		Signal:      exit.GetSignal(),
		StdoutEnd:   exit.GetStdoutEnd(),
		Stdout:      exit.GetStdout(),
		Stderr:      exit.GetStderr(),
		KeyLines:    exit.GetKeyLines(),
		MemoryKills: int(exit.GetMemoryKills()),
		CostUnread:  exit.GetCostUnread(),
	}
	if cost := exit.GetCost(); cost != nil {
		out.Cost = &holder.GateCost{CPUUsec: cost.GetCpuUsec(), PeakBytes: cost.GetPeakBytes()}
	}
	return out
}

// gateEnded reports whether the gate holder of dir has ended on the host, and the exit record it left once it has, or nil
// when it left none.
func (h *Host) gateEnded(ctx context.Context, dir string) (*holder.Exit, bool, error) {
	alive, err := h.HolderAlive(ctx, dir)
	if err != nil || alive {
		return nil, false, err
	}
	exit, found, err := h.exitRecord(ctx, dir)
	if err != nil {
		return nil, false, err
	}
	if !found {
		return nil, true, nil
	}
	return &exit, true, nil
}

// attachGate takes over the gate holder that link reaches, as holder.ReattachLink does. While the host cannot be reached, it
// waits until the host is ready and attaches again, until the host answers or ctx ends, as call does.
func (h *Host) attachGate(ctx context.Context, link *gateLink) (*holder.Process, error) {
	for {
		process, _, err := holder.ReattachLink(ctx, link, 0, holder.WireVersion)
		if err == nil {
			return process, nil
		}
		if !errors.Is(err, holderhost.ErrUnreachable) {
			return nil, fmt.Errorf("fleethost: attach the gate holder: %w", err)
		}
		if waitErr := h.awaitReady(ctx); waitErr != nil {
			return nil, errors.Join(err, waitErr)
		}
	}
}

// gateLink is the holder.Link of one gate's holder on the host, the holder that serves the directory holderDir names. Dial
// attaches it through gate_attach, and its end is learned by the end watch, as node.Client's gate link learns it.
type gateLink struct {
	host      *Host
	holderDir string
	scope     string
	// lost receives each time a connection that Dial returned closes, so the end watch asks whether the holder has ended.
	lost chan struct{}
	// watch starts the end watch, on the first call of Done.
	watch sync.Once
	// done closes once the holder has ended, and exit and found are set before it closes.
	done  chan struct{}
	exit  holder.Exit
	found bool
}

var _ holder.Link = (*gateLink)(nil)
var _ holder.HostLeaver = (*gateLink)(nil)

// newGateLink returns the gateLink of the gate holder that serves dir on the host, launched under scope.
func (h *Host) newGateLink(dir, scope string) *gateLink {
	return &gateLink{host: h, holderDir: dir, scope: scope, lost: make(chan struct{}, 1), done: make(chan struct{})}
}

// Dial asks the host to splice a connection onto the socket of the gate holder, and returns the connection once the host
// answers that the splice is made. The connection stays open after ctx ends.
func (l *gateLink) Dial(ctx context.Context) (net.Conn, error) {
	host := l.host
	attach := &fleetv1.GateAttach{HolderDir: l.holderDir, Scope: l.scope}
	work := &fleetv1.Work{Kind: &fleetv1.Work_GateAttach{GateAttach: attach}}
	conn, res, err := host.cfg.Keeper.Link(ctx, host.cfg.Name, work)
	if err != nil {
		return nil, host.opErr("gate attach", err)
	}
	if !res.GetOk() {
		return nil, host.failure("gate attach", res)
	}
	if conn == nil {
		return nil, host.missing("gate attach")
	}
	return &gateConn{Conn: conn, lost: l.lost}, nil
}

// Done returns the channel that closes once the holder has ended. The first call starts the end watch.
func (l *gateLink) Done() <-chan struct{} {
	l.watch.Do(func() { go l.watchGateEnd() })
	return l.done
}

// Exit returns the holder's exit record, and whether the holder wrote one. It is meaningful once Done has closed.
func (l *gateLink) Exit() (holder.Exit, bool) {
	return l.exit, l.found
}

// HostLeft returns the host's name, and false: the end watch of a gate never finds the host gone without its answer.
func (l *gateLink) HostLeft() (string, bool) {
	return l.host.cfg.Name, false
}

// watchGateEnd learns the end of the gate's holder, and then closes done. Each time a connection to the holder closes, as the
// holder's end closes it, and after each retry wait, it asks the host whether the holder lives. Once the holder does not, it
// reads the exit record the holder left, and closes done.
func (l *gateLink) watchGateEnd() {
	host := l.host
	for {
		select {
		case <-l.lost:
		case <-host.cfg.Clock.After(retryWait):
		}
		exit, ended, err := host.gateEnded(context.Background(), l.holderDir)
		if err != nil {
			host.cfg.Logger.Debug("fleethost: gate end watch", "host", host.cfg.Name, "dir", l.holderDir, "err", err)
			continue
		}
		if ended {
			if exit != nil {
				l.exit, l.found = *exit, true
			}
			close(l.done)
			return
		}
	}
}

// gateConn is a connection that a gate's link dialed to the holder. Its close sends on the link's lost, so the link's end
// watch asks whether the holder has ended: a Process closes its connection when the holder's stream ends, and when the
// connection fails.
type gateConn struct {
	net.Conn
	lost chan<- struct{}
}

// Close closes the connection, and tells the end watch that a connection to the holder has closed.
func (c *gateConn) Close() error {
	select {
	case c.lost <- struct{}{}:
	default:
	}
	if err := c.Conn.Close(); err != nil {
		return fmt.Errorf("fleethost: close the gate holder's connection: %w", err)
	}
	return nil
}
