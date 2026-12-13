package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

func TestFleetR7_Supervision(t *testing.T) {
	t.Run("disconnect-restart-and-lost-acks", supervisionReturn)
	t.Run("matching-stop-and-reap", supervisionStop)
	t.Run("provision-failure", supervisionFailure)
	t.Run("staging-reconnect-and-cancel", supervisionStaging)
	t.Run("authentication-and-upload-integrity", supervisionRefusal)
}

type supervisionClock struct{ clock.Clock }

func (supervisionClock) Now() time.Time { return time.Unix(1700000000, 0) }

type supervisionRig struct {
	ownershipFiles
	cfg                       WorkerConfig
	supervisor                *Destination
	manifest                  *wire.Manifest
	fence                     *wire.Fence
	locks                     map[string]*os.File
	events                    chan any
	abort                     chan struct{}
	served                    sync.WaitGroup
	done                      <-chan struct{}
	reap                      sync.Once
	exit                      error
	pauses                    map[Boundary]chan struct{}
	mu                        sync.Mutex
	launches, stops           int
	command                   *exec.Cmd
	input                     io.WriteCloser
	obs                       Observation
	failTools, loseWait, deny bool
}

func newSupervision(t *testing.T) *supervisionRig {
	t.Helper()
	root := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "shared-cache"), []byte("unrelated"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &supervisionRig{
		ownershipFiles: ownershipFiles{root},
		fence:          protocolFence(),
		locks:          make(map[string]*os.File),
		events:         make(chan any, 64),
		pauses:         make(map[Boundary]chan struct{}),
		abort:          make(chan struct{}),
	}
	id, err := r.Identify(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	r.manifest = &wire.Manifest{
		Pins:                &fleetv1.FleetPins{Runner: id.Runner},
		Argv:                []string{"example-job"},
		InstalledTreeSha256: supervisionDigest("tree"),
		Tool:                &wire.Tool{ClosureSha256: supervisionDigest("tools")},
		Code: []*wire.File{
			{Path: "example", Content: &wire.Blob{Sha256: supervisionDigest("source"), SizeBytes: 6}},
		},
	}
	r.fence.ManifestSha256, err = ManifestSHA256(r.manifest)
	if err != nil {
		t.Fatal(err)
	}
	r.cfg = WorkerConfig{
		PrivateRoot: root,
		Hooks:       Hooks{Clock: supervisionClock{}, Barrier: r.barrier},
		State:       r,
		Authority:   r,
		Runtime:     r,
		Installer:   r,
		Tools:       r,
		Egress:      r,
	}
	r.supervisor = NewSupervisor(r.cfg)
	t.Cleanup(func() { r.teardown(t) })
	return r
}

func (r *supervisionRig) teardown(t *testing.T) {
	t.Helper()
	close(r.abort)
	r.served.Wait()
	a := r.supervisor.attempt(ownerKey(r.fence))
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	done := a.done
	a.mu.Unlock()
	r.mu.Lock()
	cmd := r.command
	r.mu.Unlock()
	if cmd != nil {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Error(err)
		}
		if _, err := r.reapChild(cmd); err != nil {
			t.Error(err)
		}
	}
	if done != nil {
		<-done
	}
	r.detach(t)
	o, _, err := r.Load(context.Background(), ownerKey(r.fence))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Error(err)
	}
	if o.BusyID != "" && o.Cleanup == nil {
		if releaseErr := a.Busy.Release(context.Background(), r.fence, o.BusyID); releaseErr != nil {
			t.Error(releaseErr)
		}
	}
}

func supervisionDigest(data string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(data))) }
func (r *supervisionRig) Identify(context.Context) (WorkerIdentity, error) {
	now := supervisionClock{}.Now()
	component := &fleetv1.FleetComponent{Version: "example", Sha256: supervisionDigest("example")}
	return WorkerIdentity{
		Helper: component,
		Runner: component,
		AsOf:   now,
		Observation: fleet.Observation{
			Machine:   r.fence.Machine,
			Freshness: fleet.Freshness{Authenticated: true, ObservedAt: now, ValidUntil: now.Add(time.Hour)},
		},
	}, nil
}
func (r *supervisionRig) Authorize(_ context.Context, frame *wire.Frame) (Policy, error) {
	if r.deny || frame.Fence.GrantId != r.fence.GrantId {
		return Policy{}, errWorkerAuthority
	}
	return Policy{}, nil
}
func (r *supervisionRig) Save(ctx context.Context, k Key, revision uint64, o Ownership) (uint64, error) {
	next, err := r.ownershipFiles.Save(ctx, k, revision, o)
	if err == nil {
		r.event(o.Status.Phase)
	} else {
		r.event(err)
	}
	return next, err
}

func (r *supervisionRig) event(value any) {
	select {
	case r.events <- value:
	case <-r.abort:
	}
}

func (r *supervisionRig) barrier(ctx context.Context, _ Key, b Boundary) error {
	if ch := r.pauses[b]; ch != nil {
		r.event(b)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.abort:
			return errResidue
		case <-ch:
		}
	}
	return nil
}

// Observe one ordered timeline. A driver that has already returned can still
// have queued saves, but can never supply another missing phase or barrier.
func (r *supervisionRig) watch(t *testing.T) {
	t.Helper()
	a := r.supervisor.attempt(ownerKey(r.fence))
	a.mu.Lock()
	defer a.mu.Unlock()
	r.done = a.done
	if r.done == nil {
		ended := make(chan struct{})
		close(ended)
		r.done = ended
	}
}

func (r *supervisionRig) await(t *testing.T, want any) {
	t.Helper()
	for {
		var event any
		select {
		case event = <-r.events:
		case <-r.done:
			select {
			case event = <-r.events:
			default:
				t.Fatalf("driver ended before %v; last durable phase=%s", want, r.load(t).Status.GetPhase())
			}
		}
		phase, saved := event.(wire.Phase)
		if saved {
			t.Logf("durable phase=%s", phase)
		}
		if event == want {
			return
		}
		if !saved || phase == wire.Phase_PHASE_UNKNOWN || phase == wire.Phase_PHASE_CLEANED ||
			phase == wire.Phase_PHASE_AWAITING_ACK {
			t.Fatalf("unexpected %v before %v", event, want)
		}
	}
}

func (r *supervisionRig) Install(ctx context.Context, ws Workspace, blobs Blobs) (Installed, error) {
	reader, err := blobs.Open(ctx, supervisionDigest("source"))
	if err != nil {
		return Installed{}, err
	}
	data, err := io.ReadAll(reader)
	if err = errors.Join(err, reader.Close()); err != nil || string(data) != "source" {
		return Installed{}, ErrFrame
	}
	path := filepath.Join(ws.Root, "attempt-cache")
	if mkdirErr := os.Mkdir(path, 0o700); mkdirErr != nil {
		return Installed{}, mkdirErr
	}
	return Installed{
		Workspace:  ws,
		Tree:       ws.Root,
		TreeSHA256: supervisionDigest("tree"),
	}, os.WriteFile(
		filepath.Join(path, "owned"),
		data,
		0o600,
	)
}
func (r *supervisionRig) Resolve(context.Context, Installed) (Environment, error) {
	if r.failTools {
		return Environment{}, ErrFrame
	}
	return Environment{ClosureSHA256: supervisionDigest("tools")}, nil
}
func (r *supervisionRig) Reserve(_ context.Context, f *wire.Fence) (Scope, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.obs = Observation{
		State: ScopeNotStarted,
		Empty: true,
		Scope: Scope{ID: "example-scope", Incarnation: "first", Fence: f},
	}
	return r.obs.Scope, nil
}

func (r *supervisionRig) Start(
	ctx context.Context,
	scope Scope,
	_ Installed,
	_ Environment,
	streams Streams,
) (err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.launches++
	saved, _, err := r.Load(ctx, ownerKey(scope.Fence))
	if err != nil || !sameScope(saved.Scope, scope) {
		return ErrFrame
	}
	rd, wr, err := os.Pipe()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, rd.Close()) }()
	cmd := exec.CommandContext(ctx, "bash", "-c", `printf 'guarded'; printf 1 >&3; read -r done; exit 75`)
	cmd.Env = []string{}
	cmd.Stdout = streams.Stdout
	cmd.ExtraFiles = []*os.File{wr}
	r.input, err = cmd.StdinPipe()
	if err != nil {
		return errors.Join(err, wr.Close())
	}
	if startErr := cmd.Start(); startErr != nil {
		return errors.Join(startErr, wr.Close())
	}
	r.command = cmd
	r.obs.State = ScopeLive
	r.obs.Empty = false
	if closeErr := wr.Close(); closeErr != nil {
		return closeErr
	}
	_, err = io.ReadFull(rd, make([]byte, 1))
	return err
}
func (r *supervisionRig) Inspect(context.Context, Scope) (Observation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.obs, nil
}
func (r *supervisionRig) Wait(context.Context, Scope) (Observation, error) {
	r.mu.Lock()
	if r.loseWait {
		r.loseWait = false
		r.mu.Unlock()
		return Observation{}, errResidue
	}
	cmd := r.command
	r.mu.Unlock()
	r.event("waiting for child")
	exit, err := r.reapChild(cmd)
	if err != nil {
		return Observation{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.obs.State = ScopeExited
	r.obs.Empty = true
	r.obs.Result = &fleetv1.FleetResult{
		Machine:    r.fence.Machine,
		AttemptId:  r.fence.AttemptId,
		LeaseId:    r.fence.LeaseId,
		ExitStatus: proto.Int32(int32(exit.ExitCode())),
		Outcome:    fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED,
	}
	r.obs.Readings = r.readings()
	return r.obs, nil
}
func (r *supervisionRig) reapChild(cmd *exec.Cmd) (*exec.ExitError, error) {
	r.reap.Do(func() { r.exit = cmd.Wait() })
	var exit *exec.ExitError
	if !errors.As(r.exit, &exit) {
		return nil, ErrFrame
	}
	return exit, nil
}
func (r *supervisionRig) Stop(_ context.Context, _ Scope) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.stops++
	return r.command.Process.Kill()
}
func (r *supervisionRig) readings() *fleetv1.FleetReadings {
	return &fleetv1.FleetReadings{Machine: r.fence.Machine, AttemptId: r.fence.AttemptId, CpuUsec: proto.Int64(0)}
}

type supervisionSpool struct {
	rig  *supervisionRig
	file *os.File
}

func (r *supervisionRig) Open(_ context.Context, _ Workspace, root string) (Spool, error) {
	file, err := os.OpenFile(filepath.Join(root, "guarded"), os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &supervisionSpool{r, file}, nil
}
func (s *supervisionSpool) Streams() Streams { return Streams{Stdout: s.file} }
func (s *supervisionSpool) Replay(ctx context.Context, cursor *wire.Cursor, obs Observer) error {
	data, err := os.ReadFile(s.file.Name())
	if err != nil || cursor.StdoutOffset > int64(len(data)) {
		return ErrFrame
	}
	if sendErr := obs.Progress(
		ctx,
		s.rig.fence,
		&wire.Progress{
			Channel:  wire.Channel_CHANNEL_STDOUT,
			Offset:   cursor.StdoutOffset,
			Redacted: data[cursor.StdoutOffset:],
		},
	); sendErr != nil {
		return sendErr
	}
	return obs.Pulse(ctx, s.rig.fence, s.rig.readings())
}
func (s *supervisionSpool) Finish(_ context.Context, installed Installed, obs Observation) (*wire.Receipt, error) {
	if data, err := os.ReadFile(s.file.Name()); err != nil || string(data) != "guarded" {
		return nil, ErrFrame
	}
	return &wire.Receipt{
		Result:              obs.Result,
		Readings:            obs.Readings,
		Stdout:              &wire.Blob{Sha256: supervisionDigest("guarded"), SizeBytes: 7},
		InstalledTreeSha256: installed.TreeSHA256,
		ClosureSha256:       supervisionDigest("tools"),
	}, nil
}
func (s *supervisionSpool) Collect(_ context.Context, c *wire.Collect, send func(*wire.Chunk) error) error {
	if c.Sha256 != supervisionDigest("guarded") || c.Offset > 7 {
		return ErrFrame
	}
	return send(&wire.Chunk{Sha256: c.Sha256, Offset: c.Offset, Data: []byte("guarded")[c.Offset:]})
}
func (s *supervisionSpool) Close() error { return s.file.Close() }

func (r *supervisionRig) send(t *testing.T, frame *wire.Frame) []*wire.Frame {
	t.Helper()
	frame.Version = ProtocolVersion
	if frame.Fence == nil {
		frame.Fence = r.fence
	}
	var replies []*wire.Frame
	err := r.supervisor.Handle(
		t.Context(),
		frame,
		func(f *wire.Frame) error { replies = append(replies, f); return nil },
	)
	if err != nil {
		t.Fatal(err)
	}
	return replies
}
func (r *supervisionRig) drop(t *testing.T, frame *wire.Frame) {
	t.Helper()
	frame.Version = ProtocolVersion
	frame.Fence = r.fence
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := r.supervisor.Handle(ctx, frame, func(f *wire.Frame) error {
		if f.GetRefused() != nil {
			t.Fatal(f.GetRefused())
		}
		cancel()
		return io.ErrClosedPipe
	}); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("lost response: %v", err)
	}
	if frame.GetLaunch() != nil {
		r.watch(t)
	}
}
func (r *supervisionRig) load(t *testing.T) Ownership {
	t.Helper()
	o, _, err := r.Load(t.Context(), ownerKey(r.fence))
	if err != nil {
		t.Fatal(err)
	}
	return o
}
func (r *supervisionRig) auditBusy(t *testing.T) string {
	t.Helper()
	o := r.load(t)
	path, err := (&gateBusy{root: r.root}).path(r.fence, o.BusyID)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{path, filepath.Dir(o.Root)} {
		file, openErr := os.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
		if openErr != nil {
			t.Fatal(openErr)
		}
		t.Cleanup(func() {
			if closeErr := file.Close(); closeErr != nil {
				t.Error(closeErr)
			}
		})
		if first := r.locks[name]; first != nil {
			original, firstErr := first.Stat()
			current, statErr := file.Stat()
			if firstErr != nil || statErr != nil || !os.SameFile(original, current) {
				t.Fatal("replaced busy or owner lock")
			}
		} else {
			r.locks[name] = file
		}
		lockErr := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if !errors.Is(lockErr, unix.EWOULDBLOCK) {
			t.Fatalf("missing busy or owner lock at %v", o.Status.Phase)
		}
	}
	targets, err := filepath.Glob("/proc/[0-9]*/fd/0")
	if err != nil {
		t.Fatal(err)
	}
	for _, fd := range targets {
		target, readErr := os.Readlink(fd)
		if readErr != nil || target != path {
			continue
		}
		proc := filepath.Dir(filepath.Dir(fd))
		data, cmdErr := os.ReadFile(filepath.Join(proc, "cmdline"))
		if cmdErr != nil {
			t.Fatal(cmdErr)
		}
		if !bytes.Contains(data, []byte("\x00orrery-gate-run\x00")) {
			t.Fatal("wrong marker argv")
		}
		t.Logf("busy-marker=orrery-gate-run phase=%s owner-lock=held", o.Status.Phase)
		return filepath.Base(proc)
	}
	t.Fatal("missing gate marker")
	return ""
}
func (r *supervisionRig) detach(t *testing.T) {
	t.Helper()
	a := r.supervisor.attempt(ownerKey(r.fence))
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.spool != nil {
		if err := a.spool.Close(); err != nil {
			t.Error(err)
		}
		a.spool = nil
	}
	if a.lock != nil {
		if err := a.lock.Close(); err != nil {
			t.Error(err)
		}
		a.lock = nil
	}
}
func (r *supervisionRig) restart(t *testing.T) {
	t.Helper()
	r.detach(t)
	r.supervisor = NewSupervisor(r.cfg)
	if err := r.supervisor.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	r.watch(t)
}
func (r *supervisionRig) auditClean(t *testing.T, launches int) {
	t.Helper()
	o := r.load(t)
	proof := o.Cleanup
	if proof.GetCleanupId() != o.Owner || !proof.ScopeEmpty || !proof.SpoolRemoved || !proof.WorkspaceRemoved ||
		!proof.BusyReleased ||
		!proof.Completed.AsTime().Equal(supervisionClock{}.Now()) {
		t.Fatal("missing durable cleanup proof")
	}
	entries, err := os.ReadDir(r.root)
	if err != nil || len(entries) != 2 {
		t.Fatalf("transient residue: %v %v", entries, err)
	}
	if data, readErr := os.ReadFile(
		filepath.Join(r.root, "shared-cache"),
	); readErr != nil ||
		string(data) != "unrelated" {
		t.Fatal("unrelated data lost")
	}
	if _, err = os.Stat(filepath.Dir(o.Root)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("owned directory remains")
	}
	// Unlinking a lock file alone does not prove that the marker or owner
	// stopped holding it. Probe the original open inodes after disposal.
	for _, lock := range r.locks {
		if lockErr := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); lockErr != nil {
			t.Fatalf("lock still held after cleanup: %v", lockErr)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.launches != launches || launches != 0 && (r.command.ProcessState == nil || r.obs.State != ScopeExited) {
		t.Fatalf("launch/reap mismatch: %d", r.launches)
	}
	t.Logf(
		"cleanup-receipt=%s persisted; launch-count=%d stop-count=%d scope-empty=true workspace/spool/cache/lock removed busy released unrelated sentinel intact",
		proof.CleanupId[:10],
		r.launches,
		r.stops,
	)
}
func (r *supervisionRig) prepare() *wire.Frame {
	return &wire.Frame{Version: ProtocolVersion, Fence: r.fence, Operation: &wire.Frame_Prepare{Prepare: r.manifest}}
}
func supervisionLaunch() *wire.Frame {
	return &wire.Frame{Operation: &wire.Frame_Launch{Launch: &wire.Launch{}}}
}
func supervisionInspect() *wire.Frame {
	return &wire.Frame{Operation: &wire.Frame_Inspect{Inspect: &wire.Inspect{}}}
}
func supervisionCleanup() *wire.Frame {
	return &wire.Frame{Operation: &wire.Frame_Cleanup{Cleanup: &wire.Cleanup{}}}
}
func supervisionCancel() *wire.Frame {
	return &wire.Frame{Operation: &wire.Frame_Cancel{Cancel: &wire.Cancel{}}}
}
func supervisionUpload(data string, offset int64) *wire.Frame {
	return &wire.Frame{
		Operation: &wire.Frame_Upload{
			Upload: &wire.Chunk{Offset: offset, Sha256: supervisionDigest("source"), Data: []byte(data)},
		},
	}
}
func (r *supervisionRig) stage(t *testing.T) {
	t.Helper()
	r.drop(t, r.prepare())
	if r.send(t, r.prepare())[0].GetStatus().GetPhase() != wire.Phase_PHASE_STAGING {
		t.Fatal("duplicate prepare did not reattach")
	}
	for _, chunk := range []*wire.Frame{supervisionUpload("sou", 0), supervisionUpload("sou", 0), supervisionUpload("rce", 3)} {
		if len(r.send(t, chunk)) != 0 {
			t.Fatal("upload refused")
		}
	}
}

func supervisionReturn(t *testing.T) {
	r := newSupervision(t)
	r.loseWait = true
	for _, b := range []Boundary{BeforeStage, BeforeProvision, BeforeLaunch, BeforeCollect} {
		r.pauses[b] = make(chan struct{})
	}
	var src, dst bytes.Buffer
	hello := &wire.Frame{
		Version:   ProtocolVersion,
		Operation: &wire.Frame_Hello{Hello: &wire.Hello{Challenge: []byte("example-nonce")}},
	}
	for _, f := range []*wire.Frame{hello, r.prepare()} {
		if err := WriteFrame(&src, f); err != nil {
			t.Fatal(err)
		}
	}
	r.served.Go(func() {
		if err := NewStdio(r, r.supervisor).Serve(t.Context(), &src, &dst); err != nil {
			r.event(err)
			return
		}
		r.event("session ended")
	})
	r.await(t, BeforeStage)
	marker := r.auditBusy(t)
	close(r.pauses[BeforeStage])
	r.await(t, "session ended")
	ready, err := ReadFrame(&dst)
	if err != nil || !bytes.Equal(ready.GetReady().Challenge, hello.GetHello().Challenge) {
		t.Fatal("bad challenge response")
	}
	staged, err := ReadFrame(&dst)
	if err != nil || staged.GetStatus().GetPhase() != wire.Phase_PHASE_STAGING {
		t.Fatal("no staging response")
	}
	if err = NewSupervisor(r.cfg).Recover(t.Context()); err == nil {
		t.Fatal("second owner took lock")
	}
	r.stage(t)
	r.drop(t, supervisionLaunch())
	for _, b := range []Boundary{BeforeProvision, BeforeLaunch} {
		r.await(t, b)
		if r.auditBusy(t) != marker {
			t.Fatal("marker interruption")
		}
		if r.send(t, supervisionLaunch())[0].GetStatus().GetPhase() != wire.Phase_PHASE_PROVISIONING {
			t.Fatal("duplicate launch")
		}
		close(r.pauses[b])
	}
	r.await(t, wire.Phase_PHASE_UNKNOWN)
	resume := &wire.Frame{Operation: &wire.Frame_Resume{Resume: &wire.Cursor{StdoutOffset: 3}}}
	if denied := r.send(
		t,
		resume,
	); len(denied) != 1 || denied[0].GetRefused().GetReason() != wire.Reason_REASON_UNRESOLVED ||
		r.auditBusy(t) != marker {
		t.Fatal("unknown observation allowed streaming or lost protection")
	}
	t.Log("UNKNOWN refused streaming after lost Wait")
	r.restart(t)
	r.await(t, wire.Phase_PHASE_RUNNING)
	r.await(t, "waiting for child")
	if r.auditBusy(t) != marker {
		t.Fatal("restart replaced busy marker")
	}
	replies := r.send(t, resume)
	if len(replies) != 3 || string(replies[0].GetProgress().Redacted) != "rded" ||
		replies[0].GetProgress().Offset != 3 ||
		!proto.Equal(
			replies[1].GetPulse(),
			r.readings(),
		) || replies[2].GetStatus().GetPhase() != wire.Phase_PHASE_RUNNING || r.launches != 1 {
		t.Fatal("live progress/measurement resume failed")
	}
	t.Log("verified live reattachment: launch-count=1 stdout-offset=3 measurements resumed")
	if _, writeErr := io.WriteString(r.input, "done\n"); writeErr != nil {
		t.Fatal(writeErr)
	}
	r.await(t, BeforeCollect)
	if r.auditBusy(t) != marker {
		t.Fatal("marker lost during collection")
	}
	close(r.pauses[BeforeCollect])
	r.await(t, wire.Phase_PHASE_AWAITING_ACK)
	r.restart(t)
	replies = r.send(t, supervisionInspect())
	receipt := replies[1].GetReceipt()
	digest, err := ReceiptSHA256(r.fence, receipt)
	if err != nil || receipt.Result.GetExitStatus() != 75 || replies[0].GetStatus().ReceiptSha256 != digest ||
		r.auditBusy(t) != marker {
		t.Fatal("lost uncollected return")
	}
	if r.send(t, supervisionCleanup())[0].GetRefused() == nil {
		t.Fatal("disposed pending return")
	}
	collect := &wire.Frame{
		Operation: &wire.Frame_Collect{
			Collect: &wire.Collect{ReceiptSha256: digest, Sha256: receipt.Stdout.Sha256, Offset: 2},
		},
	}
	if string(r.send(t, collect)[0].GetDownload().Data) != "arded" {
		t.Fatal("bad collection offset")
	}
	ack := &wire.Frame{
		Operation: &wire.Frame_Acknowledge{
			Acknowledge: &wire.CollectionAck{
				ReceiptSha256: digest,
				Disposition:   &wire.CollectionAck_CommittedResultId{CommittedResultId: "example-result"},
			},
		},
	}
	r.drop(t, ack)
	if !proto.Equal(r.send(t, ack)[0].GetCollected(), ack.GetAcknowledge()) {
		t.Fatal("lost durable collection")
	}
	if r.auditBusy(t) != marker {
		t.Fatal("busy released before cleanup")
	}
	r.drop(t, supervisionCleanup())
	r.restart(t)
	if proof := r.send(t, supervisionCleanup())[0].GetCleaned(); !proto.Equal(proof, r.load(t).Cleanup) ||
		!proto.Equal(proof.Collection, ack.GetAcknowledge()) {
		t.Fatal("cleanup reply changed")
	}
	if r.send(t, supervisionLaunch())[0].GetStatus().GetPhase() != wire.Phase_PHASE_CLEANED {
		t.Fatal("late launch not fenced")
	}
	r.auditClean(t, 1)
	r.rejectDamagedProof(t)
}

func (r *supervisionRig) rejectDamagedProof(t *testing.T) {
	t.Helper()
	path := r.path(ownerKey(r.fence))
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var record ownerRecord
	if decodeErr := json.Unmarshal(data, &record); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	proof := r.load(t).Cleanup
	proof.BusyReleased = false
	record.Cleanup, err = proto.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	broken, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if writeErr := os.WriteFile(path, broken, 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	if recoverErr := NewSupervisor(r.cfg).Recover(t.Context()); recoverErr == nil {
		t.Fatal("accepted incomplete cleanup proof")
	}
}

func supervisionStop(t *testing.T) {
	r := newSupervision(t)
	r.stage(t)
	r.drop(t, supervisionLaunch())
	r.await(t, wire.Phase_PHASE_RUNNING)
	r.await(t, "waiting for child")
	r.auditBusy(t)
	r.mu.Lock()
	r.obs.Scope.Incarnation = "replacement"
	r.mu.Unlock()
	if r.send(t, supervisionCancel())[0].GetStatus().GetPhase() != wire.Phase_PHASE_UNKNOWN ||
		r.send(t, supervisionCleanup())[0].GetRefused() == nil {
		t.Fatal("unverified scope accepted")
	}
	r.mu.Lock()
	stops := r.stops
	r.obs.Scope.Incarnation = "first"
	r.mu.Unlock()
	if stops != 0 {
		t.Fatal("stopped replacement")
	}
	r.await(t, wire.Phase_PHASE_UNKNOWN)
	r.drop(t, supervisionCancel())
	r.await(t, wire.Phase_PHASE_AWAITING_ACK)
	o := r.load(t)
	if !o.Status.CancelRequested || o.Receipt.Result.GetExitStatus() != -1 || r.stops != 1 {
		t.Fatal("missing stop or exit")
	}
	ack := &wire.Frame{
		Operation: &wire.Frame_Acknowledge{
			Acknowledge: &wire.CollectionAck{
				ReceiptSha256: o.Status.ReceiptSha256,
				Disposition:   &wire.CollectionAck_Discard{Discard: &wire.Discard{}},
			},
		},
	}
	r.drop(t, ack)
	r.restart(t)
	r.auditClean(t, 1)
}
func supervisionFailure(t *testing.T) {
	r := newSupervision(t)
	r.failTools = true
	r.stage(t)
	r.drop(t, supervisionLaunch())
	r.await(t, wire.Phase_PHASE_CLEANED)
	r.auditClean(t, 0)
}
func supervisionStaging(t *testing.T) {
	r := newSupervision(t)
	r.stage(t)
	marker := r.auditBusy(t)
	r.restart(t)
	if r.auditBusy(t) != marker {
		t.Fatal("lost protection")
	}
	o := r.load(t)
	dir := filepath.Dir(o.Root)
	if err := os.Rename(dir, dir+"-saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if r.send(t, supervisionCleanup())[0].GetRefused() == nil {
		t.Fatal("removed replacement")
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir+"-saved", dir); err != nil {
		t.Fatal(err)
	}
	r.drop(t, supervisionCancel())
	r.auditClean(t, 0)
}
func supervisionRefusal(t *testing.T) {
	r := newSupervision(t)
	r.deny = true
	if r.send(t, r.prepare())[0].GetRefused().GetReason() != wire.Reason_REASON_AUTHORITY {
		t.Fatal("unauthorized prepare")
	}
	r.deny = false
	bad := r.prepare()
	bad.Fence = proto.CloneOf(bad.Fence)
	bad.Fence.Machine.Incarnation = "wrong"
	if r.send(t, bad)[0].GetRefused().GetReason() != wire.Reason_REASON_AUTHORITY {
		t.Fatal("wrong destination")
	}
	r.drop(t, r.prepare())
	stale := supervisionCancel()
	stale.Fence = proto.CloneOf(r.fence)
	stale.Fence.LeaseId = "previous"
	if r.send(t, stale)[0].GetRefused().GetReason() != wire.Reason_REASON_STALE {
		t.Fatal("stale cancel accepted")
	}
	for _, f := range []*wire.Frame{supervisionUpload("gap", 1), supervisionUpload("excess!", 0)} {
		if r.send(t, f)[0].GetRefused() == nil {
			t.Fatal("invalid chunk accepted")
		}
	}
	if len(r.send(t, supervisionUpload(strings.Repeat("x", 6), 0))) != 0 {
		t.Fatal("cannot stage blob")
	}
	r.drop(t, supervisionLaunch())
	r.await(t, wire.Phase_PHASE_CLEANED)
	r.auditClean(t, 0)
}
