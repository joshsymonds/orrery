package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/exectest"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// conformanceEnv is the host that a case runs against, with the directories the case may use. root is a directory that
// the host may read and write, and that a child may run in. state is the state directory that the host's session holders
// live in.
type conformanceEnv struct {
	host  hostexec.Host
	root  string
	state string
	// orrery is the stand-in for the orrery binary the host runs, which a launch of hostexec.Orrery runs. Only the host's
	// own Local is given it: the controller side of a case never names it.
	orrery string
	// launched holds the session directories that a case launched through host, so runCase clears them while host serves.
	launched *[]string
}

// conformanceCase is one case of the table. Each case runs once against hostexec.NewLocal and once against an agentHost,
// on a fresh env of its own, and must pass under both.
type conformanceCase struct {
	name string
	run  func(t *testing.T, env conformanceEnv)
}

// conformanceCaseTable returns the table that TestRemoteHostConformance runs.
func conformanceCaseTable() []conformanceCase {
	return []conformanceCase{
		{"git success", caseGitSuccess},
		{"git failure", caseGitFailure},
		{"git that cannot start", caseGitCannotStart},
		{"git with a wait delay", caseGitWaitDelay},
		{"git held past its wait", caseGitHeldPastWait},
		{"read file", caseReadFile},
		{"read rooted", caseReadRooted},
		{"stat and lstat", caseStatAndLstat},
		{"read dir", caseReadDir},
		{"write file", caseWriteFile},
		{"symlink", caseSymlink},
		{"mkdir temp and mkdir all", caseMkdir},
		{"remove and remove all", caseRemove},
		{"eval symlinks", caseEvalSymlinks},
		{"file errors match fs kinds", caseFileErrors},
		{"session dir", caseSessionDir},
		{"held launch", caseLaunch},
		{"held reattach", caseReattach},
		{"held stop", caseStop},
		{"held clear", caseClear},
		{"held exit record", caseExitRecord},
		{"held kills leftovers", caseKillLeftovers},
		{"held launch of the host's orrery", caseLaunchHostOrrery},
	}
}

// localEnv returns the env of a hostexec.Local whose orrery is hostOrrery's: a root and a state directory of its own,
// which the test removes. The state directory is the gates directory of a state directory, as it is for remoteEnv.
func localEnv(t *testing.T) conformanceEnv {
	t.Helper()
	orrery := hostOrrery(t)
	return conformanceEnv{
		host:     &hostexec.Local{Orrery: orrery},
		root:     t.TempDir(),
		state:    gatesDir(t, shortStateDir(t)),
		orrery:   orrery,
		launched: new([]string),
	}
}

// hostOrreryScript is the stand-in for a host's orrery binary: it runs as v2HeldScript does, then prints its arguments
// after "host orrery:" and exits 0.
const hostOrreryScript = "#!/bin/sh\n" + `echo ready > "$STARTED"; read -r _ < "$RELEASE"; echo "host orrery: $*"` + "\n"

// hostOrrery writes hostOrreryScript as a program named orrery in a directory of the test's own, which only the host's
// Local is told of, and returns its path.
func hostOrrery(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "orrery")
	exectest.WriteFile(t, path, []byte(hostOrreryScript), 0o700)
	return path
}

// remoteEnv returns the env of an agentHost: an Agent whose Answer and Link serve the case's calls, with the env's root
// and the agent's state directory as its allowed directories. The env's state directory is the gates directory under
// the agent's state directory, as gates lie on a host, so a gate's holder is not one that the agent finds by its session.
// No listener serves the agent, since a case calls Answer and Link directly.
func remoteEnv(t *testing.T) conformanceEnv {
	t.Helper()
	orrery := hostOrrery(t)
	local, stateDir := nodeLocal(t)
	root := t.TempDir()
	agent, err := NewAgent(AgentConfig{
		Controller: testController,
		WhoIs:      peerWhoIs{},
		Holders:    local,
		StateDir:   stateDir,
		Roots:      []string{root},
		ConfigDir:  t.TempDir(),
		ClaudeDir:  t.TempDir(),
		Secret:     testSecret,
		Local:      &hostexec.Local{Orrery: orrery},
	})
	if err != nil {
		t.Fatal(err)
	}
	return conformanceEnv{
		host:     agentHost{agent: agent},
		root:     root,
		state:    gatesDir(t, stateDir),
		orrery:   orrery,
		launched: new([]string),
	}
}

// gatesDir makes the gates directory under the state directory state, and returns its path.
func gatesDir(t *testing.T, state string) string {
	t.Helper()
	dir := filepath.Join(state, "gates")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	return dir
}

// agentHost is the hostexec.Host of an Agent. Each call is a Work that Agent.Answer runs, or a link that Agent.Link serves,
// and each Result is turned into the value or the error that hostexec.Local returns for the same call. The held calls
// attach to a gate's holder through a holder.Link whose connections the agent splices.
type agentHost struct {
	agent *Agent
}

// Compile-time check that agentHost is a hostexec.Host.
var _ hostexec.Host = agentHost{}

// TestRemoteHostConformance runs each case of the table against hostexec.NewLocal and against an agentHost, and each case
// must pass under both. The held cases wait only on the child's own steps, through FIFOs, and never on a real clock.
func TestRemoteHostConformance(t *testing.T) {
	for _, c := range conformanceCaseTable() {
		t.Run(c.name, func(t *testing.T) {
			t.Run("Local", func(t *testing.T) { runCase(t, c, localEnv(t)) })
			t.Run("Agent", func(t *testing.T) { runCase(t, c, remoteEnv(t)) })
		})
	}
}

// answer runs work on the agent through Answer, and returns its Result and the error of a failed Result.
func (h agentHost) answer(ctx context.Context, work *fleetv1.Work) (*fleetv1.Result, error) {
	res := h.agent.Answer(ctx, work)
	return res, resultErr(res)
}

// resultErr returns the error of a failed Result, which matches holder.ErrGone when the agent found no holder, as Local's
// call does for the same session. It returns nil for an ok Result.
func resultErr(res *fleetv1.Result) error {
	if res.GetOk() {
		return nil
	}
	err := fmt.Errorf("agent refused the work with code %s: %s", res.GetCode(), res.GetDetail())
	if res.GetCode() == string(CodeGone) || res.GetCode() == connect.CodeNotFound.String() {
		return fmt.Errorf("%w: %w", holder.ErrGone, err)
	}
	return err
}

// exitCause returns the cause of a run that ended with code: the exit status, or a kill when a signal ended it, which is
// the code -1.
func exitCause(code int64) error {
	if code < 0 {
		return errors.New("killed by a signal")
	}
	return fmt.Errorf("exit status %d", code)
}

// Git runs the git call on the agent, and returns git's stdout untrimmed, as Local does. A run that git ended with a
// non-zero exit or a kill returns a *hostexec.GitError with the stdout and stderr git wrote. A git that could not start
// returns an error that is not one.
func (h agentHost) Git(ctx context.Context, call hostexec.GitCall) ([]byte, error) {
	spec := &fleetv1.GitSpec{
		Dir:       call.Dir,
		Args:      call.Args,
		Env:       call.Env,
		Stdin:     call.Stdin,
		Remote:    call.Remote,
		WaitDelay: int64(call.WaitDelay),
	}
	res, err := h.answer(ctx, &fleetv1.Work{Kind: &fleetv1.Work_Git{Git: &fleetv1.Git{Git: spec}}})
	if err != nil {
		return nil, err
	}
	git := res.GetGit()
	switch {
	case !git.GetStarted():
		return nil, fmt.Errorf("git could not start: %s", res.GetDetail())
	case git.GetExitCode() != 0:
		return git.GetStdout(), &hostexec.GitError{
			Args:     call.Args,
			ExitCode: int(git.GetExitCode()),
			Stdout:   git.GetStdout(),
			Stderr:   git.GetStderr(),
			Err:      exitCause(git.GetExitCode()),
		}
	}
	return git.GetStdout(), nil
}

// Command runs the program call on the agent, and returns its stdout untrimmed. A program that exited non-zero, or was
// killed, returns a *hostexec.CommandError, and a program that could not start returns an error that is not one.
func (h agentHost) Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	spec := &fleetv1.CommandSpec{Dir: call.Dir, Argv: call.Argv}
	res, err := h.answer(ctx, &fleetv1.Work{Kind: &fleetv1.Work_Command{Command: &fleetv1.Command{Command: spec}}})
	if err != nil {
		return nil, err
	}
	command := res.GetCommand()
	switch {
	case !command.GetStarted():
		return nil, fmt.Errorf("command could not start: %s", res.GetDetail())
	case command.GetExitCode() != 0:
		return command.GetStdout(), &hostexec.CommandError{
			Argv:     call.Argv,
			ExitCode: int(command.GetExitCode()),
			Stdout:   command.GetStdout(),
			Stderr:   command.GetStderr(),
			Err:      exitCause(command.GetExitCode()),
		}
	}
	return command.GetStdout(), nil
}

// errnoErr returns the error that errno names for op on where: the fs error of its kind, as os returns it, or
// hostexec.ErrNotRegular.
func errnoErr(errno FileErrno, op, where string) error {
	var kind error
	switch errno {
	case ErrnoNotExist:
		kind = fs.ErrNotExist
	case ErrnoExist:
		kind = fs.ErrExist
	case ErrnoPermission:
		kind = fs.ErrPermission
	case ErrnoNotRegular:
		return fmt.Errorf("%w: %s", hostexec.ErrNotRegular, where)
	default:
		return fmt.Errorf("%s %s: the agent names an unknown errno %q", op, where, errno)
	}
	return &fs.PathError{Op: op, Path: where, Err: kind}
}

// file runs the file op spec on the agent, and returns its answer. An op that the agent answers with an errno fails with
// the fs error of that kind, so errors.Is holds as it does for Local.
func (h agentHost) file(
	ctx context.Context, op string, spec *fleetv1.FileSpec, where string,
) (*fleetv1.FileAnswer, error) {
	res, err := h.answer(ctx, &fleetv1.Work{Kind: &fleetv1.Work_File{File: &fleetv1.File{File: spec}}})
	if err != nil {
		return nil, err
	}
	if errno := res.GetFile().GetErrno(); errno != "" {
		return nil, errnoErr(FileErrno(errno), op, where)
	}
	return res.GetFile(), nil
}

// answerInfo is the fs.FileInfo and fs.DirEntry of a file that the agent described, as its FileInfo proto carries it.
type answerInfo struct {
	info *fleetv1.FileInfo
}

// Name returns the base name of the file.
func (i answerInfo) Name() string { return i.info.GetName() }

// Size returns the length of the file in bytes.
func (i answerInfo) Size() int64 { return i.info.GetSize() }

// Mode returns the file mode bits of the file.
func (i answerInfo) Mode() fs.FileMode { return fs.FileMode(i.info.GetMode()) }

// ModTime returns the modification time of the file.
func (i answerInfo) ModTime() time.Time { return i.info.GetModTime().AsTime() }

// IsDir reports whether the file is a directory.
func (i answerInfo) IsDir() bool { return i.info.GetIsDir() }

// Sys returns nil, since the agent sends no underlying system data.
func (i answerInfo) Sys() any { return nil }

// Type returns the type bits of the entry's mode.
func (i answerInfo) Type() fs.FileMode { return i.Mode().Type() }

// Info returns the file info that the agent described for the entry.
func (i answerInfo) Info() (fs.FileInfo, error) { return i, nil }

// info returns the fs.FileInfo that a stat or lstat op answers with.
func (h agentHost) info(ctx context.Context, op string, spec *fleetv1.FileSpec, where string) (fs.FileInfo, error) {
	res, err := h.file(ctx, op, spec, where)
	if err != nil {
		return nil, err
	}
	if res.GetInfo() == nil {
		return nil, fmt.Errorf("%s %s: the answer names no file info", op, where)
	}
	return answerInfo{info: res.GetInfo()}, nil
}

// ReadFile reads the file at path on the agent.
func (h agentHost) ReadFile(ctx context.Context, path string) ([]byte, error) {
	res, err := h.file(ctx, "read", &fleetv1.FileSpec{Op: string(FileRead), Path: path}, path)
	if err != nil {
		return nil, err
	}
	return res.GetData(), nil
}

// ReadRooted reads the regular file name inside root on the agent.
func (h agentHost) ReadRooted(ctx context.Context, root, name string) ([]byte, error) {
	where := filepath.Join(root, name)
	res, err := h.file(ctx, "read", &fleetv1.FileSpec{Op: string(FileReadRooted), Root: root, Name: name}, where)
	if err != nil {
		return nil, err
	}
	return res.GetData(), nil
}

// Stat describes the file at path on the agent, following symlinks.
func (h agentHost) Stat(ctx context.Context, path string) (fs.FileInfo, error) {
	return h.info(ctx, "stat", &fleetv1.FileSpec{Op: string(FileStat), Path: path}, path)
}

// Lstat describes the file at path on the agent without following a final symlink.
func (h agentHost) Lstat(ctx context.Context, path string) (fs.FileInfo, error) {
	return h.info(ctx, "lstat", &fleetv1.FileSpec{Op: string(FileLstat), Path: path}, path)
}

// ReadDir lists the directory at path on the agent.
func (h agentHost) ReadDir(ctx context.Context, path string) ([]fs.DirEntry, error) {
	res, err := h.file(ctx, "readdir", &fleetv1.FileSpec{Op: string(FileReadDir), Path: path}, path)
	if err != nil {
		return nil, err
	}
	entries := make([]fs.DirEntry, 0, len(res.GetEntries()))
	for _, entry := range res.GetEntries() {
		entries = append(entries, answerInfo{info: entry})
	}
	return entries, nil
}

// WriteFile writes data to the file at path on the agent, creating it with perm when it is missing.
func (h agentHost) WriteFile(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	spec := &fleetv1.FileSpec{Op: string(FileWrite), Path: path, Data: data, Perm: uint32(perm)}
	_, err := h.file(ctx, "write", spec, path)
	return err
}

// Symlink makes link a symbolic link to target on the agent.
func (h agentHost) Symlink(ctx context.Context, target, link string) error {
	spec := &fleetv1.FileSpec{Op: string(FileSymlink), Path: link, Target: target}
	_, err := h.file(ctx, "symlink", spec, link)
	return err
}

// MkdirTemp makes a new directory in dir on the agent, named from pattern, and returns its path.
func (h agentHost) MkdirTemp(ctx context.Context, dir, pattern string) (string, error) {
	spec := &fleetv1.FileSpec{Op: string(FileMkdirTemp), Path: dir, Pattern: pattern}
	res, err := h.file(ctx, "mkdirtemp", spec, dir)
	if err != nil {
		return "", err
	}
	return res.GetPath(), nil
}

// MkdirAll makes path and any missing parents of it on the agent.
func (h agentHost) MkdirAll(ctx context.Context, path string, perm fs.FileMode) error {
	spec := &fleetv1.FileSpec{Op: string(FileMkdirAll), Path: path, Perm: uint32(perm)}
	_, err := h.file(ctx, "mkdir", spec, path)
	return err
}

// Remove removes the file or empty directory at path on the agent.
func (h agentHost) Remove(ctx context.Context, path string) error {
	_, err := h.file(ctx, "remove", &fleetv1.FileSpec{Op: string(FileRemove), Path: path}, path)
	return err
}

// RemoveAll removes path and everything under it on the agent. A path that does not exist is not an error.
func (h agentHost) RemoveAll(ctx context.Context, path string) error {
	_, err := h.file(ctx, "removeall", &fleetv1.FileSpec{Op: string(FileRemoveAll), Path: path}, path)
	return err
}

// EvalSymlinks returns path on the agent with every symlink in it resolved.
func (h agentHost) EvalSymlinks(ctx context.Context, path string) (string, error) {
	res, err := h.file(ctx, "evalsymlinks", &fleetv1.FileSpec{Op: string(FileEvalSymlinks), Path: path}, path)
	if err != nil {
		return "", err
	}
	return res.GetPath(), nil
}

// SessionDir returns the directory of session's holder files under holders, as holder.SessionDir computes it. The hosts
// share the state layout, so the path is the same on the agent's machine.
func (agentHost) SessionDir(holders, session string) (string, error) {
	return holder.SessionDir(holders, session)
}

// Launch starts the child cfg describes under a holder on the agent. It clears the session's directory, has the agent
// launch the gate, and attaches to the gate's holder through a link, and returns the child's Held once the attach succeeds.
func (h agentHost) Launch(ctx context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	dir, err := holder.SessionDir(filepath.Join(cfg.StateDir, holdersName), cfg.Session)
	if err != nil {
		return nil, err
	}
	clearWork := &fleetv1.Work{Kind: &fleetv1.Work_GateClear{GateClear: &fleetv1.GateClear{HolderDir: dir}}}
	if _, err = h.answer(ctx, clearWork); err != nil {
		return nil, err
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
	launchWork := &fleetv1.Work{Kind: &fleetv1.Work_GateLaunch{GateLaunch: &fleetv1.GateLaunch{Gate: spec}}}
	if _, err = h.answer(ctx, launchWork); err != nil {
		return nil, err
	}
	return h.attach(ctx, dir)
}

// Reattach takes over the gate holder that serves dir, through a link that the agent serves. The agent's Link takes no
// scope, so scope is not sent.
func (h agentHost) Reattach(ctx context.Context, dir, _ string) (hostexec.Held, error) {
	return h.attach(ctx, dir)
}

// attach takes over the gate holder in dir through a holderLink, as holder.ReattachLink does, and returns the holder's
// process. A holder that has ended fails with an error matching ErrGone.
func (h agentHost) attach(ctx context.Context, dir string) (hostexec.Held, error) {
	link := &holderLink{agent: h.agent, dir: dir, done: make(chan struct{})}
	process, _, err := holder.ReattachLink(ctx, link, 0, holder.WireVersion)
	if err != nil {
		return nil, err
	}
	return process, nil
}

// Stop ends the gate holder that serves dir on the agent, and leaves dir in place. A dir with no holder is not an error.
func (h agentHost) Stop(ctx context.Context, dir string) error {
	_, err := h.answer(ctx, &fleetv1.Work{Kind: &fleetv1.Work_GateStop{GateStop: &fleetv1.GateStop{HolderDir: dir}}})
	return err
}

// Clear stops the gate holder that serves dir on the agent, if one does, and removes dir with everything in it.
func (h agentHost) Clear(ctx context.Context, dir string) error {
	_, err := h.answer(ctx, &fleetv1.Work{Kind: &fleetv1.Work_GateClear{GateClear: &fleetv1.GateClear{HolderDir: dir}}})
	return err
}

// ExitRecord returns the exit record that the holder of dir left on the agent, and false when the agent's answer names
// none. A failed answer reads as no record, since ExitRecord has no error to return.
func (h agentHost) ExitRecord(dir string) (hostexec.Exit, bool) {
	work := &fleetv1.Work{Kind: &fleetv1.Work_ExitRecord{ExitRecord: &fleetv1.ExitRecord{HolderDir: dir}}}
	res, err := h.answer(context.Background(), work)
	if err != nil || !res.GetExitRecord().GetWritten() {
		return hostexec.Exit{}, false
	}
	return exitOfAnswer(res.GetExitRecord().GetExit()), true
}

// exitOfAnswer returns the holder.Exit that an Exit of an answer carries. It is the inverse of the agent's own conversion.
func exitOfAnswer(e *fleetv1.Exit) hostexec.Exit {
	exit := hostexec.Exit{
		Reason:      e.GetReason(),
		Code:        int(e.GetCode()),
		Signal:      e.GetSignal(),
		StdoutEnd:   e.GetStdoutEnd(),
		Stdout:      e.GetStdout(),
		Stderr:      e.GetStderr(),
		KeyLines:    e.GetKeyLines(),
		MemoryKills: int(e.GetMemoryKills()),
		CostUnread:  e.GetCostUnread(),
	}
	if cost := e.GetCost(); cost != nil {
		exit.Cost = &holder.GateCost{CPUUsec: cost.GetCpuUsec(), PeakBytes: cost.GetPeakBytes()}
	}
	return exit
}

// KillLeftovers kills the processes that the child of the gate holder dir left running on the agent's machine.
func (h agentHost) KillLeftovers(dir string) error {
	work := &fleetv1.Work{Kind: &fleetv1.Work_KillLeftovers{KillLeftovers: &fleetv1.KillLeftovers{HolderDir: dir}}}
	_, err := h.answer(context.Background(), work)
	return err
}

// holderLink is the holder.Link of a gate holder that an agent serves. Dial links a gate_attach of the holder through
// Agent.Link, and Done closes once the holder has ended.
type holderLink struct {
	agent *Agent
	dir   string
	// once starts the end watch on the first call of Done.
	once sync.Once
	// done closes once the holder has ended, and exit and found are set before it closes.
	done  chan struct{}
	exit  holder.Exit
	found bool
}

// Compile-time check that *holderLink is a holder.Link.
var _ holder.Link = (*holderLink)(nil)

// Dial links a gate_attach of the holder in dir, and returns the controller end of the link once the agent has spliced
// the holder onto the other end. The connection outlives ctx, as the splice of Agent.Link does. A link the agent refuses
// fails with the error of its Result, which matches ErrGone for a holder that has ended.
func (l *holderLink) Dial(ctx context.Context) (net.Conn, error) {
	agentEnd, controllerEnd := net.Pipe()
	dial := func(context.Context) (net.Conn, error) { return agentEnd, nil }
	res := l.agent.Link(context.WithoutCancel(ctx), gateAttachWork(linkID, l.dir), dial)
	if err := resultErr(res); err != nil {
		return nil, errors.Join(err, agentEnd.Close(), controllerEnd.Close())
	}
	return controllerEnd, nil
}

// Done returns the channel that closes once the holder has ended. The first call starts the watch.
func (l *holderLink) Done() <-chan struct{} {
	l.once.Do(func() { go l.watch() })
	return l.done
}

// watch waits until the holder in dir has ended, as holder.Ended reports it, and records the exit record it left. A dir
// with no holder ends with no record, and so does one whose record cannot be read.
func (l *holderLink) watch() {
	defer close(l.done)
	if exit, found, err := holder.Ended(context.Background(), l.dir); err == nil {
		l.exit, l.found = exit, found
	}
}

// Exit returns the exit record the holder left, and whether it left one. It is meaningful once Done has closed.
func (l *holderLink) Exit() (holder.Exit, bool) {
	return l.exit, l.found
}

// runCase runs c on env's host, and then clears each session that c launched through it. The clearing happens in the
// test's body, not in a cleanup, so that the case's own context is still live when the clear is answered.
func runCase(t *testing.T, c conformanceCase, env conformanceEnv) {
	t.Helper()
	defer clearLaunched(t, env)
	c.run(t, env)
}

// clearLaunched clears each session directory that env's host launched, so that no holder outlives its case.
func clearLaunched(t *testing.T, env conformanceEnv) {
	t.Helper()
	for _, dir := range *env.launched {
		if err := env.host.Clear(context.Background(), dir); err != nil {
			t.Errorf("clear %s: %v", dir, err)
		}
	}
}

// writeConformanceFile writes contents to path with mode 0600, as a case's fixture.
func writeConformanceFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// conformanceRepo makes an empty git repository named repo under env's root, and returns its path.
func conformanceRepo(t *testing.T, env conformanceEnv) string {
	t.Helper()
	dir := filepath.Join(env.root, "repo")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	v2InitRepo(t, dir)
	return dir
}

// caseGitSuccess runs git through the host. The stdout of a run is untrimmed, and the env and the stdin of a run reach git.
func caseGitSuccess(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	ctx := t.Context()
	top, err := env.host.Git(ctx, hostexec.GitCall{Dir: repo, Args: []string{"rev-parse", "--show-toplevel"}})
	if err != nil {
		t.Fatalf("rev-parse in dir: %v", err)
	}
	want, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatalf("resolve %s: %v", repo, err)
	}
	if string(top) != want+"\n" {
		t.Fatalf("rev-parse --show-toplevel = %q, want %q", top, want+"\n")
	}
	ident, err := env.host.Git(ctx, hostexec.GitCall{
		Dir:  repo,
		Args: []string{"var", "GIT_AUTHOR_IDENT"},
		Env:  []string{"GIT_AUTHOR_NAME=orrery-test", "GIT_AUTHOR_EMAIL=orrery-test@example.invalid"},
	})
	if err != nil {
		t.Fatalf("git var with env: %v", err)
	}
	if !strings.HasPrefix(string(ident), "orrery-test <orrery-test@example.invalid> ") {
		t.Fatalf("git var GIT_AUTHOR_IDENT = %q, want the identity the env names", ident)
	}
	sum, err := env.host.Git(ctx, hostexec.GitCall{
		Dir:   repo,
		Args:  []string{"hash-object", "--stdin"},
		Stdin: []byte("hello\n"),
	})
	if err != nil {
		t.Fatalf("git hash-object with stdin: %v", err)
	}
	if string(sum) != v2HelloBlob {
		t.Fatalf("hash-object --stdin = %q, want %q", sum, v2HelloBlob)
	}
}

// caseGitFailure runs a git that exits 1. Its error is a *GitError that carries the exit code, the stdout and stderr git
// wrote, and the arguments it ran with, and the stdout that Git returns is the GitError's.
func caseGitFailure(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	before := filepath.Join(env.root, "before")
	after := filepath.Join(env.root, "after")
	writeConformanceFile(t, before, "a\n")
	writeConformanceFile(t, after, "b\n")
	call := hostexec.GitCall{
		Dir:  repo,
		Args: []string{"diff", "--no-index", "--exit-code", before, after},
		// GIT_TRACE makes git write its trace to stderr, so this failure has stderr as well as stdout.
		Env: v2GitEnv("GIT_TRACE=1"),
	}
	out, err := env.host.Git(t.Context(), call)
	var gitErr *hostexec.GitError
	if !errors.As(err, &gitErr) {
		t.Fatalf("Git error = %v, want a *GitError", err)
	}
	if gitErr.ExitCode != 1 {
		t.Fatalf("ExitCode = %d, want 1 for a differing diff", gitErr.ExitCode)
	}
	if !bytes.Contains(gitErr.Stdout, []byte("+b\n")) || !bytes.Equal(out, gitErr.Stdout) {
		t.Fatalf("Stdout = %q, returned %q: want git's diff on both", gitErr.Stdout, out)
	}
	if !bytes.Contains(gitErr.Stderr, []byte("trace:")) {
		t.Fatalf("Stderr = %q, want git's trace", gitErr.Stderr)
	}
	if !slices.Equal(gitErr.Args, call.Args) {
		t.Fatalf("Args = %q, want %q", gitErr.Args, call.Args)
	}
}

// caseGitCannotStart runs git with a ctx that has already ended, so git never starts. The error is not a *GitError, as
// Local's is not.
func caseGitCannotStart(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := env.host.Git(ctx, hostexec.GitCall{Dir: repo, Args: []string{"status"}})
	if err == nil {
		t.Fatal("Git with an ended ctx succeeded")
	}
	var gitErr *hostexec.GitError
	if errors.As(err, &gitErr) {
		t.Fatalf("Git error = %v, want an error that is not a *GitError", err)
	}
}

// caseGitWaitDelay runs git with a WaitDelay, and the run returns git's stdout, as Local's does.
func caseGitWaitDelay(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	out, err := env.host.Git(t.Context(), hostexec.GitCall{
		Dir:       repo,
		Args:      []string{"hash-object", "--stdin"},
		Stdin:     []byte("hello\n"),
		WaitDelay: time.Second,
	})
	if err != nil {
		t.Fatalf("git with a WaitDelay: %v", err)
	}
	if string(out) != v2HelloBlob {
		t.Fatalf("git with a WaitDelay = %q, want %q", out, v2HelloBlob)
	}
}

// caseGitHeldPastWait holds a git run until the case releases it, after the caller has waited for the run to start. The
// run answers with git's stdout, and git ran once: the answer arrives once git ends, with no second run. Local runs the
// same case.
func caseGitHeldPastWait(t *testing.T, env conformanceEnv) {
	t.Helper()
	repo := conformanceRepo(t, env)
	g := newV2Gate(t)
	runs := filepath.Join(env.root, "runs")
	// The alias appends a line to runs at each run of git. The first run holds git until the release FIFO is written, then
	// prints out. A run after the first prints again and ends at once, so a second run fails the case rather than holding it.
	hold := `!echo run >> "$RUNS"; [ "$(wc -l < "$RUNS")" -eq 1 ] || { echo again; exit 0; }; ` +
		`echo ready > "$STARTED"; read -r _ < "$RELEASE"; echo out`
	type answer struct {
		out []byte
		err error
	}
	answered := make(chan answer, 1)
	go func() {
		out, err := env.host.Git(t.Context(), hostexec.GitCall{
			Dir:  repo,
			Args: []string{"-c", "alias.hold=" + hold, "hold"},
			Env:  v2GitEnv("RUNS="+runs, "STARTED="+g.started, "RELEASE="+g.release),
		})
		answered <- answer{out: out, err: err}
	}()
	g.awaitStarted(t)
	g.releaseChild(t)
	got := <-answered
	if got.err != nil {
		t.Fatalf("git held past its wait: %v", got.err)
	}
	if string(got.out) != "out\n" {
		t.Fatalf("git held past its wait = %q, want %q", got.out, "out\n")
	}
	if lines := v2ReadLines(t, runs); len(lines) != 1 {
		t.Fatalf("git ran %d times, want once", len(lines))
	}
}

// TestNodeGitRunEndsWithController holds a git run open through the agent, then closes the controller's connection while the
// run is held. The agent ends the run with the connection, so the process group of git is killed, and the shell git runs
// is gone though nothing released it.
func TestNodeGitRunEndsWithController(t *testing.T) {
	addr, dirs := startV2Agent(t)
	repo := filepath.Join(dirs.root, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", repo, err)
	}
	v2InitRepo(t, repo)
	g := newV2Gate(t)
	pidFile := filepath.Join(t.TempDir(), "pid")
	hold := `!echo $$ > "$PID"; echo ready > "$STARTED"; read -r _ < "$RELEASE"; echo out`
	conn := dialController(t, addr)
	req := Request{
		Version: Version,
		Secret:  testSecret,
		Op:      OpGit,
		Git: &GitSpec{
			Dir:    repo,
			Args:   []string{"-c", "alias.hold=" + hold, "hold"},
			Env:    v2GitEnv("PID="+pidFile, "STARTED="+g.started, "RELEASE="+g.release),
			Remote: true,
		},
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		t.Fatalf("send the git request: %v", err)
	}
	g.awaitStarted(t)
	pid := v2ReadPID(t, pidFile)
	if err := conn.Close(); err != nil {
		t.Fatalf("close the controller's connection: %v", err)
	}
	v2WaitExit(t, pid)
}

// caseReadFile reads a file, and reads a missing one, which fails matching fs.ErrNotExist.
func caseReadFile(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(env.root, "file")
	writeConformanceFile(t, path, "contents")
	got, err := env.host.ReadFile(ctx, path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != "contents" {
		t.Fatalf("ReadFile = %q, want %q", got, "contents")
	}
	_, err = env.host.ReadFile(ctx, path+".missing")
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadFile of a missing file = %v, want ErrNotExist", err)
	}
}

// caseReadRooted reads a regular file inside a root, and refuses a symlink and a directory with ErrNotRegular.
func caseReadRooted(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	root := filepath.Join(env.root, "rooted")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeConformanceFile(t, filepath.Join(root, "file"), "contents")
	if err := os.Symlink("file", filepath.Join(root, "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := os.Mkdir(filepath.Join(root, "dir"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	got, err := env.host.ReadRooted(ctx, root, "file")
	if err != nil {
		t.Fatalf("ReadRooted of a regular file: %v", err)
	}
	if string(got) != "contents" {
		t.Fatalf("ReadRooted = %q, want %q", got, "contents")
	}
	for _, name := range []string{"link", "dir"} {
		_, err = env.host.ReadRooted(ctx, root, name)
		if !errors.Is(err, hostexec.ErrNotRegular) {
			t.Fatalf("ReadRooted(%q) = %v, want ErrNotRegular", name, err)
		}
	}
}

// caseStatAndLstat describes a symlink through Stat, which follows it, and Lstat, which does not, and a missing path
// through Stat, which fails matching fs.ErrNotExist.
func caseStatAndLstat(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	dir := filepath.Join(env.root, "stat")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeConformanceFile(t, filepath.Join(dir, "file"), "contents")
	if err := os.Symlink("file", filepath.Join(dir, "link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	info, err := env.host.Stat(ctx, filepath.Join(dir, "link"))
	if err != nil {
		t.Fatalf("Stat of a link: %v", err)
	}
	if !info.Mode().IsRegular() || info.Size() != int64(len("contents")) {
		t.Fatalf("Stat of a link = mode %v size %d, want the regular target", info.Mode(), info.Size())
	}
	info, err = env.host.Lstat(ctx, filepath.Join(dir, "link"))
	if err != nil {
		t.Fatalf("Lstat of a link: %v", err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("Lstat of a link = mode %v, want a symlink", info.Mode())
	}
	_, err = env.host.Stat(ctx, filepath.Join(dir, "missing"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat of a missing path = %v, want ErrNotExist", err)
	}
}

// caseReadDir lists a directory in name order, and reports the directory among the entries as one.
func caseReadDir(t *testing.T, env conformanceEnv) {
	t.Helper()
	dir := filepath.Join(env.root, "list")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeConformanceFile(t, filepath.Join(dir, "b"), "")
	writeConformanceFile(t, filepath.Join(dir, "a"), "")
	if err := os.Mkdir(filepath.Join(dir, "c"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	entries, err := env.host.ReadDir(t.Context(), dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if !slices.Equal(names, []string{"a", "b", "c"}) {
		t.Fatalf("ReadDir names = %q, want [a b c]", names)
	}
	if !entries[2].IsDir() {
		t.Fatalf("entry c is not a directory")
	}
}

// caseWriteFile writes a file, then overwrites it with a shorter write, and the file keeps the second write alone with its
// mode.
func caseWriteFile(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	path := filepath.Join(env.root, "file")
	if err := env.host.WriteFile(ctx, path, []byte("a longer first write"), 0o600); err != nil {
		t.Fatalf("WriteFile to a missing file: %v", err)
	}
	if err := env.host.WriteFile(ctx, path, []byte("short"), 0o600); err != nil {
		t.Fatalf("WriteFile over a file: %v", err)
	}
	got, err := env.host.ReadFile(ctx, path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "short" {
		t.Fatalf("file = %q, want the second write alone", got)
	}
	info, err := env.host.Stat(ctx, path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

// caseSymlink makes a symbolic link to a target that does not exist, which reads as a link.
func caseSymlink(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	link := filepath.Join(env.root, "link")
	if err := env.host.Symlink(ctx, "target", link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	info, err := env.host.Lstat(ctx, link)
	if err != nil {
		t.Fatalf("Lstat of the new link: %v", err)
	}
	if info.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("new link mode = %v, want a symlink", info.Mode())
	}
}

// caseMkdir makes a temporary directory in a directory, and a path with missing parents, and makes the path again.
func caseMkdir(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	made, err := env.host.MkdirTemp(ctx, env.root, "orrery-*")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	if filepath.Dir(made) != env.root || !strings.HasPrefix(filepath.Base(made), "orrery-") {
		t.Fatalf("MkdirTemp made %s, want a new directory in %s named orrery-*", made, env.root)
	}
	info, err := env.host.Stat(ctx, made)
	if err != nil {
		t.Fatalf("stat of the temporary directory: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("MkdirTemp made %s, which is not a directory", made)
	}
	path := filepath.Join(env.root, "a", "b", "c")
	if err = env.host.MkdirAll(ctx, path, 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err = env.host.MkdirAll(ctx, path, 0o700); err != nil {
		t.Fatalf("MkdirAll of an existing directory: %v", err)
	}
	info, err = env.host.Stat(ctx, path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("MkdirAll made %s, which is not a directory", path)
	}
}

// caseRemove removes a file and a tree, and a missing file fails matching fs.ErrNotExist, while a missing tree is not an
// error.
func caseRemove(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	file := filepath.Join(env.root, "file")
	writeConformanceFile(t, file, "")
	if err := env.host.Remove(ctx, file); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := env.host.Lstat(ctx, file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Lstat after Remove = %v, want ErrNotExist", err)
	}
	if err := env.host.Remove(ctx, file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Remove of a missing file = %v, want ErrNotExist", err)
	}
	tree := filepath.Join(env.root, "tree")
	if err := os.MkdirAll(filepath.Join(tree, "sub"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	writeConformanceFile(t, filepath.Join(tree, "sub", "file"), "")
	if err := env.host.RemoveAll(ctx, tree); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if _, err := env.host.Lstat(ctx, tree); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Lstat after RemoveAll = %v, want ErrNotExist", err)
	}
	if err := env.host.RemoveAll(ctx, tree); err != nil {
		t.Fatalf("RemoveAll of a missing path: %v", err)
	}
}

// caseEvalSymlinks resolves a symlink to the path its target has.
func caseEvalSymlinks(t *testing.T, env conformanceEnv) {
	t.Helper()
	target := filepath.Join(env.root, "target")
	writeConformanceFile(t, target, "")
	link := filepath.Join(env.root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	want, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatalf("EvalSymlinks of the target: %v", err)
	}
	got, err := env.host.EvalSymlinks(t.Context(), link)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if got != want {
		t.Fatalf("EvalSymlinks = %q, want %q", got, want)
	}
}

// caseFileErrors checks the fs kinds of the errors that a file op returns: a write into a missing directory matches
// fs.ErrNotExist, and a symlink over an existing path matches fs.ErrExist.
func caseFileErrors(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	missing := filepath.Join(env.root, "missing", "file")
	if err := env.host.WriteFile(ctx, missing, []byte("x"), 0o600); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("WriteFile into a missing directory = %v, want ErrNotExist", err)
	}
	existing := filepath.Join(env.root, "existing")
	writeConformanceFile(t, existing, "")
	if err := env.host.Symlink(ctx, "target", existing); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("Symlink over an existing path = %v, want ErrExist", err)
	}
}

// caseSessionDir computes a session's directory as holder.SessionDir does, and refuses a session name that is not a single
// safe path element.
func caseSessionDir(t *testing.T, env conformanceEnv) {
	t.Helper()
	holders := filepath.Join(env.state, holdersName)
	got, err := env.host.SessionDir(holders, "s1")
	if err != nil {
		t.Fatalf("SessionDir: %v", err)
	}
	want, err := holder.SessionDir(holders, "s1")
	if err != nil {
		t.Fatalf("holder.SessionDir: %v", err)
	}
	if got != want {
		t.Fatalf("SessionDir = %q, want %q", got, want)
	}
	if _, err = env.host.SessionDir(holders, "../escape"); err == nil {
		t.Fatal("SessionDir of a session name with a path in it succeeded")
	}
}

// conformanceLaunch returns the Launch that runs script as a gate under session in env's state directory, in env's root,
// with the FIFOs of g in its environment.
func conformanceLaunch(env conformanceEnv, g v2Gate, session, script string) hostexec.Launch {
	return hostexec.Launch{
		StateDir: env.state,
		Session:  session,
		Path:     "/bin/sh",
		Args:     []string{"-c", script},
		Dir:      env.root,
		Env: []string{
			"PATH=" + os.Getenv("PATH"),
			"STARTED=" + g.started,
			"RELEASE=" + g.release,
			"MEMBER=" + g.member,
		},
		Limit: v2GateLimit,
	}
}

// launchConformanceHeld launches the gate child that script runs as session through env's host. It returns the child's
// Held and its session directory, which runCase clears once the case ends.
func launchConformanceHeld(t *testing.T, env conformanceEnv, g v2Gate, session, script string) (hostexec.Held, string) {
	t.Helper()
	held, err := env.host.Launch(t.Context(), conformanceLaunch(env, g, session, script))
	if err != nil {
		t.Fatalf("Launch %s: %v", session, err)
	}
	dir, err := env.host.SessionDir(filepath.Join(env.state, holdersName), session)
	if err != nil {
		t.Fatalf("SessionDir %s: %v", session, err)
	}
	*env.launched = append(*env.launched, dir)
	return held, dir
}

// caseLaunch launches a held child, which runs and has no exit yet, and whose session directory exists.
func caseLaunch(t *testing.T, env conformanceEnv) {
	t.Helper()
	g := newV2Gate(t)
	held, dir := launchConformanceHeld(t, env, g, "launch", v2HeldScript)
	g.awaitStarted(t)
	if _, ended := held.Exit(); ended {
		t.Fatal("Exit reports the child ended while it still runs")
	}
	if _, err := env.host.Lstat(t.Context(), dir); err != nil {
		t.Fatalf("session dir %s: %v", dir, err)
	}
}

// caseReattach detaches a held child, reattaches to its directory, and waits for the reattached child to end with its exit
// record. A reattach to a session that has no holder fails matching ErrGone.
func caseReattach(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	g := newV2Gate(t)
	held, dir := launchConformanceHeld(t, env, g, "reattach", v2HeldScript)
	g.awaitStarted(t)
	if err := held.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	_, err := env.host.Reattach(ctx, filepath.Join(env.state, holdersName, "missing"), "")
	if !errors.Is(err, hostexec.ErrGone) {
		t.Fatalf("Reattach of a session with no holder = %v, want ErrGone", err)
	}
	reattached, err := env.host.Reattach(ctx, dir, "")
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	g.releaseChild(t)
	if err = reattached.Wait(); err != nil {
		t.Fatalf("Wait of the reattached child: %v", err)
	}
	exit, ok := env.host.ExitRecord(dir)
	if !ok || exit.Reason != hostexec.ReasonExited || exit.Code != 0 || exit.Stdout != "done\n" {
		t.Fatalf("exit record = %+v, %v: want the reattached child's exit 0 with its output", exit, ok)
	}
}

// caseStop stops a held child, which leaves its directory in place, and then the holder is gone, and the exit record is a
// stopped one.
func caseStop(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	g := newV2Gate(t)
	_, dir := launchConformanceHeld(t, env, g, "stop", v2HeldScript)
	g.awaitStarted(t)
	if err := env.host.Stop(ctx, dir); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := env.host.Lstat(ctx, dir); err != nil {
		t.Fatalf("Stop removed %s: %v", dir, err)
	}
	if _, err := env.host.Reattach(ctx, dir, ""); !errors.Is(err, hostexec.ErrGone) {
		t.Fatalf("Reattach after Stop = %v, want ErrGone", err)
	}
	exit, ok := env.host.ExitRecord(dir)
	if !ok || exit.Reason != hostexec.ReasonStopped {
		t.Fatalf("exit record = %+v, %v: want a stopped record", exit, ok)
	}
}

// caseClear clears a held child's directory, which is then gone, and clearing a directory that is gone is not an error.
func caseClear(t *testing.T, env conformanceEnv) {
	t.Helper()
	ctx := t.Context()
	g := newV2Gate(t)
	_, dir := launchConformanceHeld(t, env, g, "clear", v2HeldScript)
	g.awaitStarted(t)
	if err := env.host.Clear(ctx, dir); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if _, err := env.host.Lstat(ctx, dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Lstat after Clear = %v, want ErrNotExist", err)
	}
	if err := env.host.Clear(ctx, dir); err != nil {
		t.Fatalf("Clear of a missing dir: %v", err)
	}
}

// caseExitRecord reads a held child's exit record once the child has ended, and finds none while it runs or in a directory
// that has none.
func caseExitRecord(t *testing.T, env conformanceEnv) {
	t.Helper()
	g := newV2Gate(t)
	held, dir := launchConformanceHeld(t, env, g, "exit-record", v2HeldScript)
	g.awaitStarted(t)
	if _, ok := env.host.ExitRecord(dir); ok {
		t.Fatal("ExitRecord reports a record while the child runs")
	}
	g.releaseChild(t)
	if err := held.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	exit, ok := env.host.ExitRecord(dir)
	if !ok || exit.Reason != hostexec.ReasonExited || exit.Code != 0 || exit.Stdout != "done\n" {
		t.Fatalf("exit record = %+v, %v: want the child's exit 0 with its output", exit, ok)
	}
	if _, ok = env.host.ExitRecord(filepath.Join(env.root, "no-session")); ok {
		t.Fatal("ExitRecord reports a record in a dir with none")
	}
}

// caseKillLeftovers kills the process that a held child left running in its group, once the holder has died without
// signaling the group and the child has ended.
func caseKillLeftovers(t *testing.T, env conformanceEnv) {
	t.Helper()
	g := newV2Gate(t)
	_, dir := launchConformanceHeld(t, env, g, "leftovers", v2LeftoverScript)
	g.awaitStarted(t)
	member := v2ReadPID(t, g.member)
	t.Cleanup(func() {
		if err := syscall.Kill(member, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			t.Errorf("kill member %d at cleanup: %v", member, err)
		}
	})
	pids, err := holder.ReadPids(dir)
	if err != nil {
		t.Fatalf("pids record of the session: %v", err)
	}
	// The holder dies without signaling its child's group, so the member is left in the group for KillLeftovers. A live
	// holder would kill the group itself once its child was reaped.
	if err = syscall.Kill(pids.Holder, syscall.SIGKILL); err != nil {
		t.Fatalf("kill holder %d: %v", pids.Holder, err)
	}
	v2WaitExit(t, pids.Holder)
	g.releaseChild(t)
	v2WaitExit(t, pids.Child)
	if exectest.KilledOrGone(t, member) {
		t.Fatalf("member %d is gone though its holder died without signaling the group", member)
	}
	if err = env.host.KillLeftovers(dir); err != nil {
		t.Fatalf("KillLeftovers: %v", err)
	}
	if !exectest.KilledOrGone(t, member) {
		t.Fatalf("KillLeftovers left member %d running", member)
	}
}

// caseLaunchHostOrrery launches hostexec.Orrery with the arguments of a release step, as the controller names Orrery's
// own binary, and the child the holder runs is the orrery the host's Local runs, with those arguments. The case never
// names that binary's path to the host: for an agentHost it is known only to the agent.
func caseLaunchHostOrrery(t *testing.T, env conformanceEnv) {
	t.Helper()
	g := newV2Gate(t)
	launch := conformanceLaunch(env, g, "host-orrery", "")
	launch.Path, launch.Args = hostexec.Orrery, []string{"release-step", "push-main", "-candidate", "abc123"}
	held, err := env.host.Launch(t.Context(), launch)
	if err != nil {
		t.Fatalf("Launch of the host's orrery: %v", err)
	}
	dir, err := env.host.SessionDir(filepath.Join(env.state, holdersName), "host-orrery")
	if err != nil {
		t.Fatalf("SessionDir: %v", err)
	}
	*env.launched = append(*env.launched, dir)
	g.awaitStarted(t)
	g.releaseChild(t)
	if err = held.Wait(); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	exit, ok := env.host.ExitRecord(dir)
	want := "host orrery: release-step push-main -candidate abc123\n"
	if !ok || exit.Reason != hostexec.ReasonExited || exit.Code != 0 || exit.Stdout != want {
		t.Fatalf("exit record = %+v, %v: want the host's orrery %s run, printing %q", exit, ok, env.orrery, want)
	}
}
