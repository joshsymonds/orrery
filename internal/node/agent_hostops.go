package node

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// startTimeIndex is the index of field 22, the start time, among the stat fields after the command name, which begin at
// field 3.
const startTimeIndex = 22 - 3

// git answers with the result of the git run that spec describes, which the agent's Local runs inside its allowed
// directories, with spec's WaitDelay. A run that git ends with a non-zero exit, or a kill, answers with git's exit
// code, stdout and stderr. A git that could not start answers with Started false, and the Result's detail says why.
func (a *Agent) git(ctx context.Context, spec *fleetv1.GitSpec, result *fleetv1.Result) error {
	if spec == nil {
		return errors.New("node: git op names no git run")
	}
	if err := a.checkPaths(spec.GetDir()); err != nil {
		return err
	}
	out, err := a.cfg.Local.Git(ctx, hostexec.GitCall{
		Dir:       spec.GetDir(),
		Args:      spec.GetArgs(),
		Env:       spec.GetEnv(),
		Stdin:     spec.GetStdin(),
		Remote:    spec.GetRemote(),
		WaitDelay: time.Duration(spec.GetWaitDelay()),
	})
	var gitErr *hostexec.GitError
	switch {
	case err == nil:
		result.Answer = &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{Started: true, Stdout: out}}
	case errors.As(err, &gitErr):
		result.Answer = &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{
			Started:  true,
			ExitCode: int64(gitErr.ExitCode),
			Stdout:   gitErr.Stdout,
			Stderr:   gitErr.Stderr,
		}}
	default:
		result.Answer = &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{}}
		result.Detail = err.Error()
	}
	return nil
}

// command answers with the result of the program run that spec describes, which the agent's Local runs inside its
// allowed directories. A program that exits non-zero, or is killed, answers with its exit code, stdout and stderr. A
// program that could not start answers with Started false, and the Result's detail says why.
func (a *Agent) command(ctx context.Context, spec *fleetv1.CommandSpec, result *fleetv1.Result) error {
	if spec == nil {
		return errors.New("node: command op names no command")
	}
	if err := a.checkPaths(spec.GetDir()); err != nil {
		return err
	}
	out, err := a.cfg.Local.Command(ctx, hostexec.CommandCall{Dir: spec.GetDir(), Argv: spec.GetArgv()})
	var cmdErr *hostexec.CommandError
	switch {
	case err == nil:
		result.Answer = &fleetv1.Result_Command{Command: &fleetv1.CommandAnswer{Started: true, Stdout: out}}
	case errors.As(err, &cmdErr):
		result.Answer = &fleetv1.Result_Command{Command: &fleetv1.CommandAnswer{
			Started:  true,
			ExitCode: int64(cmdErr.ExitCode),
			Stdout:   cmdErr.Stdout,
			Stderr:   cmdErr.Stderr,
		}}
	default:
		result.Answer = &fleetv1.Result_Command{Command: &fleetv1.CommandAnswer{}}
		result.Detail = err.Error()
	}
	return nil
}

// file answers with the result of the file-system method that spec names, which the agent's Local calls inside its
// allowed directories. An fs error of a kind FileErrno names is answered in the result's error, and any other error
// fails.
func (a *Agent) file(ctx context.Context, spec *fleetv1.FileSpec, result *fleetv1.Result) error {
	if spec == nil {
		return errors.New("node: file op names no file spec")
	}
	// The node's private state is an authorized scratch parent. Never let
	// the local OS choose a global temp directory for a remote operation.
	if spec.GetOperation() == fleetv1.FileOperation_FILE_OPERATION_MKDIR_TEMP && spec.GetPath() == "" {
		spec = &fleetv1.FileSpec{Operation: spec.GetOperation(), Path: a.cfg.StateDir, Pattern: spec.GetPattern()}
	}
	if err := a.checkFile(spec); err != nil {
		return err
	}
	answer, err := a.runFile(ctx, spec)
	if err != nil {
		errno := fileErrno(err)
		if errno == fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED {
			return err
		}
		answer = &fleetv1.FileAnswer{Error: errno}
	}
	result.Answer = &fleetv1.Result_File{File: answer}
	return nil
}

// checkFile returns nil when every path that spec names lies under one of the agent's allowed directories, or, for an op
// that only reads, in a place checkRead allows. A read rooted names its root, which the read opens without following a
// symlink. A symlink names its link, and the path its target points at.
func (a *Agent) checkFile(spec *fleetv1.FileSpec) error {
	switch op := spec.GetOperation(); op {
	case fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED, fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED_CHUNK:
		return a.checkRead(op, spec.GetRoot())
	case fleetv1.FileOperation_FILE_OPERATION_READ, fleetv1.FileOperation_FILE_OPERATION_STAT,
		fleetv1.FileOperation_FILE_OPERATION_LSTAT, fleetv1.FileOperation_FILE_OPERATION_READ_DIR,
		fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS:
		return a.checkRead(op, spec.GetPath())
	case fleetv1.FileOperation_FILE_OPERATION_SYMLINK:
		if err := a.checkPaths(spec.GetPath()); err != nil {
			return err
		}
		target, err := linkTarget(spec.GetPath(), spec.GetTarget())
		if err != nil {
			return err
		}
		return a.checkPaths(target)
	default:
		return a.checkPaths(spec.GetPath())
	}
}

// linkTarget returns the path that a symlink at link to target points at. A relative target is taken from the directory
// that link lies in, as the kernel takes it, so that directory is resolved first. link is absolute, since checkFile
// checks it first.
func linkTarget(link, target string) (string, error) {
	if filepath.IsAbs(target) {
		return target, nil
	}
	parent := "/"
	if i := strings.LastIndexByte(link, '/'); i > 0 {
		resolved, err := resolvePath(link[:i])
		if err != nil {
			return "", err
		}
		parent = resolved
	}
	return parent + "/" + target, nil
}

// runFile calls the one file-system method that spec names on the agent's Local, and returns the answer it gives. An op
// that names no method this agent serves is an error.
func (a *Agent) runFile(ctx context.Context, spec *fleetv1.FileSpec) (*fleetv1.FileAnswer, error) {
	switch spec.GetOperation() {
	case fleetv1.FileOperation_FILE_OPERATION_READ,
		fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED,
		fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED_CHUNK,
		fleetv1.FileOperation_FILE_OPERATION_STAT,
		fleetv1.FileOperation_FILE_OPERATION_LSTAT,
		fleetv1.FileOperation_FILE_OPERATION_READ_DIR,
		fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS:
		return a.readFile(ctx, spec)
	case fleetv1.FileOperation_FILE_OPERATION_WRITE, fleetv1.FileOperation_FILE_OPERATION_SYMLINK,
		fleetv1.FileOperation_FILE_OPERATION_MKDIR_TEMP, fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL,
		fleetv1.FileOperation_FILE_OPERATION_REMOVE, fleetv1.FileOperation_FILE_OPERATION_REMOVE_ALL:
		return a.changeFile(ctx, spec)
	default:
		return nil, fmt.Errorf("node: file op %s is not served", spec.GetOperation())
	}
}

// readFile calls the method that reads or describes what spec names. It returns what the method returned, with its fs
// errors kept for fileErrno.
func (a *Agent) readFile(ctx context.Context, spec *fleetv1.FileSpec) (*fleetv1.FileAnswer, error) {
	files := a.cfg.Local
	switch spec.GetOperation() {
	case fleetv1.FileOperation_FILE_OPERATION_READ:
		data, err := files.ReadFile(ctx, spec.GetPath())
		return &fleetv1.FileAnswer{Data: data}, fileErr(err)
	case fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED_CHUNK:
		if len(spec.GetAdditionalFiles()) != 0 {
			return a.readRootedBatch(ctx, spec)
		}
		data, err := files.ReadRootedChunk(ctx, spec.GetRoot(), spec.GetName(), spec.GetOffset(), spec.GetFileSize())
		return &fleetv1.FileAnswer{Data: data}, fileErr(err)
	case fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED:
		data, err := files.ReadRootedLimit(spec.GetRoot(), spec.GetName(), spec.GetMaxBytes())
		return &fleetv1.FileAnswer{Data: data}, fileErr(err)
	case fleetv1.FileOperation_FILE_OPERATION_STAT:
		return infoAnswer(files.Stat(ctx, spec.GetPath()))
	case fleetv1.FileOperation_FILE_OPERATION_LSTAT:
		return infoAnswer(files.Lstat(ctx, spec.GetPath()))
	case fleetv1.FileOperation_FILE_OPERATION_READ_DIR:
		return entriesAnswer(files.ReadDir(ctx, spec.GetPath()))
	default: // FILE_OPERATION_EVAL_SYMLINKS, the only other op readFile is called with.
		resolved, err := files.EvalSymlinks(ctx, spec.GetPath())
		return &fleetv1.FileAnswer{Path: resolved}, fileErr(err)
	}
}

// changeFile calls the method that writes or removes what spec names. It returns the path a mkdir-temp made, and no value
// for the other methods.
func (a *Agent) changeFile(ctx context.Context, spec *fleetv1.FileSpec) (*fleetv1.FileAnswer, error) {
	files := a.cfg.Local
	perm := fs.FileMode(spec.GetPerm())
	switch spec.GetOperation() {
	case fleetv1.FileOperation_FILE_OPERATION_WRITE:
		return &fleetv1.FileAnswer{}, fileErr(files.WriteFile(ctx, spec.GetPath(), spec.GetData(), perm))
	case fleetv1.FileOperation_FILE_OPERATION_SYMLINK:
		return &fleetv1.FileAnswer{}, fileErr(files.Symlink(ctx, spec.GetTarget(), spec.GetPath()))
	case fleetv1.FileOperation_FILE_OPERATION_MKDIR_TEMP:
		made, err := files.MkdirTemp(ctx, spec.GetPath(), spec.GetPattern())
		return &fleetv1.FileAnswer{Path: made}, fileErr(err)
	case fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL:
		return &fleetv1.FileAnswer{}, fileErr(files.MkdirAll(ctx, spec.GetPath(), perm))
	case fleetv1.FileOperation_FILE_OPERATION_REMOVE:
		return &fleetv1.FileAnswer{}, fileErr(files.Remove(ctx, spec.GetPath()))
	default: // FILE_OPERATION_REMOVE_ALL, the only other op changeFile is called with.
		return &fleetv1.FileAnswer{}, fileErr(files.RemoveAll(ctx, spec.GetPath()))
	}
}

// infoAnswer is the answer of a stat or lstat that returned info and err.
func infoAnswer(info fs.FileInfo, err error) (*fleetv1.FileAnswer, error) {
	if err != nil {
		return nil, fileErr(err)
	}
	return &fleetv1.FileAnswer{Info: protoFileInfo(info)}, nil
}

// entriesAnswer is the answer of a read-dir that returned entries and err. Each entry's info is read, as the answer
// lists it.
func entriesAnswer(entries []fs.DirEntry, err error) (*fleetv1.FileAnswer, error) {
	if err != nil {
		return nil, fileErr(err)
	}
	answer := &fleetv1.FileAnswer{Entries: make([]*fleetv1.FileInfo, 0, len(entries))}
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, fileErr(infoErr)
		}
		answer.Entries = append(answer.Entries, protoFileInfo(info))
	}
	return answer, nil
}

// fileErr names err as a file op's error, so that its message says where it came from. A nil err stays nil, and fileErrno
// still matches the error it wraps.
func fileErr(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("node: file op: %w", err)
}

// fileErrno returns the FileErrno of the kind of fs error err is, or FILE_ERRNO_UNSPECIFIED when err is none of the
// kinds FileErrno names.
func fileErrno(err error) fleetv1.FileErrno {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST
	case errors.Is(err, fs.ErrExist):
		return fleetv1.FileErrno_FILE_ERRNO_EXIST
	case errors.Is(err, fs.ErrPermission):
		return fleetv1.FileErrno_FILE_ERRNO_PERMISSION
	case errors.Is(err, hostexec.ErrNotRegular):
		return fleetv1.FileErrno_FILE_ERRNO_NOT_REGULAR
	default:
		return fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED
	}
}

// gateLaunch starts the child that gate describes under a holder, and detaches from it, as the agent's Local launches
// it. The gate's directory and its state directory must lie in the agent's allowed directories. A gate whose session
// has a live holder fails with HOLDER_LIVE, and starts no child. An empty gate directory is the agent's working
// directory, which the child inherits, so that is the directory checked.
func (a *Agent) gateLaunch(ctx context.Context, gate *fleetv1.GateSpec) error {
	if gate == nil {
		return errors.New("node: gate launch names no gate")
	}
	dir := gate.GetDir()
	if dir == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("node: working directory: %w", err)
		}
		dir = cwd
	}
	paths := []string{dir}
	if gate.GetStateDir() != "" {
		paths = append(paths, gate.GetStateDir())
	}
	if err := a.checkPaths(paths...); err != nil {
		return err
	}
	live, err := a.sessionLive(gate.GetStateDir(), gate.GetSession())
	if err != nil {
		return err
	}
	if live {
		return holderLive(gate.GetSession())
	}
	held, err := a.cfg.Local.Launch(ctx, gateLaunchOf(gate))
	if err != nil {
		return fmt.Errorf("node: launch gate %s: %w", gate.GetSession(), err)
	}
	if detachErr := held.Detach(); detachErr != nil {
		a.cfg.Logger.WarnContext(ctx, "node: detach a launched gate", "session", gate.GetSession(), "err", detachErr)
	}
	return nil
}

// gateLaunchOf returns the hostexec.Launch that starts the child gate describes, as gateLaunch makes it. The gate's stall
// point and the number of passing runs it is read from are carried as the controller sent them.
func gateLaunchOf(gate *fleetv1.GateSpec) hostexec.Launch {
	return hostexec.Launch{
		Scope:          gate.GetScope(),
		StateDir:       gate.GetStateDir(),
		Session:        gate.GetSession(),
		Path:           gate.GetPath(),
		Args:           gate.GetArgs(),
		Dir:            gate.GetDir(),
		Env:            gate.GetEnv(),
		Limit:          time.Duration(gate.GetLimit()),
		Tail:           int(gate.GetTail()),
		StallPoint:     time.Duration(gate.GetStallPointUsec()) * time.Microsecond,
		StallPointRuns: int(gate.GetStallPointRuns()),
	}
}

// sessionLive reports whether the holder of session is live under stateDir. An empty stateDir holds no holder of the
// session, since a launch with none makes a fresh directory for it.
func (a *Agent) sessionLive(stateDir, session string) (bool, error) {
	if stateDir == "" {
		return false, nil
	}
	dir, err := a.cfg.Local.SessionDir(filepath.Join(stateDir, holdersName), session)
	if err != nil {
		return false, fmt.Errorf("node: holder of session %s: %w", session, err)
	}
	live, err := holder.Live(dir)
	if err != nil {
		return false, fmt.Errorf("node: holder of session %s: %w", session, err)
	}
	return live, nil
}

// gateStop ends the holder of the gate directory dir and leaves dir in place, as the agent's Local stops it. When kill is
// set it ends the holder without asking it, as the agent's Local kills it, since a holder that withholds its answer never
// answers a stop.
func (a *Agent) gateStop(ctx context.Context, dir string, kill bool) error {
	if err := a.checkPaths(dir); err != nil {
		return err
	}
	if kill {
		if err := a.cfg.Local.Kill(ctx, dir); err != nil {
			return fmt.Errorf("node: kill gate %s: %w", dir, err)
		}
		return nil
	}
	if err := a.cfg.Local.Stop(ctx, dir); err != nil {
		return fmt.Errorf("node: stop gate %s: %w", dir, err)
	}
	return nil
}

// gateClear stops the holder of the gate directory dir and removes dir, as the agent's Local clears it.
func (a *Agent) gateClear(ctx context.Context, dir string) error {
	if err := a.checkPaths(dir); err != nil {
		return err
	}
	if err := a.cfg.Local.Clear(ctx, dir); err != nil {
		return fmt.Errorf("node: clear gate %s: %w", dir, err)
	}
	return nil
}

// exitRecord answers with the exit record that the holder of the gate directory dir left, when it left one.
func (a *Agent) exitRecord(dir string, result *fleetv1.Result) error {
	if err := a.checkPaths(dir); err != nil {
		return err
	}
	exit, found := a.cfg.Local.ExitRecord(dir)
	var record *holder.Exit
	if found {
		record = &exit
	}
	result.Answer = &fleetv1.Result_ExitRecord{ExitRecord: exitAnswer(record)}
	return nil
}

// killLeftovers kills the processes that the child of the gate directory dir left running, as the agent's Local does.
func (a *Agent) killLeftovers(dir string) error {
	if err := a.checkPaths(dir); err != nil {
		return err
	}
	if err := a.cfg.Local.KillLeftovers(dir); err != nil {
		return fmt.Errorf("node: kill the leftovers of gate %s: %w", dir, err)
	}
	return nil
}

// holderAlive answers in Alive whether the holder of the gate directory dir lives, which is whether its session lock is
// held. A directory with no holder answers false.
func (a *Agent) holderAlive(dir string, result *fleetv1.Result) error {
	if err := a.checkPaths(dir); err != nil {
		return err
	}
	alive, err := holder.Live(dir)
	if err != nil {
		return fmt.Errorf("node: holder of %s: %w", dir, err)
	}
	result.Answer = &fleetv1.Result_HolderAlive{HolderAlive: &fleetv1.AliveAnswer{Alive: alive}}
	return nil
}

// processAlive reports whether the process with pid lives under the start time start, as grants.processAlive checks it on
// this machine: /proc must report the same start time for pid. A pid whose stat cannot be read counts as gone, so that a
// pid reused by another process is not the client. A start of 0 is one the controller could not read, for a client that
// runs on this machine, and any start time /proc reports for pid matches it.
func processAlive(pid int, start int64) bool {
	raw, err := readFileUnder("/proc", filepath.Join(strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	got, err := procStart(string(raw))
	return err == nil && (start == 0 || got == start)
}

// procStart returns field 22, the start time, of a /proc/PID/stat line. The command name is in parentheses and may hold
// spaces and parentheses, so the fields are counted after its last closing parenthesis.
func procStart(stat string) (int64, error) {
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, fmt.Errorf("node: stat has no command name: %q", stat)
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) <= startTimeIndex {
		return 0, fmt.Errorf("node: stat has %d fields after its command name", len(fields))
	}
	start, err := strconv.ParseInt(fields[startTimeIndex], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("node: start time of stat: %w", err)
	}
	return start, nil
}

// One root has already passed checkFile. Only flat, regular files of
// exactly the named sizes may share this read. Keep the same root check
// as the individual collector, even when the caller is an older daemon.
func (a *Agent) readRootedBatch(ctx context.Context, spec *fleetv1.FileSpec) (*fleetv1.FileAnswer, error) {
	files := make([]hostexec.RootedFile, 1, 1+len(spec.GetAdditionalFiles()))
	files[0] = hostexec.RootedFile{Name: spec.GetName(), Size: spec.GetFileSize()}
	for _, f := range spec.GetAdditionalFiles() {
		files = append(files, hostexec.RootedFile{Name: f.GetName(), Size: f.GetSize()})
	}
	if spec.GetOffset() != 0 || !hostexec.FitsRootedBatch(files) {
		return nil, errors.New("node: invalid rooted batch")
	}
	root := spec.GetRoot()
	resolved, err := a.cfg.Local.EvalSymlinks(ctx, root)
	if err != nil {
		return nil, fileErr(err)
	}
	if resolved != root {
		return nil, errors.New("node: noncanonical batch root")
	}
	var data [][]byte
	for _, f := range files {
		b, readErr := a.cfg.Local.ReadRootedChunk(ctx, root, f.Name, 0, f.Size)
		if readErr != nil {
			return nil, fileErr(readErr)
		}
		data = append(data, b)
	}
	return &fleetv1.FileAnswer{Data: data[0], AdditionalData: data[1:]}, nil
}
