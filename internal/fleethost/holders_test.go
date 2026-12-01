package fleethost_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/holdertest"
	"github.com/joshsymonds/orrery/internal/node"
)

// TestMain builds orrery and puts it first on PATH, since a session runs under orrery's holder (see holdertest.Main).
func TestMain(m *testing.M) {
	os.Exit(holdertest.Main(m))
}

// hostName is the orrery name of the host the tests run against.
const hostName = "host-a"

// fakeClaudeScript stands in for claude. It writes the path it runs as and then its arguments, one to a line, to a file
// named args in its working directory. It then writes two stdout lines, an init line and a second line, and reads its
// stdin until the stdin ends.
const fakeClaudeScript = `#!/bin/sh
for arg in "$0" "$@"; do printf '%s\n' "$arg"; done > args
printf '%s\n' '{"type":"system","subtype":"init"}'
printf '%s\n' '{"type":"fake","n":2}'
while IFS= read -r _; do :; done
`

// fakeKeeper is the fleethost.Keeper of these tests. It carries out each Work of its host on local, so the holders it
// starts, attaches, ends and reads are real holders, and it answers each Work with the Result that a host gives it.
type fakeKeeper struct {
	local *holderhost.Local
	// holders is the directory that holds each session's holder directory.
	holders string
	// reply, when set, answers each CallHost in place of the holder Works. The pane tests set it.
	reply func(*fleetv1.Work) (*fleetv1.Result, error)
	// withdrawEnd makes each end Work fail, as the Work fails when its host's take ends before it is answered.
	// withdrawAttach makes each attach Work answer a withdrawn Result.
	withdrawEnd    bool
	withdrawAttach bool
	// reach, heard and heartbeat are what Reach, Heard and Heartbeat answer.
	reach     bool
	heard     time.Time
	heartbeat *fleetv1.Heartbeat
	// mu guards asked and conns.
	mu sync.Mutex
	// asked holds each Work the Keeper was asked to carry out, in order.
	asked []*fleetv1.Work
	// conns holds each attach connection the Keeper dialed.
	conns []net.Conn
}

var _ fleethost.Keeper = (*fakeKeeper)(nil)

// record notes that the Keeper was asked to carry out work.
func (k *fakeKeeper) record(work *fleetv1.Work) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked = append(k.asked, work)
}

// works returns each Work the Keeper was asked to carry out, in order.
func (k *fakeKeeper) works() []*fleetv1.Work {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.asked)
}

// kinds returns the kind of each Work the Keeper was asked to carry out, in order, as Go names it.
func (k *fakeKeeper) kinds() []string {
	works := k.works()
	kinds := make([]string, 0, len(works))
	for _, work := range works {
		kinds = append(kinds, fmt.Sprintf("%T", work.GetKind()))
	}
	return kinds
}

// dropConns closes every attach connection the Keeper dialed, as a host that left drops its connections. It returns the
// errors of closing them.
func (k *fakeKeeper) dropConns() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	var errs error
	for _, conn := range k.conns {
		errs = errors.Join(errs, conn.Close())
	}
	return errs
}

// dirOf returns the holder directory of session.
func (k *fakeKeeper) dirOf(session string) string {
	return filepath.Join(k.holders, session)
}

// CallHost carries out each Work that is not a link, and answers with its Result.
func (k *fakeKeeper) CallHost(ctx context.Context, _ string, work *fleetv1.Work) (*fleetv1.Result, error) {
	k.record(work)
	if k.reply != nil {
		return k.reply(work)
	}
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_Launch:
		return result(k.launch(ctx, kind.Launch)), nil
	case *fleetv1.Work_Stop:
		return result(k.local.Stop(ctx, kind.Stop.GetSession())), nil
	case *fleetv1.Work_Kill:
		return result(k.local.Kill(ctx, kind.Kill.GetSession())), nil
	case *fleetv1.Work_Clear:
		return result(k.local.Clear(ctx, kind.Clear.GetSession())), nil
	case *fleetv1.Work_StopOrphan:
		return result(k.local.StopOrphan(ctx, kind.StopOrphan.GetSession())), nil
	case *fleetv1.Work_Sessions:
		ids, err := k.local.Sessions(ctx)
		if err != nil {
			return result(err), nil
		}
		sessions := &fleetv1.SessionsAnswer{Sessions: ids}
		return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_Sessions{Sessions: sessions}}, nil
	case *fleetv1.Work_End:
		if k.withdrawEnd {
			return nil, errors.New("the host's take ended before the end was answered")
		}
		return k.end(kind.End.GetSession()), nil
	}
	return nil, fmt.Errorf("fake keeper: no host answers a work of kind %T", work.GetKind())
}

// Link carries out each link Work: an attach dials the holder's socket, and a gone Work streams the spool of the gone
// holder over a pipe. Each answers with the Result that a host gives.
func (k *fakeKeeper) Link(ctx context.Context, _ string, work *fleetv1.Work) (net.Conn, *fleetv1.Result, error) {
	k.record(work)
	switch kind := work.GetKind().(type) {
	case *fleetv1.Work_Attach:
		return k.attach(ctx, kind.Attach.GetSession())
	case *fleetv1.Work_Gone:
		return k.gone(kind.Gone)
	}
	return nil, nil, fmt.Errorf("fake keeper: no host links a work of kind %T", work.GetKind())
}

// Reach answers the reach field, with a channel that never closes.
func (k *fakeKeeper) Reach(string) (bool, <-chan struct{}) {
	return k.reach, make(chan struct{})
}

// Heard answers the heard field.
func (k *fakeKeeper) Heard(string) time.Time {
	return k.heard
}

// Heartbeat answers the heartbeat and heard fields, with no error.
func (k *fakeKeeper) Heartbeat(context.Context, string) (*fleetv1.Heartbeat, time.Time, error) {
	return k.heartbeat, k.heard, nil
}

// launch starts the session of a launch Work under the Local, and detaches the controller that started it, so the holder
// runs on with none attached.
func (k *fakeKeeper) launch(ctx context.Context, launch *fleetv1.Launch) error {
	sess, err := k.local.Launch(ctx, holderhost.Spec{Session: launch.GetSession(), Dir: launch.GetLaunch().GetDir()})
	if err != nil {
		return err
	}
	return sess.Detach()
}

// end answers an end Work once the holder of session has ended. The holder holds its session lock while it runs, so the
// wait blocks on that lock and needs no timer. A holder whose lock file is missing, or whose end cannot be read once the
// lock is free, answers gone.
func (k *fakeKeeper) end(session string) *fleetv1.Result {
	dir := k.dirOf(session)
	lock, err := os.Open(filepath.Join(dir, holder.LockName))
	if err != nil {
		return goneResult()
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return result(err)
	}
	gone, err := holder.OpenGone(dir, 0)
	if err != nil {
		return goneResult()
	}
	exit, found := gone.Exit()
	return &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_End{End: exitAnswer(exit, found)}}
}

// attach dials the socket of the holder of session, which the host splices its connection onto. A holder that is not live
// is gone, and an attach with withdrawAttach set is answered as withdrawn.
func (k *fakeKeeper) attach(ctx context.Context, session string) (net.Conn, *fleetv1.Result, error) {
	if k.withdrawAttach {
		return nil, &fleetv1.Result{Detail: "the host's take ended", Code: "unavailable"}, nil
	}
	dir := k.dirOf(session)
	live, err := holder.Live(dir)
	if err != nil {
		return nil, nil, err
	}
	if !live {
		return nil, goneResult(), nil
	}
	sock, err := holder.SocketPath(dir)
	if err != nil {
		return nil, nil, err
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", sock)
	if err != nil {
		return nil, nil, err
	}
	k.mu.Lock()
	k.conns = append(k.conns, conn)
	k.mu.Unlock()
	return conn, &fleetv1.Result{Ok: true}, nil
}

// gone opens the gone holder of the Work's session at its offset, and streams its stdout over a pipe that closes at the end of
// the spool. The Result answers with the holder's exit record.
func (k *fakeKeeper) gone(work *fleetv1.Gone) (net.Conn, *fleetv1.Result, error) {
	gone, err := holder.OpenGone(k.dirOf(work.GetSession()), work.GetOffset())
	if err != nil {
		return nil, result(err), nil
	}
	client, server := net.Pipe()
	go func() {
		// A copy that fails means the reader closed the pipe early, which the reader's spool shows as short.
		stdout := gone.Stdout()
		_, _ = io.Copy(server, stdout)
		_ = stdout.Close()
		_ = server.Close()
	}()
	exit, found := gone.Exit()
	return client, &fleetv1.Result{Ok: true, Answer: &fleetv1.Result_Gone{Gone: exitAnswer(exit, found)}}, nil
}

// result returns the Result of a Work that answers with no value: ok when err is nil, and otherwise failed with err's text.
func result(err error) *fleetv1.Result {
	if err != nil {
		return &fleetv1.Result{Detail: err.Error(), Code: string(node.CodeFailed)}
	}
	return &fleetv1.Result{Ok: true}
}

// goneResult returns the failed Result of a session whose holder is gone: no holder holds its session lock.
func goneResult() *fleetv1.Result {
	return &fleetv1.Result{Detail: "no holder holds the session", Code: string(node.CodeGone)}
}

// exitAnswer returns the answer of an end or gone Work for a holder's exit record, and whether the holder wrote one.
func exitAnswer(exit holder.Exit, found bool) *fleetv1.ExitAnswer {
	if !found {
		return &fleetv1.ExitAnswer{}
	}
	return &fleetv1.ExitAnswer{Written: true, Exit: protoExit(exit)}
}

// protoExit returns the proto Exit that describes exit, the record of how a holder's child ended.
func protoExit(exit holder.Exit) *fleetv1.Exit {
	out := &fleetv1.Exit{
		Reason:      exit.Reason,
		Code:        int64(exit.Code),
		Signal:      exit.Signal,
		StdoutEnd:   exit.StdoutEnd,
		Stdout:      exit.Stdout,
		Stderr:      exit.Stderr,
		KeyLines:    exit.KeyLines,
		MemoryKills: int64(exit.MemoryKills),
		CostUnread:  exit.CostUnread,
	}
	if exit.Cost != nil {
		out.Cost = &fleetv1.GateCost{CpuUsec: exit.Cost.CPUUsec, PeakBytes: exit.Cost.PeakBytes}
	}
	return out
}

// fixture is a host of the tests: a fleethost.Host named hostName, whose Keeper carries out its Works on a real Local.
type fixture struct {
	host   *fleethost.Host
	keeper *fakeKeeper
	local  *holderhost.Local
}

// shortRoot makes a state directory under the system's temporary directory, and returns its path. The caller removes it. It
// is made here rather than by t.TempDir, since a holder's socket path must fit the socket address limit, which a TempDir path
// can exceed.
func shortRoot() (string, error) {
	root, err := os.MkdirTemp("", "fleethost")
	if err != nil {
		return "", fmt.Errorf("make state directory: %w", err)
	}
	return root, nil
}

// newFixture returns a fixture whose holders live in a state directory of their own, which the test removes when it ends.
// Its sessions run the fake claude under the sh on PATH.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	root, err := shortRoot()
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Errorf("remove %s: %v", root, err)
		}
	})
	claude := filepath.Join(root, "claude")
	exectest.WriteFile(t, claude, []byte(fakeClaudeScript), 0o700)
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	local := holderhost.NewLocal(holderhost.LocalConfig{
		Shell:    sh,
		Claude:   claude,
		Environ:  []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()},
		StateDir: root,
	})
	keeper := &fakeKeeper{local: local, holders: filepath.Join(root, "holders")}
	host := fleethost.New(fleethost.Config{Name: hostName, Keeper: keeper})
	return &fixture{host: host, keeper: keeper, local: local}
}

// clearOnEnd clears the holder of session id when the test ends, so no holder outlives the test.
func clearOnEnd(t *testing.T, f *fixture, id string) {
	t.Helper()
	t.Cleanup(func() {
		if err := f.local.Clear(context.Background(), id); err != nil {
			t.Errorf("clear session %s: %v", id, err)
		}
	})
}

// startHolder launches session id on the fixture's Local, waits for the first line its fake claude writes, and detaches the
// controller that launched it, so the holder runs on with none attached. The holder is cleared when the test ends.
func startHolder(t *testing.T, f *fixture, id string) session.Line {
	t.Helper()
	sess, err := f.local.Launch(t.Context(), holderhost.Spec{Session: id, Dir: t.TempDir()})
	if err != nil {
		t.Fatalf("launch %s: %v", id, err)
	}
	clearOnEnd(t, f, id)
	first, ok := <-sess.Lines()
	if !ok {
		t.Fatalf("session %s ended before its first line", id)
	}
	if err = sess.Detach(); err != nil {
		t.Fatalf("detach %s: %v", id, err)
	}
	return first
}

// TestHoldersLaunchAndReattach checks that Launch starts a session's holder in the launch's directory and returns the session
// over a link to it, and that Reattach takes the holder over at an offset and replays the stdout the session did not read.
func TestHoldersLaunchAndReattach(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	const id = "launched"
	dir := t.TempDir()
	clearOnEnd(t, f, id)

	sess, err := f.host.Launch(t.Context(), holderhost.Spec{Session: id, Dir: dir})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	first, ok := <-sess.Lines()
	if !ok {
		t.Fatal("session ended before its first line")
	}
	if kinds := f.keeper.kinds(); len(kinds) == 0 || kinds[0] != "*fleetv1.Work_Launch" {
		t.Fatalf("the first Work of Launch is %q, want a launch", kinds)
	}
	if _, err = os.Stat(filepath.Join(dir, "args")); err != nil {
		t.Fatalf("claude did not run in the launch's directory: %v", err)
	}
	if err = sess.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}

	process, _, err := f.host.Reattach(t.Context(), id, first.End, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach at offset %d: %v", first.End, err)
	}
	want := `{"type":"fake","n":2}` + "\n"
	got := make([]byte, len(want))
	if _, err = io.ReadFull(process.Stdout(), got); err != nil {
		t.Fatalf("read stdout from offset %d: %v", first.End, err)
	}
	if string(got) != want {
		t.Fatalf("stdout from offset %d = %q, want %q", first.End, got, want)
	}
	if err = process.Detach(); err != nil {
		t.Fatalf("Detach the reattached process: %v", err)
	}
}

// TestHoldersStopKillClearOrphan checks that Stop ends a holder and keeps its directory, that Kill ends a holder, that Clear
// removes a holder's directory, and that StopOrphan stops the child of a holder. Each is sent as its own Work.
func TestHoldersStopKillClearOrphan(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, id := range []string{"stopped", "killed", "cleared", "orphaned"} {
		startHolder(t, f, id)
	}
	ctx := t.Context()

	if err := f.host.Stop(ctx, "stopped"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := f.host.Kill(ctx, "killed"); err != nil {
		t.Fatalf("Kill: %v", err)
	}
	if err := f.host.Clear(ctx, "cleared"); err != nil {
		t.Fatalf("Clear: %v", err)
	}
	if err := f.host.StopOrphan(ctx, "orphaned"); err != nil {
		t.Fatalf("StopOrphan: %v", err)
	}

	wantKinds := []string{"*fleetv1.Work_Stop", "*fleetv1.Work_Kill", "*fleetv1.Work_Clear", "*fleetv1.Work_StopOrphan"}
	if got := f.keeper.kinds(); !slices.Equal(got, wantKinds) {
		t.Fatalf("Works = %q, want %q", got, wantKinds)
	}
	for _, id := range []string{"stopped", "killed"} {
		if live, err := holder.Live(f.keeper.dirOf(id)); err != nil || live {
			t.Fatalf("holder %s live = %t, %v; want it ended", id, live, err)
		}
	}
	pids, err := holder.ReadPids(f.keeper.dirOf("orphaned"))
	if err != nil {
		t.Fatalf("read the pids of the orphaned holder: %v", err)
	}
	if running, err := holder.Running(pids.Child, pids.ChildStart); err != nil || running {
		t.Fatalf("the orphaned child running = %t, %v; want StopOrphan to have stopped it", running, err)
	}

	sessions, err := f.host.Sessions(ctx)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if want := []string{"killed", "orphaned", "stopped"}; !slices.Equal(sessions, want) {
		t.Fatalf("Sessions = %q, want %q: Stop and Kill keep their directories, and Clear removes one", sessions, want)
	}
	_, _, err = f.host.Reattach(ctx, "cleared", 0, holder.WireVersion)
	if !errors.Is(err, holder.ErrGone) {
		t.Fatalf("Reattach of a cleared session = %v, want holder.ErrGone", err)
	}
}

// TestHoldersOpenGone checks that OpenGone reads a gone holder's stdout from an offset, and its exit record, as the Local
// reads them from the holder's directory.
func TestHoldersOpenGone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	first := startHolder(t, f, "gone")
	if err := f.local.Stop(t.Context(), "gone"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	for _, from := range []int64{0, first.End} {
		got, err := f.host.OpenGone(t.Context(), "gone", from)
		if err != nil {
			t.Fatalf("OpenGone from %d: %v", from, err)
		}
		want, err := f.local.OpenGone(t.Context(), "gone", from)
		if err != nil {
			t.Fatalf("Local OpenGone from %d: %v", from, err)
		}
		gotStdout, err := io.ReadAll(got.Stdout())
		if err != nil {
			t.Fatalf("read the stdout from %d: %v", from, err)
		}
		wantStdout, err := io.ReadAll(want.Stdout())
		if err != nil {
			t.Fatalf("read the Local's stdout from %d: %v", from, err)
		}
		if string(gotStdout) != string(wantStdout) {
			t.Fatalf("stdout from %d = %q, want %q", from, gotStdout, wantStdout)
		}
		gotExit, gotFound := got.Exit()
		wantExit, wantFound := want.Exit()
		if !wantFound {
			t.Fatal("the stopped holder wrote no exit record")
		}
		if gotFound != wantFound || !reflect.DeepEqual(gotExit, wantExit) {
			t.Fatalf("exit record = %+v, %t; want %+v, %t", gotExit, gotFound, wantExit, wantFound)
		}
	}
}

// TestHoldersEndWithoutExitRecord checks that a holder killed before it wrote an exit record ends its linked process with a
// holder.NoExitRecordError that names the host, and that the host did not leave, since the end was answered.
func TestHoldersEndWithoutExitRecord(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	startHolder(t, f, "killed")
	process, _, err := f.host.Reattach(t.Context(), "killed", 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	if err = f.local.Kill(t.Context(), "killed"); err != nil {
		t.Fatalf("Kill: %v", err)
	}

	err = process.Wait()
	var noExit *holder.NoExitRecordError
	if !errors.As(err, &noExit) {
		t.Fatalf("Wait = %v, want a holder.NoExitRecordError", err)
	}
	if noExit.Host != hostName || noExit.HostGone {
		t.Fatalf(
			"NoExitRecordError{Host: %q, HostGone: %t}, want host %s and HostGone false",
			noExit.Host,
			noExit.HostGone,
			hostName,
		)
	}
	if !errors.Is(err, holder.ErrNoExitRecord) {
		t.Fatalf("Wait = %v, want it to match holder.ErrNoExitRecord", err)
	}
	if err = process.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
}

// TestHoldersHostLeft checks that an attach the host's take ended before it answered matches holderhost.ErrUnreachable, and
// that a host that leaves before the holder's end is answered ends the linked process with a holder.NoExitRecordError that
// names the host and reports that the host left.
func TestHoldersHostLeft(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	startHolder(t, f, "left")

	f.keeper.withdrawAttach = true
	_, _, err := f.host.Reattach(t.Context(), "left", 0, holder.WireVersion)
	if !errors.Is(err, holderhost.ErrUnreachable) {
		t.Fatalf("Reattach of a withdrawn attach = %v, want holderhost.ErrUnreachable", err)
	}

	f.keeper.withdrawAttach = false
	f.keeper.withdrawEnd = true
	process, _, err := f.host.Reattach(t.Context(), "left", 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	// The holder runs on, so its end is not what ends the process: the host's connections drop with its take.
	if err = f.keeper.dropConns(); err != nil {
		t.Fatalf("drop the host's connections: %v", err)
	}

	err = process.Wait()
	var noExit *holder.NoExitRecordError
	if !errors.As(err, &noExit) {
		t.Fatalf("Wait = %v, want a holder.NoExitRecordError", err)
	}
	if noExit.Host != hostName || !noExit.HostGone {
		t.Fatalf(
			"NoExitRecordError{Host: %q, HostGone: %t}, want host %s and HostGone true",
			noExit.Host,
			noExit.HostGone,
			hostName,
		)
	}
}
