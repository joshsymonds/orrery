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
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/exectest"
	"github.com/joshsymonds/orrery/internal/fleethost"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/node"
)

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
// starts, reads and ends are real holders, and it answers each Work with the Result that a host gives it. Each follow runs on
// a node.Agent over local, so its pushes are the holder's stdout, as a host's node pushes them.
type fakeKeeper struct {
	local *holderhost.Local
	// agent is the node that carries out the follows of the host over local.
	agent *node.Agent
	// holders is the directory that holds each session's holder directory.
	holders string
	// reply, when set, answers each CallHost in place of the holder Works. The pane tests set it.
	reply func(*fleetv1.Work) (*fleetv1.Result, error)
	// reach, heard and heartbeat are what Reach, Heard and Heartbeat answer.
	reach     bool
	heard     time.Time
	heartbeat *fleetv1.Heartbeat
	// mu guards asked, follows, followSeq and followed. cond wakes each awaitFollows that waits on a follow queued.
	mu   sync.Mutex
	cond *sync.Cond
	// asked holds each Work the Keeper was asked to carry out, in order.
	asked []*fleetv1.Work
	// follows holds each follow by its id, and followed counts the follows queued.
	follows   map[string]*fakeFollow
	followSeq int
	followed  int
}

// fakeFollow is one follow of the fake host. Its pushes go to the feed registered for it, and its Result settles it.
type fakeFollow struct {
	id, session string
	// cancel ends the run of the follow on the node.
	cancel context.CancelFunc
	// mu guards every field below, and cond wakes each Read of the feed that waits.
	mu   sync.Mutex
	cond *sync.Cond
	// feed is the registered feed, nil when none is. result is the Result that settled the follow, nil until it settles, and done
	// closes with it.
	feed   *fakeFeed
	result *fleetv1.Result
	done   chan struct{}
}

// fakeFeed is one registration of a fake follow: the pushes it has not been read, and the offset of the next push it takes.
type fakeFeed struct {
	follow  *fakeFollow
	next    int64
	pending []byte
	closed  bool
}

var _ fleethost.Keeper = (*fakeKeeper)(nil)

// record notes that the Keeper was asked to carry out work.
func (k *fakeKeeper) record(work *fleetv1.Work) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked = append(k.asked, work)
}

// awaitFollows waits until the Keeper has queued at least n follows.
func (k *fakeKeeper) awaitFollows(n int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for k.followed < n {
		k.cond.Wait()
	}
}

// cancelFollows withdraws each unsettled follow of session: each settles with a CANCELED Result, as a withdrawn follow does, and
// its run on the node is ended.
func (k *fakeKeeper) cancelFollows(session string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, f := range k.follows {
		if f.session == session && !f.settled() {
			f.finish(&fleetv1.Result{
				Id: f.id, ResultCode: fleetv1.ResultCode_RESULT_CODE_CANCELED, Detail: "the follow was withdrawn",
			})
			f.cancel()
		}
	}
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
	case *fleetv1.Work_Write, *fleetv1.Work_Cursor:
		return k.agent.Answer(ctx, work), nil
	}
	return nil, fmt.Errorf("fake keeper: no host answers a work of kind %T", work.GetKind())
}

// Link carries out each link Work: a gone Work streams the spool of the gone holder over a pipe. It answers with the Result
// that a host gives.
func (k *fakeKeeper) Link(_ context.Context, _ string, work *fleetv1.Work) (net.Conn, *fleetv1.Result, error) {
	k.record(work)
	if kind, ok := work.GetKind().(*fleetv1.Work_Gone); ok {
		return k.gone(kind.Gone)
	}
	return nil, nil, fmt.Errorf("fake keeper: no host links a work of kind %T", work.GetKind())
}

// Ready answers the reach field as the host's readiness, with a channel that never closes.
func (k *fakeKeeper) Ready(string) (bool, <-chan struct{}) {
	return k.reach, make(chan struct{})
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

// Health has no health message to return, since the fake host sends none.
func (k *fakeKeeper) Health(context.Context, string) (*fleetv1.Health, time.Time, error) {
	return &fleetv1.Health{}, time.Time{}, nil
}

// Follow queues the follow work of the fake host, or finds the unsettled follow of its session, and starts the follow's run on the
// node. It returns the follow's id.
func (k *fakeKeeper) Follow(ctx context.Context, _ string, work *fleetv1.Work) (string, error) {
	k.record(work)
	session := work.GetFollow().GetSession()
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, f := range k.follows {
		if f.session == session && !f.settled() {
			return f.id, nil
		}
	}
	k.followSeq++
	followCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	f := &fakeFollow{id: strconv.Itoa(k.followSeq), session: session, cancel: cancel, done: make(chan struct{})}
	f.cond = sync.NewCond(&f.mu)
	k.follows[f.id] = f
	k.followed++
	k.cond.Broadcast()
	work.Id = f.id
	go func() {
		f.finish(k.agent.Follow(followCtx, work, f.push))
	}()
	return f.id, nil
}

// Feed registers the reader of the pushes of follow id from offset from. A follow the node has settled is read at once with the
// Result that settled it, as a Keeper's feed of a settled follow is.
func (k *fakeKeeper) Feed(_ string, id string, from int64) fleethost.FollowFeed {
	k.mu.Lock()
	f := k.follows[id]
	k.mu.Unlock()
	if f == nil {
		return refusedFeed{}
	}
	return f.register(from)
}

// Cursor stores the cursor of follow on the node, which acks the holder.
func (k *fakeKeeper) Cursor(ctx context.Context, _, follow string, consumed, replayFrom int64) error {
	res := k.agent.Answer(ctx, &fleetv1.Work{Kind: &fleetv1.Work_Cursor{Cursor: &fleetv1.Cursor{
		Follow: follow, Consumed: consumed, ReplayFrom: replayFrom,
	}}})
	if !res.GetOk() {
		return fmt.Errorf("fake keeper: cursor of follow %s: %s", follow, res.GetDetail())
	}
	return nil
}

// settled reports whether the follow has settled. The caller holds the Keeper's mu.
func (f *fakeFollow) settled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.result != nil
}

// finish settles the follow with res, and ends the feed that reads it. A follow settles once: a Result that comes after the
// first is dropped.
func (f *fakeFollow) finish(res *fleetv1.Result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-f.done:
		return
	default:
	}
	f.result = res
	f.feed = nil
	close(f.done)
	f.cond.Broadcast()
}

// register returns a feed of f from offset from. A follow that has settled has no feed to register, and its feed reads nothing.
func (f *fakeFollow) register(from int64) *fakeFeed {
	f.mu.Lock()
	defer f.mu.Unlock()
	feed := &fakeFeed{follow: f, next: from}
	if f.result == nil {
		if prev := f.feed; prev != nil {
			prev.closed = true
		}
		f.feed = feed
	}
	f.cond.Broadcast()
	return feed
}

// push takes one push of the node's stdout. A push with no feed registered is held, and a push past the feed's next offset is
// answered with that offset, so the node pushes from it again.
func (f *fakeFollow) push(_ context.Context, out *fleetv1.Output) (*fleetv1.ReportResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	feed := f.feed
	if feed == nil {
		return &fleetv1.ReportResponse{Hold: true}, nil
	}
	offset, data := out.GetOffset(), out.GetData()
	if offset > feed.next {
		return &fleetv1.ReportResponse{Need: feed.next}, nil
	}
	end := offset + int64(len(data))
	if end > feed.next {
		feed.pending = append(feed.pending, data[feed.next-offset:]...)
		feed.next = end
		f.cond.Broadcast()
	}
	return &fleetv1.ReportResponse{}, nil
}

// Read gives the pushed bytes once each, in offset order, and waits while there are none and the follow has not settled.
func (r *fakeFeed) Read(p []byte) (int, error) {
	f := r.follow
	f.mu.Lock()
	defer f.mu.Unlock()
	for !r.closed && len(r.pending) == 0 && f.result == nil {
		f.cond.Wait()
	}
	if r.closed || len(r.pending) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.pending)
	r.pending = r.pending[n:]
	return n, nil
}

// Done returns a channel that closes once the follow settles.
func (r *fakeFeed) Done() <-chan struct{} {
	return r.follow.done
}

// Result returns the Result that settled the follow, nil until it settles.
func (r *fakeFeed) Result() *fleetv1.Result {
	r.follow.mu.Lock()
	defer r.follow.mu.Unlock()
	return r.follow.result
}

// Close ends the registration of the feed.
func (r *fakeFeed) Close() error {
	f := r.follow
	f.mu.Lock()
	defer f.mu.Unlock()
	r.closed = true
	if f.feed == r {
		f.feed = nil
	}
	f.cond.Broadcast()
	return nil
}

// refusedFeed is the FollowFeed of a fake Keeper that runs no follow. Its Read fails, and its Result is a failed Result
// that says so.
type refusedFeed struct{}

// Read fails, since no follow pushes anything.
func (refusedFeed) Read([]byte) (int, error) {
	return 0, errors.New("fake keeper: no follow")
}

// Done returns a closed channel, since no follow runs to settle.
func (refusedFeed) Done() <-chan struct{} {
	done := make(chan struct{})
	close(done)
	return done
}

// Result returns the failed Result that says the fake keeper runs no follow.
func (refusedFeed) Result() *fleetv1.Result {
	return &fleetv1.Result{Detail: "fake keeper: no follow"}
}

// Close ends no registration, since none was made.
func (refusedFeed) Close() error {
	return nil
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
		return &fleetv1.Result{Detail: err.Error(), ResultCode: fleetv1.ResultCode_RESULT_CODE_FAILED}
	}
	return &fleetv1.Result{Ok: true}
}

// exitAnswer returns the answer of an end or gone Work for a holder's exit record, and whether the holder wrote one.
func exitAnswer(exit holder.Exit, found bool) *fleetv1.ExitAnswer {
	if !found {
		return &fleetv1.ExitAnswer{}
	}
	return &fleetv1.ExitAnswer{Written: true, Exit: protoExit(exit)}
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
	agent, err := node.NewAgent(node.AgentConfig{
		Holders: local, StateDir: root, Roots: []string{root}, Local: hostexec.NewLocal(),
	})
	if err != nil {
		t.Fatalf("new agent: %v", err)
	}
	keeper := &fakeKeeper{
		local: local, agent: agent, holders: filepath.Join(root, "holders"), follows: map[string]*fakeFollow{},
	}
	keeper.cond = sync.NewCond(&keeper.mu)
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
	process, _, err := f.host.Reattach(ctx, "cleared", 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach of a cleared session: %v", err)
	}
	if err = process.Wait(); !errors.Is(err, holder.ErrGone) {
		t.Fatalf("Wait of a cleared session = %v, want holder.ErrGone", err)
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

// TestHoldersEndDroppedIsAskedAgain checks that a follow the host cancels is queued again, and that the holder's end is then
// reported: a host whose follow is cancelled has not left while the holder ends, so the process ends with a
// holder.NoExitRecordError that names the host and does not say the host left.
func TestHoldersEndDroppedIsAskedAgain(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	startHolder(t, f, "left")
	process, _, err := f.host.Reattach(t.Context(), "left", 0, holder.WireVersion)
	if err != nil {
		t.Fatalf("Reattach: %v", err)
	}
	f.keeper.awaitFollows(1)
	// The host cancels the follow, as a host whose connections drop does, and the holder is then killed with no exit record.
	f.keeper.cancelFollows("left")
	f.keeper.awaitFollows(2)
	if err = f.local.Kill(t.Context(), "left"); err != nil {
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
	if err = process.Detach(); err != nil {
		t.Fatalf("Detach: %v", err)
	}
	follows := 0
	for _, work := range f.keeper.works() {
		if _, isFollow := work.GetKind().(*fleetv1.Work_Follow); isFollow {
			follows++
		}
	}
	// The kill may cut the follow queued again before it settles, which queues it once more, so the count is at least two.
	if follows < 2 {
		t.Fatalf("the follow was queued %d times, want at least 2: the cancelled one, and the one queued again",
			follows)
	}
}
