package fleethost_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/fleetctl"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/holdertest"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// gateScript is the child the gate tests run. It blocks until a line arrives on its release FIFO, then writes done and exits 3.
const gateScript = `read -r _ < "$RELEASE"; echo done; exit 3`

// gateLimit is how long a gate's child may run, as the holder tests give it. No test waits for it.
const gateLimit = time.Minute

// fifoMode is the mode the release FIFOs are made with.
const fifoMode = 0o600

// TestMain points git at no global or system config for the whole package, so the owner's git config never applies to the
// repositories the tests make. It then runs the tests under holdertest.Main, which builds orrery for the holders they launch.
func TestMain(m *testing.M) {
	for _, kv := range [][2]string{{"GIT_CONFIG_GLOBAL", "/dev/null"}, {"GIT_CONFIG_NOSYSTEM", "1"}} {
		if err := os.Setenv(kv[0], kv[1]); err != nil {
			fmt.Fprintf(os.Stderr, "set %s: %v\n", kv[0], err)
			os.Exit(1)
		}
	}
	os.Exit(holdertest.Main(m))
}

// testClock is the clock of the Hosts in these tests. The only wait a Host makes on it is a host op's bound, which no call of these
// tests reaches, so After returns a channel that never fires and no call times out.
type testClock struct{}

// After returns a channel that never fires.
func (testClock) After(time.Duration) <-chan time.Time {
	return make(chan time.Time)
}

// localKeeper is the Keeper of a host whose work runs on this machine. It answers each Work from a hostexec.Local, as the
// host's agent answers the same op. It settles each gate follow from the gate's holder on this machine, as the host's node
// settles it. Its health carries state as the host's readings.
type localKeeper struct {
	local *hostexec.Local
	state grants.HostState
	// mu guards follows, which holds each gate follow that Follow queued, by its id.
	mu      sync.Mutex
	follows map[string]*localFollow
}

// Compile-time check that *localKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*localKeeper)(nil)

// CallHost answers work from the local machine, as the host's agent does.
func (k *localKeeper) CallHost(ctx context.Context, _ string, work *fleetv1.Work) (*fleetv1.Result, error) {
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_Git:
		return k.git(ctx, kind.Git.GetGit()), nil
	case *fleetv1.Work_Command:
		return k.command(ctx, kind.Command.GetCommand()), nil
	case *fleetv1.Work_File:
		return k.file(ctx, kind.File.GetFile()), nil
	case *fleetv1.Work_GateLaunch:
		return k.gateLaunch(ctx, kind.GateLaunch.GetGate()), nil
	case *fleetv1.Work_GateStop:
		return gateResult(k.local.Stop(ctx, kind.GateStop.GetHolderDir())), nil
	case *fleetv1.Work_GateClear:
		return gateResult(k.local.Clear(ctx, kind.GateClear.GetHolderDir())), nil
	case *fleetv1.Work_KillLeftovers:
		return gateResult(k.local.KillLeftovers(kind.KillLeftovers.GetHolderDir())), nil
	case *fleetv1.Work_ExitRecord:
		return k.exitRecord(kind.ExitRecord.GetHolderDir()), nil
	case *fleetv1.Work_HolderAlive:
		return holderAlive(kind.HolderAlive.GetHolderDir()), nil
	case *fleetv1.Work_ProcessAlive:
		alive := processAlive(int(kind.ProcessAlive.GetPid()), kind.ProcessAlive.GetStart())
		return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_ProcessAlive{
			ProcessAlive: &fleetv1.AliveAnswer{Alive: alive},
		}}, nil
	}
	return &fleetv1.Result{Detail: "fake host: unknown work"}, nil
}

// Ready reports the host ready, with a channel that never closes.
func (*localKeeper) Ready(string) (bool, <-chan struct{}) {
	return true, make(chan struct{})
}

// Reach reports the host reachable, with a channel that never closes.
func (*localKeeper) Reach(string) (bool, <-chan struct{}) {
	return true, make(chan struct{})
}

// Heard returns the zero time, since the fake host is never heard from.
func (*localKeeper) Heard(string) time.Time {
	return time.Time{}
}

// Heartbeat has no heartbeat to return, since the fake host sends none.
func (*localKeeper) Heartbeat(context.Context, string) (*fleetv1.Heartbeat, time.Time, error) {
	return nil, time.Time{}, errors.New("fake host: no heartbeat")
}

// Health returns the health of the host's readings, which hold the local state, received at healthReceivedAt.
func (k *localKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	return &fleetv1.Health{Readings: hostReadingsOf(k.state)}, healthReceivedAt(), nil
}

// Follow queues a follow of a gate's holder, and settles it from that holder on this machine, as the host's node does. The holder
// is attached before Follow returns, so the attach happens in the order the calls are made: a later attach of the same holder
// replaces the stream of an earlier one, as the holder replaces its attached controller. A follow of a session is refused, since
// the fake host runs no session's follow.
func (k *localKeeper) Follow(ctx context.Context, _ string, work *fleetv1.Work) (string, error) {
	spec := work.GetFollow()
	if !spec.GetGate() {
		return "", errors.New("local keeper: no follow of a session")
	}
	dir := spec.GetHolderDir()
	held, attachErr := k.local.Reattach(ctx, dir, "")
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.follows == nil {
		k.follows = make(map[string]*localFollow)
	}
	id := strconv.Itoa(len(k.follows) + 1)
	follow := &localFollow{done: make(chan struct{})}
	k.follows[id] = follow
	go func() {
		follow.result = k.gateResult(dir, held, attachErr)
		close(follow.done)
	}()
	return id, nil
}

// Feed returns the feed of the gate follow named follow, which is done once the follow settles. Any other follow has no feed.
func (k *localKeeper) Feed(_ string, follow string, _ int64) fleethost.FollowFeed {
	k.mu.Lock()
	defer k.mu.Unlock()
	if settled := k.follows[follow]; settled != nil {
		return localFeed{follow: settled}
	}
	return refusedFeed{}
}

// gateResult settles a gate follow of dir, whose attach to the holder gave held or attachErr, as the host's node does. A live
// holder's follow ends with the exit record the child's end leaves. A holder that has ended answers with the record it left, and a
// dir the host does not have is GONE.
func (k *localKeeper) gateResult(dir string, held hostexec.Held, attachErr error) *fleetv1.Result {
	switch {
	case errors.Is(attachErr, hostexec.ErrGone):
		return k.endedGate(dir)
	case attachErr != nil:
		return failed(attachErr)
	}
	// The exit record carries the child's status, which Wait returns, so that error is kept as the answer's detail.
	status := held.Wait()
	res := followAnswer(held.Exit())
	if status != nil {
		res.Detail = status.Error()
	}
	return res
}

// endedGate answers a gate follow of a holder that has ended with the exit record the holder left. A dir the host does not have
// is GONE.
func (k *localKeeper) endedGate(dir string) *fleetv1.Result {
	_, err := os.Lstat(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return failed(holder.ErrGone)
	case err != nil:
		return failed(err)
	}
	exit, found := k.local.ExitRecord(dir)
	return followAnswer(exit, found)
}

// followAnswer returns the Result of a gate follow that settled with the exit record exit, which the holder wrote when found.
func followAnswer(exit holder.Exit, found bool) *fleetv1.Result {
	answer := &fleetv1.ExitAnswer{Written: found}
	if found {
		answer.Exit = protoExit(exit)
	}
	return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_Follow{Follow: answer}}
}

// localFollow is a gate follow that localKeeper settles. done closes once result is set.
type localFollow struct {
	done   chan struct{}
	result *fleetv1.Result
}

// localFeed is the FollowFeed of a gate follow that localKeeper settles. A gate's follow pushes no output, so Read gives io.EOF.
type localFeed struct {
	follow *localFollow
}

// Compile-time check that localFeed is a fleethost.FollowFeed.
var _ fleethost.FollowFeed = localFeed{}

// Read gives io.EOF, since a gate's follow pushes no output.
func (localFeed) Read([]byte) (int, error) {
	return 0, io.EOF
}

// Done returns the channel that closes once the follow settles.
func (f localFeed) Done() <-chan struct{} {
	return f.follow.done
}

// Result returns the Result that settled the follow, and nil until it does.
func (f localFeed) Result() *fleetv1.Result {
	select {
	case <-f.follow.done:
		return f.follow.result
	default:
		return nil
	}
}

// Close does nothing, since the feed holds no registration.
func (localFeed) Close() error {
	return nil
}

// Cursor refuses the call, since the fake host runs no follow.
func (*localKeeper) Cursor(context.Context, string, *fleetv1.Cursor) error {
	return errors.New("local keeper: no follow")
}

// git answers a git Work with the run's result: a run that ended, with its exit code, is ok, and a run that could not start
// says so in the answer and names its error in the Detail.
func (k *localKeeper) git(ctx context.Context, spec *fleetv1.GitSpec) *fleetv1.Result {
	out, err := k.local.Git(ctx, hostexec.GitCall{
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
		return runResult(
			&fleetv1.Result{Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{Started: true, Stdout: out}}},
		)
	case errors.As(err, &gitErr):
		return runResult(&fleetv1.Result{Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{
			Started: true, ExitCode: int64(gitErr.ExitCode), Stdout: gitErr.Stdout, Stderr: gitErr.Stderr,
		}}})
	}
	return runResult(&fleetv1.Result{Detail: err.Error(), Answer: &fleetv1.Result_Git{Git: &fleetv1.GitAnswer{}}})
}

// command answers a command Work the way git does: a program that ended is ok with its exit code, and one that could not
// start says so with its error in the Detail.
func (k *localKeeper) command(ctx context.Context, spec *fleetv1.CommandSpec) *fleetv1.Result {
	out, err := k.local.Command(ctx, hostexec.CommandCall{Dir: spec.GetDir(), Argv: spec.GetArgv()})
	var cmdErr *hostexec.CommandError
	switch {
	case err == nil:
		return runResult(&fleetv1.Result{Answer: &fleetv1.Result_Command{
			Command: &fleetv1.CommandAnswer{Started: true, Stdout: out},
		}})
	case errors.As(err, &cmdErr):
		return runResult(&fleetv1.Result{Answer: &fleetv1.Result_Command{Command: &fleetv1.CommandAnswer{
			Started: true, ExitCode: int64(cmdErr.ExitCode), Stdout: cmdErr.Stdout, Stderr: cmdErr.Stderr,
		}}})
	}
	return runResult(
		&fleetv1.Result{Detail: err.Error(), Answer: &fleetv1.Result_Command{Command: &fleetv1.CommandAnswer{}}},
	)
}

// runResult returns res as the answer of a run, which is ok: the run answered, whether or not the program ran.
func runResult(res *fleetv1.Result) *fleetv1.Result {
	res.Ok = true
	return res
}

// file answers a file Work with the method its operation names. An fs error of a kind a FileErrno names is answered in
// the Error, and any other error fails the Work.
func (k *localKeeper) file(ctx context.Context, spec *fleetv1.FileSpec) *fleetv1.Result {
	answer, err := k.fileAnswer(ctx, spec)
	if err != nil {
		errno := errnoOf(err)
		if errno == fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED {
			return &fleetv1.Result{Detail: err.Error()}
		}
		return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_File{File: &fleetv1.FileAnswer{Error: errno}}}
	}
	return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_File{File: answer}}
}

// fileAnswer calls the method of the Local that spec's op names, and returns what the method returned.
func (k *localKeeper) fileAnswer(ctx context.Context, spec *fleetv1.FileSpec) (*fleetv1.FileAnswer, error) {
	path := spec.GetPath()
	switch spec.GetOperation() {
	case fleetv1.FileOperation_FILE_OPERATION_READ:
		data, err := k.local.ReadFile(ctx, path)
		return &fleetv1.FileAnswer{Data: data}, err
	case fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED_CHUNK:
		data, err := k.local.ReadRootedChunk(ctx, spec.GetRoot(), spec.GetName(), spec.GetOffset(), spec.GetFileSize())
		return &fleetv1.FileAnswer{Data: data}, err
	case fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED:
		data, err := k.local.ReadRooted(ctx, spec.GetRoot(), spec.GetName())
		return &fleetv1.FileAnswer{Data: data}, err
	case fleetv1.FileOperation_FILE_OPERATION_STAT:
		return describe(k.local.Stat(ctx, path))
	case fleetv1.FileOperation_FILE_OPERATION_LSTAT:
		return describe(k.local.Lstat(ctx, path))
	case fleetv1.FileOperation_FILE_OPERATION_READ_DIR:
		return listing(k.local.ReadDir(ctx, path))
	case fleetv1.FileOperation_FILE_OPERATION_WRITE:
		return &fleetv1.FileAnswer{}, k.local.WriteFile(ctx, path, spec.GetData(), fs.FileMode(spec.GetPerm()))
	case fleetv1.FileOperation_FILE_OPERATION_SYMLINK:
		return &fleetv1.FileAnswer{}, k.local.Symlink(ctx, spec.GetTarget(), path)
	case fleetv1.FileOperation_FILE_OPERATION_MKDIR_TEMP:
		made, err := k.local.MkdirTemp(ctx, path, spec.GetPattern())
		return &fleetv1.FileAnswer{Path: made}, err
	case fleetv1.FileOperation_FILE_OPERATION_MKDIR_ALL:
		return &fleetv1.FileAnswer{}, k.local.MkdirAll(ctx, path, fs.FileMode(spec.GetPerm()))
	case fleetv1.FileOperation_FILE_OPERATION_REMOVE:
		return &fleetv1.FileAnswer{}, k.local.Remove(ctx, path)
	case fleetv1.FileOperation_FILE_OPERATION_REMOVE_ALL:
		return &fleetv1.FileAnswer{}, k.local.RemoveAll(ctx, path)
	case fleetv1.FileOperation_FILE_OPERATION_EVAL_SYMLINKS:
		resolved, err := k.local.EvalSymlinks(ctx, path)
		return &fleetv1.FileAnswer{Path: resolved}, err
	case fleetv1.FileOperation_FILE_OPERATION_UNSPECIFIED:
		// No method is named, so the error after the switch names the op.
	}
	return nil, fmt.Errorf("fake host: unknown file op %v", spec.GetOperation())
}

// describe returns the answer of a stat or lstat that returned info and err.
func describe(info fs.FileInfo, err error) (*fleetv1.FileAnswer, error) {
	if err != nil {
		return nil, err
	}
	return &fleetv1.FileAnswer{Info: infoOf(info)}, nil
}

// listing returns the answer of a read-dir that returned entries and err, with each entry's info.
func listing(entries []fs.DirEntry, err error) (*fleetv1.FileAnswer, error) {
	if err != nil {
		return nil, err
	}
	answer := &fleetv1.FileAnswer{}
	for _, entry := range entries {
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil, infoErr
		}
		answer.Entries = append(answer.Entries, infoOf(info))
	}
	return answer, nil
}

// infoOf returns the FileInfo that describes info on the wire.
func infoOf(info fs.FileInfo) *fleetv1.FileInfo {
	return &fleetv1.FileInfo{
		Name:    info.Name(),
		Size:    info.Size(),
		Mode:    uint32(info.Mode()),
		ModTime: timestamppb.New(info.ModTime()),
		IsDir:   info.IsDir(),
	}
}

// errnoOf returns the FileErrno that names the kind of fs error err is, or FILE_ERRNO_UNSPECIFIED when it is none of
// the kinds a FileErrno names.
func errnoOf(err error) fleetv1.FileErrno {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fleetv1.FileErrno_FILE_ERRNO_NOT_EXIST
	case errors.Is(err, fs.ErrExist):
		return fleetv1.FileErrno_FILE_ERRNO_EXIST
	case errors.Is(err, fs.ErrPermission):
		return fleetv1.FileErrno_FILE_ERRNO_PERMISSION
	case errors.Is(err, hostexec.ErrNotRegular):
		return fleetv1.FileErrno_FILE_ERRNO_NOT_REGULAR
	}
	return fleetv1.FileErrno_FILE_ERRNO_UNSPECIFIED
}

// gateLaunch starts the gate's child under a holder, and detaches from it, as the host's agent does.
func (k *localKeeper) gateLaunch(ctx context.Context, spec *fleetv1.GateSpec) *fleetv1.Result {
	held, err := k.local.Launch(ctx, hostexec.Launch{
		Scope:    spec.GetScope(),
		StateDir: spec.GetStateDir(),
		Session:  spec.GetSession(),
		Path:     spec.GetPath(),
		Args:     spec.GetArgs(),
		Dir:      spec.GetDir(),
		Env:      spec.GetEnv(),
		Limit:    time.Duration(spec.GetLimit()),
		Tail:     int(spec.GetTail()),
	})
	if err != nil {
		return failed(err)
	}
	return gateResult(held.Detach())
}

// exitRecord answers an exit_record Work with the exit record that the holder of dir left, when it left one.
func (k *localKeeper) exitRecord(dir string) *fleetv1.Result {
	exit, found := k.local.ExitRecord(dir)
	answer := &fleetv1.ExitAnswer{Written: found}
	if found {
		answer.Exit = protoExit(exit)
	}
	return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_ExitRecord{ExitRecord: answer}}
}

// protoExit returns exit as the host sends it on the wire.
func protoExit(exit holder.Exit) *fleetv1.Exit {
	out := &fleetv1.Exit{
		ExitReason:  exitReasonOf(exit.Reason),
		Code:        int64(exit.Code),
		Signal:      exit.Signal,
		StdoutEnd:   exit.StdoutEnd,
		Stdout:      exit.Stdout,
		StdoutBytes: exit.StdoutBytes,
		Stderr:      exit.Stderr,
		StderrBytes: exit.StderrBytes,
		KeyLines:    exit.KeyLines,
		MemoryKills: int64(exit.MemoryKills),
		CostUnread:  exit.CostUnread,
	}
	if exit.Cost != nil {
		out.Cost = &fleetv1.GateCost{CpuUsec: exit.Cost.CPUUsec, PeakBytes: exit.Cost.PeakBytes}
	}
	return out
}

// exitReasonOf returns the ExitReason that the holder's reason names, or EXIT_REASON_UNSPECIFIED when it names none.
func exitReasonOf(reason string) fleetv1.ExitReason {
	switch reason {
	case holder.ReasonExited:
		return fleetv1.ExitReason_EXIT_REASON_EXITED
	case holder.ReasonStopped:
		return fleetv1.ExitReason_EXIT_REASON_STOPPED
	case holder.ReasonLimit:
		return fleetv1.ExitReason_EXIT_REASON_LIMIT
	default:
		return fleetv1.ExitReason_EXIT_REASON_UNSPECIFIED
	}
}

// holderAlive answers a holder_alive Work with whether the holder of dir lives.
func holderAlive(dir string) *fleetv1.Result {
	alive, err := holder.Live(dir)
	if err != nil {
		return failed(err)
	}
	return &fleetv1.Result{
		Ok:     true,
		Answer: &fleetv1.Result_HolderAlive{HolderAlive: &fleetv1.AliveAnswer{Alive: alive}},
	}
}

// hostReadingsOf returns state as the host's readings carry it in its health.
func hostReadingsOf(state grants.HostState) *fleetv1.HostReadings {
	return &fleetv1.HostReadings{
		PressureSomeAvg10: state.PressureSomeAvg10,
		PressureRead:      state.PressureRead,
		MemTotal:          state.MemTotal,
		MemAvailable:      state.MemAvailable,
		Cpus:              int64(state.CPUs),
		GateSliceCpuUsec:  state.GateSliceCPUUsec,
		GateSliceMemory:   state.GateSliceMemory,
		Scopes:            state.Scopes,
	}
}

// gateResult returns the Result of a gate op that answers with no value and failed with err, or was ok when err is nil.
func gateResult(err error) *fleetv1.Result {
	if err != nil {
		return failed(err)
	}
	return &fleetv1.Result{Ok: true}
}

// failed returns the Result that reports err. Its result_code names the holder class of err.
func failed(err error) *fleetv1.Result {
	res := &fleetv1.Result{Detail: err.Error()}
	switch {
	case errors.Is(err, holder.ErrGone):
		res.ResultCode = fleetv1.ResultCode_RESULT_CODE_GONE
	case errors.Is(err, holder.ErrUnattachable):
		res.ResultCode = fleetv1.ResultCode_RESULT_CODE_UNATTACHABLE
	}
	return res
}

// processAlive reports whether the process with pid lives under the start time start, as /proc reports it. A start of 0 asks
// only whether pid lives.
func processAlive(pid int, start int64) bool {
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	got, err := procStart(string(raw))
	return err == nil && (start == 0 || got == start)
}

// procStart returns the start time, field 22, of a /proc/PID/stat line. The command name is in parentheses and may hold
// spaces, so the fields are counted after its last closing parenthesis.
func procStart(stat string) (int64, error) {
	const startField = 22 - 3
	end := strings.LastIndexByte(stat, ')')
	if end < 0 {
		return 0, fmt.Errorf("stat has no command name: %q", stat)
	}
	fields := strings.Fields(stat[end+1:])
	if len(fields) <= startField {
		return 0, fmt.Errorf("stat has %d fields after its command name", len(fields))
	}
	start, err := strconv.ParseInt(fields[startField], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("start time of stat: %w", err)
	}
	return start, nil
}

// procStartOf returns the start time of the process with pid, as /proc reports it.
func procStartOf(t *testing.T, pid int) int64 {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		t.Fatalf("read the stat of pid %d: %v", pid, err)
	}
	start, err := procStart(string(raw))
	if err != nil {
		t.Fatalf("start time of pid %d: %v", pid, err)
	}
	return start
}

// downKeeper is the Keeper of a host that no Take reaches. As the fleetctl Keeper does, it holds each call until the call's ctx
// ends, and then answers the unavailable error that fleetctl gives. The first call cancels cancel, so that call ends with its ctx.
type downKeeper struct {
	cancel context.CancelFunc
	calls  int
}

// Compile-time check that *downKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*downKeeper)(nil)

// CallHost holds the call until its ctx ends, and then answers that the host is unavailable.
func (k *downKeeper) CallHost(ctx context.Context, _ string, _ *fleetv1.Work) (*fleetv1.Result, error) {
	k.down(ctx)
	return nil, &fleetctl.UnavailableError{Host: "h1"}
}

// down counts the call, cancels the ctx of the first one, and holds the call until its ctx ends.
func (k *downKeeper) down(ctx context.Context) {
	k.calls++
	if k.calls == 1 {
		k.cancel()
	}
	<-ctx.Done()
}

// Ready reports the host not ready, with a channel that never closes.
func (*downKeeper) Ready(string) (bool, <-chan struct{}) {
	return false, make(chan struct{})
}

// Reach reports the host unreachable.
func (*downKeeper) Reach(string) (bool, <-chan struct{}) {
	return false, make(chan struct{})
}

// Heard returns the zero time, since the host is never heard from.
func (*downKeeper) Heard(string) time.Time {
	return time.Time{}
}

// Heartbeat has no heartbeat to return.
func (*downKeeper) Heartbeat(context.Context, string) (*fleetv1.Heartbeat, time.Time, error) {
	return nil, time.Time{}, errors.New("down host: no heartbeat")
}

// Health has no health message to return, since the down host sends none.
func (*downKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	return &fleetv1.Health{}, time.Time{}, nil
}

// Follow answers that the host is unavailable, since the down host runs no follow.
func (*downKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	return "", &fleetctl.UnavailableError{Host: "h1"}
}

// Feed returns a FollowFeed with no pushes, since the down host runs no follow.
func (*downKeeper) Feed(string, string, int64) fleethost.FollowFeed {
	return refusedFeed{}
}

// Cursor answers that the host is unavailable, since the down host runs no follow.
func (*downKeeper) Cursor(context.Context, string, *fleetv1.Cursor) error {
	return &fleetctl.UnavailableError{Host: "h1"}
}

// newHost returns the Host of a host named h1 that keeper answers, on the test clock.
func newHost(keeper fleethost.Keeper) *fleethost.Host {
	return fleethost.New(fleethost.Config{Name: "h1", Keeper: keeper, Clock: testClock{}})
}

// makeShortRoot returns a new state directory short enough that a holder's socket path fits in sun_path, which t.TempDir's
// paths can overflow. The caller removes it.
func makeShortRoot() (string, error) {
	root, err := os.MkdirTemp("", "fleethost")
	if err != nil {
		return "", fmt.Errorf("make state dir: %w", err)
	}
	return root, nil
}

// shortStateDir returns a makeShortRoot directory that is removed when the test ends.
func shortStateDir(t *testing.T) string {
	t.Helper()
	root, err := makeShortRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		if rmErr := os.RemoveAll(root); rmErr != nil {
			t.Errorf("remove %s: %v", root, rmErr)
		}
	})
	return root
}

// makeFIFO makes the release FIFO of a gate's child at a path in a new directory of the test, and returns the path.
func makeFIFO(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "release")
	if err := syscall.Mkfifo(path, fifoMode); err != nil {
		t.Fatalf("mkfifo %s: %v", path, err)
	}
	return path
}

// release lets a gate's child run on: it writes a line to the release FIFO, which the child reads once it blocks on it.
func release(t *testing.T, fifo string) {
	t.Helper()
	file, err := os.OpenFile(fifo, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open %s: %v", fifo, err)
	}
	if _, err = file.WriteString("go\n"); err != nil {
		t.Fatalf("write %s: %v", fifo, err)
	}
	if err = file.Close(); err != nil {
		t.Fatalf("close %s: %v", fifo, err)
	}
}

// launchGate launches session as a gate under stateDir, with the child gateScript, which waits on fifo. The session is
// cleared when the test ends. It returns the child's Held and the session's directory.
func launchGate(t *testing.T, exec *fleethost.Exec, stateDir, session, fifo string) (hostexec.Held, string) {
	t.Helper()
	held, err := exec.Launch(t.Context(), hostexec.Launch{
		StateDir: stateDir,
		Session:  session,
		Path:     "/bin/sh",
		Args:     []string{"-c", gateScript},
		Env:      []string{"RELEASE=" + fifo},
		Limit:    gateLimit,
	})
	if err != nil {
		t.Fatalf("Launch %s: %v", session, err)
	}
	dir, err := exec.SessionDir(filepath.Join(stateDir, "holders"), session)
	if err != nil {
		t.Fatalf("SessionDir %s: %v", session, err)
	}
	t.Cleanup(func() {
		if clearErr := exec.Clear(context.WithoutCancel(t.Context()), dir); clearErr != nil {
			t.Errorf("clear %s: %v", dir, clearErr)
		}
	})
	return held, dir
}

// requireSame fails t unless got and gotErr match want and wantErr: both errors nil, or both non-nil, and the bytes equal.
func requireSame(t *testing.T, what string, got []byte, gotErr error, want []byte, wantErr error) {
	t.Helper()
	if (gotErr == nil) != (wantErr == nil) {
		t.Fatalf("%s: error = %v, want %v", what, gotErr, wantErr)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", what, got, want)
	}
}

// requireUnreachable fails t unless err matches holderhost.ErrUnreachable and names the host h1.
func requireUnreachable(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, holderhost.ErrUnreachable) {
		t.Fatalf("err = %v, want one matching holderhost.ErrUnreachable", err)
	}
	if !strings.Contains(err.Error(), "h1") {
		t.Fatalf("err = %v, want it to name host h1", err)
	}
}

// TestExecGit runs git on the host and checks that its stdout, stdin and environment match what Local gives for the same run.
func TestExecGit(t *testing.T) {
	t.Parallel()
	local := hostexec.NewLocal()
	exec := newHost(&localKeeper{local: local}).Exec()
	repo := t.TempDir()
	if _, err := exec.Git(t.Context(), hostexec.GitCall{Dir: repo, Args: []string{"init", "-q"}}); err != nil {
		t.Fatalf("Git init: %v", err)
	}
	cases := []struct {
		name string
		call hostexec.GitCall
	}{
		{"git dir", hostexec.GitCall{Dir: repo, Args: []string{"rev-parse", "--git-dir"}}},
		{"stdin", hostexec.GitCall{Dir: repo, Args: []string{"hash-object", "--stdin"}, Stdin: []byte("hello\n")}},
		{"env", hostexec.GitCall{Dir: repo, Args: []string{"config", "--get", "user.name"}, Env: []string{
			"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=user.name", "GIT_CONFIG_VALUE_0=orrery",
		}}},
	}
	for _, tc := range cases {
		got, gotErr := exec.Git(t.Context(), tc.call)
		want, wantErr := local.Git(t.Context(), tc.call)
		requireSame(t, tc.name, got, gotErr, want, wantErr)
	}
}

// TestExecGitError checks that a git which exits non-zero returns a *hostexec.GitError with the args, exit code, stdout and
// stderr that Local's run of the same git has.
func TestExecGitError(t *testing.T) {
	t.Parallel()
	local := hostexec.NewLocal()
	exec := newHost(&localKeeper{local: local}).Exec()
	call := hostexec.GitCall{Dir: t.TempDir(), Args: []string{"rev-parse", "--verify", "no-such-ref"}}
	_, gotErr := exec.Git(t.Context(), call)
	_, wantErr := local.Git(t.Context(), call)
	var got, want *hostexec.GitError
	if !errors.As(gotErr, &got) {
		t.Fatalf("Git error = %v, want a *hostexec.GitError", gotErr)
	}
	if !errors.As(wantErr, &want) {
		t.Fatalf("Local error = %v, want a *hostexec.GitError", wantErr)
	}
	if !reflect.DeepEqual(got.Args, want.Args) || got.ExitCode != want.ExitCode {
		t.Fatalf("GitError args %v exit %d, want %v exit %d", got.Args, got.ExitCode, want.Args, want.ExitCode)
	}
	if !bytes.Equal(got.Stdout, want.Stdout) || !bytes.Equal(got.Stderr, want.Stderr) {
		t.Fatalf("GitError stdout %q stderr %q, want %q %q", got.Stdout, got.Stderr, want.Stdout, want.Stderr)
	}
	if got.Err == nil || got.Unwrap() == nil {
		t.Fatalf("GitError cause = %v, want the cause the run reported", got.Err)
	}
}

// TestExecCommandError checks that a program which exits non-zero returns a *hostexec.CommandError, as Local's does, and that
// a program that cannot start returns an error that is not one.
func TestExecCommandError(t *testing.T) {
	t.Parallel()
	local := hostexec.NewLocal()
	exec := newHost(&localKeeper{local: local}).Exec()
	failing := hostexec.CommandCall{Dir: t.TempDir(), Argv: []string{"/bin/sh", "-c", "echo out; echo err >&2; exit 3"}}
	_, gotErr := exec.Command(t.Context(), failing)
	_, wantErr := local.Command(t.Context(), failing)
	var got, want *hostexec.CommandError
	if !errors.As(gotErr, &got) {
		t.Fatalf("Command error = %v, want a *hostexec.CommandError", gotErr)
	}
	if !errors.As(wantErr, &want) {
		t.Fatalf("Local error = %v, want a *hostexec.CommandError", wantErr)
	}
	if got.ExitCode != want.ExitCode || !bytes.Equal(got.Stdout, want.Stdout) || !bytes.Equal(got.Stderr, want.Stderr) {
		t.Fatalf("CommandError exit %d stdout %q stderr %q, want exit %d %q %q",
			got.ExitCode, got.Stdout, got.Stderr, want.ExitCode, want.Stdout, want.Stderr)
	}
	missing := hostexec.CommandCall{Dir: filepath.Join(t.TempDir(), "missing"), Argv: []string{"/bin/true"}}
	_, gotErr = exec.Command(t.Context(), missing)
	var notRun *hostexec.CommandError
	if gotErr == nil || errors.As(gotErr, &notRun) {
		t.Fatalf("Command that cannot start error = %v, want an error that is not a *hostexec.CommandError", gotErr)
	}
}

// TestExecFilesKeepFsErrors checks that each file op on the host returns the fs error of its kind, so errors.Is matches
// fs.ErrNotExist, fs.ErrExist, fs.ErrPermission and hostexec.ErrNotRegular as it does for Local, and that the ops that
// succeed answer as Local does.
func TestExecFilesKeepFsErrors(t *testing.T) {
	t.Parallel()
	exec := newHost(&localKeeper{local: hostexec.NewLocal()}).Exec()
	t.Run("missing paths are not-exist", func(t *testing.T) {
		t.Parallel()
		missing := filepath.Join(t.TempDir(), "missing")
		_, err := exec.ReadFile(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
		_, err = exec.Stat(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
		_, err = exec.Lstat(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
		_, err = exec.ReadDir(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
		_, err = exec.EvalSymlinks(t.Context(), missing)
		requireErrIs(t, err, fs.ErrNotExist)
	})
	t.Run("an existing link is exist", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		err := exec.Symlink(t.Context(), "target", filepath.Join(dir, "link"))
		if err != nil {
			t.Fatalf("Symlink: %v", err)
		}
		err = exec.Symlink(t.Context(), "target", filepath.Join(dir, "link"))
		requireErrIs(t, err, fs.ErrExist)
	})
	t.Run("an unreadable file is permission", func(t *testing.T) {
		t.Parallel()
		path := filepath.Join(t.TempDir(), "locked")
		if err := os.WriteFile(path, []byte("secret"), 0o000); err != nil {
			t.Fatalf("write: %v", err)
		}
		_, err := exec.ReadFile(t.Context(), path)
		requireErrIs(t, err, fs.ErrPermission)
	})
	t.Run("a rooted read of what is not a regular file is not-regular", func(t *testing.T) {
		t.Parallel()
		root := t.TempDir()
		if err := os.Mkdir(filepath.Join(root, "dir"), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Symlink("dir", filepath.Join(root, "link")); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		_, err := exec.ReadRooted(t.Context(), root, "dir")
		requireErrIs(t, err, hostexec.ErrNotRegular)
		_, err = exec.ReadRooted(t.Context(), root, "link")
		requireErrIs(t, err, hostexec.ErrNotRegular)
	})
	t.Run("files and directories answer as Local does", func(t *testing.T) {
		t.Parallel()
		checkFilesAgainstLocal(t, exec)
	})
}

// requireErrIs fails t unless err matches want under errors.Is.
func requireErrIs(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want one matching %v", err, want)
	}
}

// checkFilesAgainstLocal runs the ops that succeed, on the host and on Local, and checks that each answers the same.
func checkFilesAgainstLocal(t *testing.T, exec *fleethost.Exec) {
	t.Helper()
	local := hostexec.NewLocal()
	dir := t.TempDir()
	path := filepath.Join(dir, "file")
	if err := exec.WriteFile(t.Context(), path, []byte("contents"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	data, err := exec.ReadFile(t.Context(), path)
	requireSame(t, "ReadFile", data, err, []byte("contents"), nil)
	want, wantErr := local.Stat(t.Context(), path)
	got, err := exec.Stat(t.Context(), path)
	if err != nil || wantErr != nil {
		t.Fatalf("Stat errors = %v, %v, want none", err, wantErr)
	}
	if got.Name() != want.Name() || got.Size() != want.Size() || got.Mode() != want.Mode() ||
		got.IsDir() != want.IsDir() {
		t.Fatalf(
			"Stat = %v %d %v, want %v %d %v",
			got.Name(),
			got.Size(),
			got.Mode(),
			want.Name(),
			want.Size(),
			want.Mode(),
		)
	}
	if !got.ModTime().Equal(want.ModTime()) {
		t.Fatalf("Stat mod time = %v, want %v", got.ModTime(), want.ModTime())
	}
	if err = exec.Symlink(t.Context(), path, filepath.Join(dir, "link")); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	lstat, err := exec.Lstat(t.Context(), filepath.Join(dir, "link"))
	if err != nil || lstat.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("Lstat of the link = %v, %v, want a symlink", lstat, err)
	}
	entries, err := exec.ReadDir(t.Context(), dir)
	if err != nil || len(entries) != 2 || entries[0].Name() != "file" || entries[1].Name() != "link" {
		t.Fatalf("ReadDir = %v, %v, want file and link", entries, err)
	}
	made, err := exec.MkdirTemp(t.Context(), dir, "made-")
	if err != nil || filepath.Dir(made) != dir {
		t.Fatalf("MkdirTemp = %q, %v, want a directory in %s", made, err, dir)
	}
	if err = exec.MkdirAll(t.Context(), filepath.Join(dir, "a", "b"), 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if err = exec.RemoveAll(t.Context(), filepath.Join(dir, "absent")); err != nil {
		t.Fatalf("RemoveAll of a missing path: %v", err)
	}
	if err = exec.Remove(t.Context(), path); err != nil {
		t.Fatalf("Remove: %v", err)
	}
}

// TestExecGateLaunchAndEnd runs a gate on the host through a real holder: it launches the gate and reads its end, reattaches
// to it, stops it and clears it, and reads an exit record. Each step matches what Local gives.
func TestExecGateLaunchAndEnd(t *testing.T) {
	t.Parallel()
	exec := newHost(&localKeeper{local: hostexec.NewLocal()}).Exec()
	stateDir := shortStateDir(t)
	t.Run("launch waits for the child and reads its exit", func(t *testing.T) {
		t.Parallel()
		fifo := makeFIFO(t)
		held, dir := launchGate(t, exec, stateDir, "end", fifo)
		if _, ended := held.Exit(); ended {
			t.Fatal("Exit reports the child ended before it was released")
		}
		release(t, fifo)
		if err := held.Wait(); err == nil || err.Error() != "exit status 3" {
			t.Fatalf("Wait = %v, want exit status 3", err)
		}
		requireExit(t, exec, dir)
		if err := exec.Clear(t.Context(), dir); err != nil {
			t.Fatalf("Clear: %v", err)
		}
		if _, err := os.Lstat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Clear left %s: %v", dir, err)
		}
	})
	t.Run("reattach takes over a detached gate", func(t *testing.T) {
		t.Parallel()
		fifo := makeFIFO(t)
		held, dir := launchGate(t, exec, stateDir, "reattach", fifo)
		if err := held.Detach(); err != nil {
			t.Fatalf("Detach: %v", err)
		}
		reattached, err := exec.Reattach(t.Context(), dir, "")
		if err != nil {
			t.Fatalf("Reattach: %v", err)
		}
		release(t, fifo)
		if err = reattached.Wait(); err == nil || err.Error() != "exit status 3" {
			t.Fatalf("Wait of the reattached child = %v, want exit status 3", err)
		}
	})
	t.Run("stop ends the holder and leaves its directory", func(t *testing.T) {
		t.Parallel()
		_, dir := launchGate(t, exec, stateDir, "stop", makeFIFO(t))
		if err := exec.Stop(t.Context(), dir); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if _, err := os.Lstat(dir); err != nil {
			t.Fatalf("Stop left no directory at %s: %v", dir, err)
		}
	})
	t.Run("reattach to no holder is gone", func(t *testing.T) {
		t.Parallel()
		held, err := exec.Reattach(t.Context(), filepath.Join(stateDir, "holders", "nobody"), "")
		if err != nil {
			t.Fatalf("Reattach: %v", err)
		}
		requireErrIs(t, held.Wait(), hostexec.ErrGone)
	})
}

// endingBeforeAttach is a Keeper whose gate follow is queued only once the gate's child has ended. Its Follow calls beforeAttach
// with the holder's directory before it follows, as a child that ends within the launch's round trip does.
type endingBeforeAttach struct {
	*localKeeper
	beforeAttach func(dir string)
}

// Follow calls beforeAttach for a gate's follow, and then follows as localKeeper does.
func (k endingBeforeAttach) Follow(ctx context.Context, name string, work *fleetv1.Work) (string, error) {
	if spec := work.GetFollow(); spec.GetGate() {
		k.beforeAttach(spec.GetHolderDir())
	}
	return k.localKeeper.Follow(ctx, name, work)
}

// TestExecGateEndedBeforeAttachKeepsItsRecord launches a gate whose child ends before the Exec's follow of it is queued, as a
// child that ends within the launch's round trip does. The child is held until the test releases it, after the launch, and the
// follow is queued only once the holder has ended, which holder.Ended waits for on the holder's lock. The follow then settles
// with the record the holder left, which Wait returns, and the record must stay in the gate's directory: the engine reads a
// gate's outcome from that record when its launch fails, so clearing it would make a gate that ran look like a launch that
// never did.
func TestExecGateEndedBeforeAttachKeepsItsRecord(t *testing.T) {
	t.Parallel()
	stateDir := shortStateDir(t)
	const session = "ended-before-attach"
	fifo := makeFIFO(t)
	keeper := endingBeforeAttach{localKeeper: &localKeeper{local: hostexec.NewLocal()}, beforeAttach: func(dir string) {
		release(t, fifo)
		if _, _, err := holder.Ended(t.Context(), dir); err != nil {
			t.Fatalf("wait for the holder %s to end: %v", dir, err)
		}
	}}
	exec := newHost(keeper).Exec()
	dir, err := exec.SessionDir(filepath.Join(stateDir, "holders"), session)
	if err != nil {
		t.Fatalf("SessionDir %s: %v", session, err)
	}
	t.Cleanup(func() {
		if clearErr := exec.Clear(context.WithoutCancel(t.Context()), dir); clearErr != nil {
			t.Errorf("clear %s: %v", dir, clearErr)
		}
	})
	held, err := exec.Launch(t.Context(), hostexec.Launch{
		StateDir: stateDir,
		Session:  session,
		Path:     "/bin/sh",
		Args:     []string{"-c", gateScript},
		Env:      []string{"RELEASE=" + fifo},
		Limit:    gateLimit,
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err = held.Wait(); err == nil || err.Error() != "exit status 3" {
		t.Fatalf("Wait = %v, want exit status 3: the follow reads the record of a child that ended before it", err)
	}
	if _, err = os.Lstat(dir); err != nil {
		t.Fatalf("the follow left no directory at %s: %v", dir, err)
	}
	requireExit(t, exec, dir)
}

// observedEnd is a Keeper whose gate follow attaches while another observer holds the lock of the holder that has ended, as a
// probe of a holder does. Its Follow releases the gate's child, takes the session lock, which the holder holds until it has
// ended, and holds it while localKeeper follows the gate. Each step waits on a signal: the child's release and the lock.
type observedEnd struct {
	*localKeeper
	t    *testing.T
	fifo string
}

// Follow releases the child, takes the lock of the gate's holder once the holder has ended, and follows the gate with the lock
// held. A follow of a session is refused by localKeeper, as it always is.
func (k observedEnd) Follow(ctx context.Context, name string, work *fleetv1.Work) (string, error) {
	spec := work.GetFollow()
	if !spec.GetGate() {
		return k.localKeeper.Follow(ctx, name, work)
	}
	dir := spec.GetHolderDir()
	release(k.t, k.fifo)
	observer, err := os.OpenFile(filepath.Join(dir, holder.LockName), os.O_RDWR, 0)
	if err != nil {
		k.t.Fatalf("open the lock of %s: %v", dir, err)
	}
	defer func() {
		if closeErr := observer.Close(); closeErr != nil {
			k.t.Errorf("release the lock of %s: %v", dir, closeErr)
		}
	}()
	// The holder holds the lock until it has written its exit record and closed its socket, so this blocking take waits for the
	// holder's end and then holds the lock the holder released.
	if err = syscall.Flock(int(observer.Fd()), syscall.LOCK_EX); err != nil {
		k.t.Fatalf("take the lock of %s: %v", dir, err)
	}
	return k.localKeeper.Follow(ctx, name, work)
}

// TestExecGateEndedBeforeAttachRaceOrder forces the order TestExecGateEndedBeforeAttachKeepsItsRecord hit under load: the gate's
// follow attaches to a holder that has ended while another observer holds the holder's session lock. The order comes from the
// child's release and the lock, not from timing. The follow settles with the record the holder left, which Wait returns, and the
// record stays in the gate's directory, as that test requires.
func TestExecGateEndedBeforeAttachRaceOrder(t *testing.T) {
	t.Parallel()
	stateDir := shortStateDir(t)
	const session = "ended-before-attach-order"
	fifo := makeFIFO(t)
	exec := newHost(observedEnd{localKeeper: &localKeeper{local: hostexec.NewLocal()}, t: t, fifo: fifo}).Exec()
	held, dir := launchGate(t, exec, stateDir, session, fifo)
	if err := held.Wait(); err == nil || err.Error() != "exit status 3" {
		t.Fatalf("Wait = %v, want exit status 3: the follow reads the record of a child that ended before it", err)
	}
	if _, err := os.Lstat(dir); err != nil {
		t.Fatalf("the follow left no directory at %s: %v", dir, err)
	}
	requireExit(t, exec, dir)
}

// requireExit fails t unless the exit record of dir on the host is the one the gate's child left: it exited with status 3 after
// it wrote done, and the Local's exit record of dir is the same.
func requireExit(t *testing.T, exec *fleethost.Exec, dir string) {
	t.Helper()
	exit, found := exec.ExitRecord(dir)
	if !found || exit.Reason != hostexec.ReasonExited || exit.Code != 3 || exit.Stdout != "done\n" {
		t.Fatalf("ExitRecord = %+v, %v, want the child's exit 3 with done", exit, found)
	}
	want, ok := hostexec.NewLocal().ExitRecord(dir)
	if !ok || !reflect.DeepEqual(exit, want) {
		t.Fatalf("ExitRecord = %+v, want the Local record %+v, %v", exit, want, ok)
	}
}

// TestExecGrantChecks checks the process, holder and host-state answers of the host: a process is alive under its own start
// time and not under another, a holder lives while its gate runs, and the host's state is the one it reports.
func TestExecGrantChecks(t *testing.T) {
	t.Parallel()
	state := grants.HostState{
		PressureSomeAvg10: 1.5,
		PressureRead:      true,
		MemTotal:          8 << 30,
		MemAvailable:      4 << 30,
		CPUs:              2,
		GateSliceCPUUsec:  9,
		GateSliceMemory:   7,
		Scopes:            map[string]uint64{"unit": 3},
	}
	host := newHost(&localKeeper{local: hostexec.NewLocal(), state: state})
	pid := os.Getpid()
	start := procStartOf(t, pid)
	t.Run("a process is alive under its own start time", func(t *testing.T) {
		t.Parallel()
		requireAlive(t, host, pid, start, true)
		requireAlive(t, host, pid, 0, true)
		requireAlive(t, host, pid, start+1, false)
		requireAlive(t, host, 1<<30, 0, false)
	})
	t.Run("a holder lives while its gate runs", func(t *testing.T) {
		t.Parallel()
		exec := host.Exec()
		stateDir := shortStateDir(t)
		fifo := makeFIFO(t)
		_, dir := launchGate(t, exec, stateDir, "grant", fifo)
		alive, err := host.HolderAlive(t.Context(), dir)
		if err != nil || !alive {
			t.Fatalf("HolderAlive of a running gate = %v, %v, want true", alive, err)
		}
		if err = exec.Clear(t.Context(), dir); err != nil {
			t.Fatalf("Clear: %v", err)
		}
		alive, err = host.HolderAlive(t.Context(), dir)
		if err != nil || alive {
			t.Fatalf("HolderAlive of a cleared gate = %v, %v, want false", alive, err)
		}
	})
	t.Run("the host state is the one the host reports", func(t *testing.T) {
		t.Parallel()
		got, err := host.HostState(t.Context())
		if err != nil {
			t.Fatalf("HostState: %v", err)
		}
		if !reflect.DeepEqual(got, state) {
			t.Fatalf("HostState = %+v, want %+v", got, state)
		}
	})
}

// requireAlive fails t unless ProcessAlive of pid under start on host is want.
func requireAlive(t *testing.T, host *fleethost.Host, pid int, start int64, want bool) {
	t.Helper()
	got, err := host.ProcessAlive(t.Context(), pid, start)
	if err != nil || got != want {
		t.Fatalf("ProcessAlive(%d, %d) = %v, %v, want %v", pid, start, got, err, want)
	}
}

// TestExecUnreachable checks that a host op the Keeper ends unanswered, as it does when the op's ctx ends, fails with an error
// that matches holderhost.ErrUnreachable and names the host. HostState asks no host, since it reads the host's health.
func TestExecUnreachable(t *testing.T) {
	t.Parallel()
	t.Run("a call ends with its ctx", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		keeper := &downKeeper{cancel: cancel}
		_, err := newHost(keeper).Exec().Git(ctx, hostexec.GitCall{Dir: t.TempDir(), Args: []string{"status"}})
		requireUnreachable(t, err)
	})
	t.Run("an attach ends with its ctx", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		keeper := &downKeeper{cancel: cancel}
		_, err := newHost(keeper).Exec().Reattach(ctx, filepath.Join(t.TempDir(), "holder"), "")
		requireUnreachable(t, err)
	})
	t.Run("host state asks no host", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		keeper := &downKeeper{cancel: cancel}
		if _, err := newHost(keeper).HostState(ctx); err == nil {
			t.Fatal("HostState of a host that sent no health = nil error, want one")
		}
		if keeper.calls != 0 {
			t.Fatalf("HostState asked the host %d times, want none: it reads the host's health", keeper.calls)
		}
	})
}

// offlineKeeper is the Keeper of a host that holds no open Take and reads offline. As the fleetctl Keeper does, it stores each
// call and holds it until the host answers: its CallHost answers ProcessAlive once answer is closed, and sends on parked each
// time a call is held, so the test knows the call is waiting before it moves on.
type offlineKeeper struct {
	calls  int
	answer chan struct{}
	parked chan struct{}
}

// Compile-time check that *offlineKeeper is a fleethost.Keeper.
var _ fleethost.Keeper = (*offlineKeeper)(nil)

// newOfflineKeeper returns an offlineKeeper whose host has not answered.
func newOfflineKeeper() *offlineKeeper {
	return &offlineKeeper{answer: make(chan struct{}), parked: make(chan struct{}, 1)}
}

// CallHost holds the call until the host answers, and then answers ProcessAlive with the host's answer.
func (k *offlineKeeper) CallHost(context.Context, string, *fleetv1.Work) (*fleetv1.Result, error) {
	k.calls++
	k.parked <- struct{}{}
	<-k.answer
	return &fleetv1.Result{
		Ok:     true,
		Answer: &fleetv1.Result_ProcessAlive{ProcessAlive: &fleetv1.AliveAnswer{Alive: true}},
	}, nil
}

// Ready reports the host not ready, with a channel that never closes.
func (*offlineKeeper) Ready(string) (bool, <-chan struct{}) {
	return false, make(chan struct{})
}

// Reach reports the host offline, with a channel that never closes.
func (*offlineKeeper) Reach(string) (bool, <-chan struct{}) {
	return false, make(chan struct{})
}

// Heard returns the zero time.
func (*offlineKeeper) Heard(string) time.Time {
	return time.Time{}
}

// Heartbeat has no heartbeat to return.
func (*offlineKeeper) Heartbeat(context.Context, string) (*fleetv1.Heartbeat, time.Time, error) {
	return nil, time.Time{}, errors.New("offline host: no heartbeat")
}

// Health has no health message to return, since the offline host sends none.
func (*offlineKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	return &fleetv1.Health{}, time.Time{}, nil
}

// Follow answers that the host is unavailable, since the offline host runs no follow.
func (*offlineKeeper) Follow(context.Context, string, *fleetv1.Work) (string, error) {
	return "", &fleetctl.UnavailableError{Host: "h1"}
}

// Feed returns a FollowFeed with no pushes, since the offline host runs no follow.
func (*offlineKeeper) Feed(string, string, int64) fleethost.FollowFeed {
	return refusedFeed{}
}

// Cursor answers that the host is unavailable, since the offline host runs no follow.
func (*offlineKeeper) Cursor(context.Context, string, *fleetv1.Cursor) error {
	return &fleetctl.UnavailableError{Host: "h1"}
}

// TestExecWaitsOnAnOfflineHost checks that a host op for a host that reads offline and holds no open Take is held by the Keeper
// until the host answers, and ends with the host's answer. The op asks the host once: it does not ask again on a host's
// readiness, so a caller that cannot end its ctx is not failed by a host that is offline for a while.
func TestExecWaitsOnAnOfflineHost(t *testing.T) {
	t.Parallel()
	keeper := newOfflineKeeper()
	answers := make(chan error, 1)
	go func() {
		alive, err := newHost(keeper).ProcessAlive(t.Context(), 1, 1)
		if err == nil && !alive {
			err = errors.New("ProcessAlive = false, want the host's answer true")
		}
		answers <- err
	}()
	<-keeper.parked
	select {
	case err := <-answers:
		t.Fatalf("the op ended with %v while the host had not answered, want it to wait for the host", err)
	default:
	}
	close(keeper.answer)
	if err := <-answers; err != nil {
		t.Fatalf("the op ended with %v once the host answered, want the host's answer", err)
	}
	if keeper.calls != 1 {
		t.Fatalf("the op asked the host %d times, want 1: the Keeper holds the call until the host answers",
			keeper.calls)
	}
}

func TestExecRootedChunk(t *testing.T) {
	exec := newHost(&localKeeper{local: hostexec.NewLocal()}).Exec()
	root := t.TempDir()
	data := make([]byte, hostexec.RootedChunkSize+3)
	copy(data[hostexec.RootedChunkSize:], "end")
	if err := os.WriteFile(filepath.Join(root, "profile"), data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, pos := range []int64{0, hostexec.RootedChunkSize, int64(len(data))} {
		chunk, err := exec.ReadRootedChunk(t.Context(), root, "profile", pos, int64(len(data)))
		if err != nil || !bytes.Equal(chunk, data[pos:min(int64(len(data)), pos+hostexec.RootedChunkSize)]) {
			t.Fatalf("offset %d: %d bytes, %v", pos, len(chunk), err)
		}
	}
	for _, pos := range []int64{-1, int64(len(data) + 1)} {
		if _, err := exec.ReadRootedChunk(t.Context(), root, "profile", pos, int64(len(data))); err == nil {
			t.Errorf("accepted offset %d", pos)
		}
	}
}
