package fleettransport

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/joshsymonds/orrery/internal/clock"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/holder"
)

var errScope = errors.New("unverified attempt scope")

// ScopeRuntime owns the durable reservation and the attempt process group.
type ScopeRuntime struct {
	clock   clock.Clock
	manager scopeManager
	active  sync.Map // scope ID -> *flight, only while draining
}

// NewRuntime needs a delegated cgroup v2 subtree and clone3. There is no
// fallback to starting before attaching, signaling a PID or killing by name.
func NewRuntime(hooks Hooks) *ScopeRuntime {
	if hooks.Clock == nil {
		hooks.Clock = clock.System{}
	}
	return &ScopeRuntime{clock: hooks.Clock, manager: cgroupManager{}}
}

type flight struct {
	done chan struct{}
	err  error
}

// Only the reference is durable. Each reopen verifies the incarnation on
// the directory descriptor used for clone, accounting and cgroup.kill.
type groupRef struct {
	Path  string `json:"path"`
	Boot  string `json:"boot"`
	Inode uint64 `json:"inode"`
}

type scopeManager interface {
	create(string) (groupRef, error)
	open(groupRef) (processGroup, error)
}

type processGroup struct {
	attach func(*exec.Cmd)
	sample func(*fleetv1.FleetReadings) (bool, error) // populated, including descendants
	signal func(unix.Signal) error
	kill   func() error
	remove func() error
	close  func() error
}

type scopeRecord struct {
	Limit       time.Duration          `json:"limit,omitempty"`
	TimedOut    bool                   `json:"timedOut,omitempty"`
	draining    bool                   // live supervisor holds the launch record until both pipes drain
	ID          string                 `json:"id"`
	Incarnation string                 `json:"incarnation"`
	Fence       *wire.Fence            `json:"fence"`
	State       ScopeState             `json:"state"`
	Empty       bool                   `json:"empty"`
	Prevented   bool                   `json:"prevented"`
	Readings    *fleetv1.FleetReadings `json:"readings"`
	Result      *fleetv1.FleetResult   `json:"result"`
	Group       groupRef               `json:"group"`
	Devices     []string               `json:"devices"`
	Started     time.Time              `json:"started"`
	DrainFailed bool                   `json:"drainFailed"`
}

// Keep the exit tombstone (no paths into the attempt, output or argv) outside
// disposable data, including when the supervising process is replaced.
func scopeDirectory(scope Scope) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !completeFence(scope.Fence) || !fsToken(scope.ID) || !fsToken(scope.Incarnation) {
		return "", errScope
	}
	return filepath.Join(home, ".local/state/orrery/scopes", scope.ID), nil
}

func fsToken(token string) bool {
	return token != "" && strings.Trim(token, "abcdefghijklmnopqrstuvwxyz234567ABCDEFGHIJKLMNOPQRSTUVWXYZ") == ""
}

// Reserve records a fresh, never-started incarnation.
func (r *ScopeRuntime) Reserve(ctx context.Context, fence *wire.Fence) (Scope, error) {
	if ctx.Err() != nil || !completeFence(fence) {
		return Scope{}, errScope
	}
	scope := Scope{ID: rand.Text(), Incarnation: rand.Text(), Fence: proto.CloneOf(fence)}
	dir, err := scopeDirectory(scope)
	if err != nil {
		return Scope{}, err
	}
	if checkErr := privateDirectory(filepath.Dir(dir), true); checkErr != nil {
		return Scope{}, checkErr
	}
	if err = os.Mkdir(dir, 0o700); err != nil {
		return Scope{}, fmt.Errorf("reserve process scope: %w", err)
	}
	initial := scopeRecord{
		ID:          scope.ID,
		Incarnation: scope.Incarnation,
		Fence:       scope.Fence,
		State:       ScopeNotStarted,
		Empty:       true,
	}
	if saveErr := initial.save(); saveErr != nil {
		return Scope{}, saveErr
	}
	return scope, nil
}

func (s *scopeRecord) scope() Scope {
	return Scope{ID: s.ID, Incarnation: s.Incarnation, Fence: s.Fence}
}

func (s *scopeRecord) save() error {
	dir, err := scopeDirectory(s.scope())
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".record-")
	if err != nil {
		return fmt.Errorf("create scope record: %w", err)
	}
	if err = json.NewEncoder(file).Encode(s); err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	if err = os.Rename(file.Name(), filepath.Join(dir, "state")); err != nil {
		return errors.Join(err, os.Remove(file.Name()))
	}
	parent, err := os.Open(filepath.Clean(dir))
	if err != nil {
		return fmt.Errorf("open scope directory: %w", err)
	}
	defer parent.Close()
	if err = parent.Sync(); err != nil {
		return fmt.Errorf("sync scope record: %w", err)
	}
	return nil
}

// Serialize the launch boundary with cancellation and inspection across
// handles. Never hold this lock waiting for the command or an output sink.
func withScope(scope Scope, action func(*scopeRecord) error) error {
	dir, err := scopeDirectory(scope)
	if err != nil || !physicalDirectory(dir) {
		return errScope
	}
	lock, err := os.Open(filepath.Clean(dir))
	if err != nil {
		return errScope
	}
	defer lock.Close()
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return fmt.Errorf("lock process scope: %w", err)
	}
	file, err := os.OpenInRoot(dir, "state")
	if err != nil {
		return errScope
	}
	defer file.Close()
	var record scopeRecord
	if json.NewDecoder(file).Decode(&record) != nil || record.ID != scope.ID ||
		record.Incarnation != scope.Incarnation || !proto.Equal(record.Fence, scope.Fence) {
		return errScope
	}
	// A second handle must not reclaim an empty cgroup from under the
	// original supervisor between process exit and guard completion.
	lockErr := unix.Flock(int(file.Fd()), unix.LOCK_SH|unix.LOCK_NB)
	record.draining = errors.Is(lockErr, unix.EWOULDBLOCK)
	if lockErr != nil && !record.draining {
		return fmt.Errorf("inspect stream owner: %w", lockErr)
	}
	return action(&record)
}

// Start consumes the reservation before cloning into the delegated group.
func (r *ScopeRuntime) Start(
	ctx context.Context,
	scope Scope,
	installed Installed,
	env Environment,
	streams Streams,
) error {
	if !proto.Equal(scope.Fence, installed.Workspace.Plan.Fence) || streams.Stdout == nil || streams.Stderr == nil {
		return errScope
	}
	spec, err := isolatedCommand(ctx, installed, env)
	if err != nil {
		return err
	}
	return r.start(ctx, scope, installed, spec, streams, nil)
}

// StartReviewed launches the approved reviewed reporter. Its request is the
// binding's recipe on stdin, its result is the private attempt.Result sink on
// stdout, and only diagnostics reach streams.Stderr. Public stdout must be nil.
func (r *ScopeRuntime) StartReviewed(
	ctx context.Context,
	scope Scope,
	installed Installed,
	env Environment,
	streams Streams,
	attempt reviewedAttempt,
) error {
	if !proto.Equal(scope.Fence, installed.Workspace.Plan.Fence) || streams.Stdout != nil || streams.Stderr == nil {
		return errScope
	}
	spec, err := reviewedCommand(ctx, installed, env, scope.Fence, attempt)
	if err != nil {
		return err
	}
	return r.start(ctx, scope, installed, spec, streams, &attempt)
}

func (r *ScopeRuntime) start(
	ctx context.Context,
	scope Scope,
	installed Installed,
	spec sandboxCommand,
	streams Streams,
	reviewed *reviewedAttempt,
) error {
	return withScope(scope, func(record *scopeRecord) error {
		if record.State != ScopeNotStarted || record.Prevented || ctx.Err() != nil {
			return errScope
		}
		ref, createErr := r.manager.create(scope.ID)
		if createErr != nil {
			return createErr
		}
		group, openErr := r.manager.open(ref)
		if openErr != nil {
			return openErr
		}
		record.Group = ref
		record.Devices = installed.Workspace.Plan.Manifest.DeviceIds
		record.Started = r.clock.Now()
		record.Limit = time.Duration(installed.Workspace.Plan.Manifest.Gate.GetLimitNanos())
		record.State, record.Empty = ScopeUnknown, false
		if saveErr := record.save(); saveErr != nil {
			return errors.Join(saveErr, group.remove(), group.close())
		}
		// Only the supervisor can stop an accepted launch. Client lifetimes
		// have no bearing on the service or on either stream.
		launchErr := r.launch(context.WithoutCancel(ctx), record, group, spec, streams, reviewed)
		if launchErr != nil {
			record.State, record.Empty, record.Prevented = ScopeNotStarted, true, true
			return errors.Join(launchErr, record.finish(group), group.close())
		}
		return nil
	})
}

func (r *ScopeRuntime) launch(
	ctx context.Context,
	record *scopeRecord,
	group processGroup,
	spec sandboxCommand,
	streams Streams,
	reviewed *reviewedAttempt,
) error {
	cmd := &exec.Cmd{Path: spec.program, Args: append([]string{spec.program}, spec.args...)}
	cmd.Dir, cmd.Env = "/", []string{}
	group.attach(cmd)
	out, outW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("open output pipe: %w", err)
	}
	defer outW.Close()
	diag, diagW, err := os.Pipe()
	if err != nil {
		return errors.Join(err, out.Close())
	}
	defer diagW.Close()
	cmd.Stdout, cmd.Stderr = outW, diagW
	// Reviewed stdin is a pipe written by the supervisor, never a path the
	// reporter could replace. Only the child holds the read end after launch.
	var feed *os.File
	feedDone := make(chan error, 1)
	if reviewed != nil {
		read, write, pipeErr := os.Pipe()
		if pipeErr != nil {
			return errors.Join(pipeErr, out.Close(), diag.Close())
		}
		defer read.Close()
		cmd.Stdin, feed = read, write
	}
	owner, err := record.holdStreams()
	if err != nil {
		return errors.Join(err, out.Close(), diag.Close(), closeFile(feed))
	}
	status, err := startIsolated(cmd)
	if err != nil {
		return errors.Join(err, out.Close(), diag.Close(), owner.Close(), closeFile(feed))
	}
	stdout := streams.Stdout
	if reviewed != nil {
		stdout = reviewed.Result
		go func() { feedDone <- feedRecipe(feed, reviewed.Binding.Request.Recipe) }()
	} else {
		close(feedDone)
	}
	job := &flight{done: make(chan struct{})}
	r.active.Store(record.ID, job)
	drained := make(chan error, 2)
	go drainPipe(out, stdout, drained)
	go drainPipe(diag, streams.Stderr, drained)
	go func() {
		// Supervise first: a reporter that never reads stdin must still be stopped.
		job.err = errors.Join(r.supervise(ctx, record, group, cmd, drained, streams, status), owner.Close(), <-feedDone)
		close(job.done)
		r.active.Delete(record.ID)
	}()
	return nil
}

// feedRecipe writes the whole request and closes the pipe so the reporter sees
// EOF. A reporter that exits early fails the write, which fails the attempt.
func feedRecipe(pipe *os.File, recipe []byte) error {
	_, err := pipe.Write(recipe)
	return errors.Join(err, pipe.Close())
}

func closeFile(file *os.File) error {
	if file == nil {
		return nil
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close pipe: %w", err)
	}
	return nil
}

func (s *scopeRecord) holdStreams() (*os.File, error) {
	dir, err := scopeDirectory(s.scope())
	if err != nil {
		return nil, err
	}
	file, err := os.OpenInRoot(dir, "state")
	if err != nil {
		return nil, fmt.Errorf("open stream owner: %w", err)
	}
	if err = unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	return file, nil
}

// Go opens new descriptors close-on-exec, but the supervisor itself may
// have inherited non-CLOEXEC files. Nil child file slots close those numbers
// at fork without altering the parent or racing another launch's file flags.
func startIsolated(cmd *exec.Cmd) (*os.File, error) {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return nil, fmt.Errorf("enumerate supervisor descriptors: %w", err)
	}
	const lastStandard = 2
	high := lastStandard
	for _, item := range entries {
		fd, parseErr := strconv.Atoi(item.Name())
		if parseErr != nil {
			return nil, errIsolation
		}
		high = max(high, fd)
	}
	status, writer, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create runner status pipe: %w", err)
	}
	defer writer.Close()
	// FD 3 is consumed and closed by bubblewrap, never an attempt stream.
	cmd.ExtraFiles = make([]*os.File, max(1, high-lastStandard))
	cmd.ExtraFiles[0] = writer
	if err = cmd.Start(); err != nil {
		return nil, errors.Join(err, status.Close())
	}
	return status, nil
}

func drainPipe(pipe *os.File, writer io.Writer, done chan<- error) {
	_, err := io.Copy(writer, pipe)
	if err != nil {
		// A failed output guard must not wedge a writer or yield success.
		_, discardErr := io.Copy(io.Discard, pipe)
		err = errors.Join(err, discardErr)
	}
	done <- errors.Join(err, pipe.Close())
}

func (r *ScopeRuntime) supervise(
	ctx context.Context,
	record *scopeRecord,
	group processGroup,
	cmd *exec.Cmd,
	drained <-chan error,
	streams Streams,
	status *os.File,
) error {
	defer status.Close()
	exit := make(chan error, 1)
	go func() { exit <- cmd.Wait() }()
	pulseErr := r.pulses(ctx, record, group, streams, exit)
	// Wait for the main process independently of EOF. Even a detached
	// descendant retaining both descriptors cannot hold collection open.
	drainErr := errors.Join(pulseErr, group.kill(), <-drained, <-drained)
	for {
		live, err := r.sample(record, group)
		if err != nil {
			return errors.Join(err, drainErr, group.close())
		}
		if !live {
			break
		}
		<-r.clock.After(time.Second)
	}
	record.State, record.Empty = ScopeExited, true
	record.Result = runtimeResult(record.Fence, cmd.ProcessState)
	// A corroborated natural exit wins the race with a limit signal.
	record.TimedOut = record.TimedOut && record.Result.ExitStatus == nil
	if record.TimedOut {
		record.Result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED
	}
	if !verifiedExit(status, record.Result) {
		record.Result = nil
		drainErr = errors.Join(drainErr, errIsolation)
	}
	record.DrainFailed = drainErr != nil
	err := withScope(record.scope(), func(previous *scopeRecord) error {
		if previous.Group != record.Group {
			return errScope
		}
		return record.finish(group)
	})
	return errors.Join(err, drainErr, group.close())
}

func (s *scopeRecord) finish(group processGroup) error {
	if err := group.remove(); err != nil {
		return err
	}
	s.Group = groupRef{}
	return s.save()
}

func (r *ScopeRuntime) pulses(
	ctx context.Context,
	record *scopeRecord,
	group processGroup,
	streams Streams,
	exit <-chan error,
) error {
	var pulseErr error
	var limit <-chan time.Time
	if record.Limit > 0 {
		limit = r.clock.After(max(0, record.Limit-r.clock.Now().Sub(record.Started)))
	}
	for {
		if streams.Pulse != nil && pulseErr == nil {
			if _, pulseErr = r.sample(record, group); pulseErr == nil {
				pulseErr = streams.Pulse(ctx, record.Readings)
			}
		}
		select {
		case <-limit:
			limit = nil
			record.TimedOut = true
			pulseErr = errors.Join(pulseErr, r.Stop(ctx, record.scope()))
		case err := <-exit:
			var status *exec.ExitError
			if err != nil && !errors.As(err, &status) {
				return errors.Join(err, pulseErr)
			}
			return pulseErr
		case <-r.clock.After(time.Second):
		}
	}
}

// A runner setup failure is not the project's exit 1. Only accept a normal
// exit corroborated by bubblewrap's private JSON status channel. A forced
// termination of the runner itself carries no command status.
func verifiedExit(status io.Reader, result *fleetv1.FleetResult) bool {
	if result.ExitStatus == nil {
		return true
	}
	started, exited := false, false
	decoder := json.NewDecoder(status)
	for {
		var event map[string]json.RawMessage
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			return exited
		}
		if err != nil {
			return false
		}
		if raw, ok := event["child-pid"]; ok {
			var pid int
			if started || json.Unmarshal(raw, &pid) != nil || pid < 1 {
				return false
			}
			started = true
		}
		if raw, ok := event["exit-code"]; ok {
			var code *int32
			if !started || exited || json.Unmarshal(raw, &code) != nil || code == nil || *code != *result.ExitStatus {
				return false
			}
			exited = true
		}
	}
}

func runtimeResult(fence *wire.Fence, state *os.ProcessState) *fleetv1.FleetResult {
	result := &fleetv1.FleetResult{AttemptId: fence.AttemptId, LeaseId: fence.LeaseId, Machine: fence.Machine,
		Outcome: fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED}
	if status := state.ExitCode(); status >= 0 && status <= 255 {
		result.ExitStatus = proto.Int32(int32(status))
		result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED
		if status == 0 {
			result.Outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED
		}
	}
	return result
}

func (r *ScopeRuntime) sample(record *scopeRecord, group processGroup) (bool, error) {
	fence := record.Fence
	readings := &fleetv1.FleetReadings{AttemptId: fence.AttemptId, Machine: proto.CloneOf(fence.Machine),
		ProcessScopeId: outputSHA([]byte(record.ID + "\x00" + record.Incarnation)),
		DeviceIds:      record.Devices, Actual: &fleetv1.FleetDimensions{}}
	now := r.clock.Now()
	if wall := now.Sub(record.Started); wall >= 0 {
		readings.ExecutionStart = timestamppb.New(record.Started)
		readings.ExecutionEnd = timestamppb.New(now)
		readings.WallUsec = proto.Int64(wall.Microseconds())
	}
	record.Readings = readings
	return group.sample(readings)
}

// Inspect combines durable evidence with current whole-group population.
func (r *ScopeRuntime) Inspect(_ context.Context, scope Scope) (Observation, error) {
	var observed Observation
	err := withScope(scope, func(record *scopeRecord) error {
		if record.Group.Path != "" {
			group, err := r.manager.open(record.Group)
			if err != nil {
				return err
			}
			live, err := r.sample(record, group)
			if sampleErr := errors.Join(err, group.close()); sampleErr != nil {
				return sampleErr
			}
			if live {
				record.State = ScopeLive
			}
			record.Empty = !live && !record.draining
		}
		observed = Observation{
			Scope:    record.scope(),
			State:    record.State,
			TimedOut: record.TimedOut,
			Empty:    record.Empty,
			Result:   record.Result,
			Readings: record.Readings,
		}
		if record.DrainFailed {
			return errors.New("attempt streams incomplete")
		}
		return nil
	})
	return observed, err
}

// stopOwned is reached only on explicit cancellation, never on link loss.
// Reopen the fenced group for each escalation. Never hold the scope lock
// during a grace: the stream owner needs it to publish exit and close done.
func (r *ScopeRuntime) stopOwned(ctx context.Context, scope Scope, dump bool) error {
	var done <-chan struct{}
	if job, ok := r.active.Load(scope.ID); ok {
		flight, valid := job.(*flight)
		if !valid {
			return errScope
		}
		done = flight.done
	}
	for _, sig := range []unix.Signal{unix.SIGQUIT, unix.SIGTERM} {
		if sig == unix.SIGQUIT && !dump {
			continue
		}
		sent, err := r.signal(scope, sig)
		if err != nil {
			return errors.Join(err, r.Stop(ctx, scope))
		}
		if !sent {
			break
		}
		select {
		case <-done:
			return nil
		case <-r.clock.After(holder.DefaultGrace):
		}
	}
	return r.Stop(ctx, scope)
}

func (r *ScopeRuntime) signal(scope Scope, sig unix.Signal) (bool, error) {
	sent := false
	err := withScope(scope, func(record *scopeRecord) error {
		if record.Group.Path == "" {
			return nil
		}
		group, err := r.manager.open(record.Group)
		if err != nil {
			return err
		}
		if group.signal == nil {
			return group.close()
		}
		sent = true
		return errors.Join(group.signal(sig), group.close())
	})
	return sent, err
}

// Stop fences a pending launch or signals the exact group, not its name.
func (r *ScopeRuntime) Stop(_ context.Context, scope Scope) error {
	return withScope(scope, func(record *scopeRecord) error {
		if record.State == ScopeNotStarted {
			record.Prevented = true
			return record.save()
		}
		if record.Group.Path == "" {
			return nil
		}
		group, err := r.manager.open(record.Group)
		if err != nil {
			return err
		}
		return errors.Join(group.kill(), group.close())
	})
}

// Wait waits for exit, descendant cleanup and both stream guards.
func (r *ScopeRuntime) Wait(ctx context.Context, scope Scope) (Observation, error) {
	for {
		job, active := r.active.Load(scope.ID)
		obs, err := r.Inspect(ctx, scope)
		if err != nil {
			return obs, err
		}
		if active {
			flight, valid := job.(*flight)
			if !valid {
				return Observation{}, errScope
			}
			select {
			case <-ctx.Done():
				return Observation{}, fmt.Errorf("wait for attempt: %w", ctx.Err())
			case <-flight.done:
				final, inspectErr := r.Inspect(ctx, scope)
				return final, errors.Join(flight.err, inspectErr)
			}
		}
		if obs.Empty {
			if obs.State == ScopeUnknown {
				return r.recoverEmpty(ctx, scope)
			}
			return obs, nil
		}
		select {
		case <-ctx.Done():
			return Observation{}, fmt.Errorf("wait for scope: %w", ctx.Err())
		case <-r.clock.After(time.Second):
		}
	}
}

// After supervisor loss there is no wait status or proof that the streams
// drained. Prove emptiness separately and never synthesize a successful exit.
func (r *ScopeRuntime) recoverEmpty(ctx context.Context, scope Scope) (Observation, error) {
	err := withScope(scope, func(record *scopeRecord) error {
		if record.Group.Path == "" {
			return nil
		}
		group, err := r.manager.open(record.Group)
		if err != nil {
			return err
		}
		live, err := r.sample(record, group)
		if err != nil || live || record.draining {
			return errors.Join(errScope, err, group.close())
		}
		record.Empty = true
		return errors.Join(record.finish(group), group.close())
	})
	if err != nil {
		return Observation{}, err
	}
	return r.Inspect(ctx, scope)
}

type cgroupManager struct{}

type cgroup struct {
	dir *os.File
	ref groupRef
}

func (cgroupManager) create(id string) (groupRef, error) {
	membership, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return groupRef{}, fmt.Errorf("read delegated cgroup: %w", err)
	}
	parent, unified := strings.CutPrefix(strings.TrimSpace(string(membership)), "0::/")
	if !unified || !filepath.IsLocal(parent) || strings.ContainsRune(parent, '\n') {
		return groupRef{}, errScope
	}
	root, err := os.OpenRoot("/sys/fs/cgroup")
	if err != nil {
		return groupRef{}, fmt.Errorf("open cgroup root: %w", err)
	}

	name := filepath.Join(parent, "orrery-"+id)
	path := filepath.Join(root.Name(), name)
	const privateMode = 0o700
	if err = root.Mkdir(name, privateMode); err != nil {
		return groupRef{}, errors.Join(err, root.Close())
	}
	group, err := openCgroup(path)
	if err != nil {
		return groupRef{}, errors.Join(err, root.Remove(name), root.Close())
	}
	return group.ref, errors.Join(group.close(), root.Close())
}

func openCgroup(path string) (*cgroup, error) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil || len(boot) == 0 || !strings.HasPrefix(path, "/sys/fs/cgroup/") || !physicalDirectory(path) {
		return nil, errScope
	}
	dir, err := os.OpenInRoot("/sys/fs/cgroup", strings.TrimPrefix(path, "/sys/fs/cgroup/"))
	if err != nil {
		return nil, fmt.Errorf("open attempt cgroup: %w", err)
	}
	var stat unix.Stat_t
	var mount unix.Statfs_t
	fd := int(dir.Fd())
	if unix.Fstat(fd, &stat) != nil || unix.Fstatfs(fd, &mount) != nil || mount.Type != unix.CGROUP2_SUPER_MAGIC {
		return nil, errors.Join(errScope, dir.Close())
	}
	// Fail before clone if whole-subtree cancellation isn't delegated.
	kill, err := unix.Openat(fd, "cgroup.kill", unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.Join(err, dir.Close())
	}
	if err = unix.Close(kill); err != nil {
		return nil, errors.Join(err, dir.Close())
	}
	return &cgroup{dir: dir, ref: groupRef{Path: path, Boot: string(boot), Inode: stat.Ino}}, nil
}

func (cgroupManager) open(ref groupRef) (processGroup, error) {
	group, err := openCgroup(ref.Path)
	if err != nil {
		return processGroup{}, err
	}
	if group.ref != ref {
		return processGroup{}, errors.Join(errScope, group.close())
	}
	return processGroup{group.attach, group.sample, group.signal, group.kill, group.remove, group.close}, nil
}

func (g *cgroup) attach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(g.dir.Fd())}
}

func (g *cgroup) sample(readings *fleetv1.FleetReadings) (bool, error) {
	dir := fmt.Sprintf("/proc/self/fd/%d/", g.dir.Fd())
	data, err := os.ReadFile(filepath.Clean(dir + "cgroup.events"))
	if err != nil {
		return false, fmt.Errorf("read cgroup events: %w", err)
	}
	populated := groupCounter(data, "populated ")
	if populated == nil || *populated > 1 {
		return false, errScope
	}
	if cpu, readErr := os.ReadFile(filepath.Clean(dir + "cpu.stat")); readErr == nil {
		readings.CpuUsec = groupCounter(cpu, "usage_usec ")
	}
	if mem, readErr := os.ReadFile(filepath.Clean(dir + "memory.peak")); readErr == nil {
		readings.Actual.RamBytes = groupCounter(mem, "")
	}
	return *populated == 1, nil
}

func groupCounter(data []byte, key string) *int64 {
	for line := range strings.SplitSeq(string(data), "\n") {
		if raw, ok := strings.CutPrefix(line, key); ok {
			if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n >= 0 {
				return &n
			}
		}
	}
	return nil
}

// Signal the sandbox processes, not the outer bubblewrap monitor or its
// namespace init. Pin each task before rechecking membership: cgroup.procs
// can race exits and PID reuse. Never use kill(pid) or an ambient process group.
func (g *cgroup) signal(sig unix.Signal) error {
	data, err := os.ReadFile(fmt.Sprintf("/proc/self/fd/%d/cgroup.procs", g.dir.Fd()))
	if err != nil {
		return errScope
	}
	for _, word := range strings.Fields(string(data)) {
		pid, parseErr := strconv.Atoi(word)
		if parseErr != nil || pid <= 0 {
			return errScope
		}
		if err = g.signalMember(
			pid,
			sig,
		); err != nil && !errors.Is(err, unix.ESRCH) &&
			!errors.Is(err, os.ErrNotExist) {
			return errScope
		}
	}
	return nil
}

func (g *cgroup) signalMember(pid int, sig unix.Signal) (retErr error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return fmt.Errorf("pin scope member: %w", err)
	}
	defer func() { retErr = errors.Join(retErr, unix.Close(fd)) }()
	proc := fmt.Sprintf("/proc/%d/", pid)
	status, err := os.ReadFile(filepath.Clean(proc + "status"))
	if err != nil {
		return fmt.Errorf("observe namespace: %w", err)
	}
	for line := range strings.SplitSeq(string(status), "\n") {
		if pids, found := strings.CutPrefix(line, "NSpid:"); found {
			ids := strings.Fields(pids)
			if len(ids) < 2 || ids[len(ids)-1] == "1" {
				return nil
			}
			membership, readErr := os.ReadFile(filepath.Clean(proc + "cgroup"))
			if readErr != nil {
				return fmt.Errorf("observe scope membership: %w", readErr)
			}
			if string(membership) != "0::"+strings.TrimPrefix(g.ref.Path, "/sys/fs/cgroup")+"\n" {
				return nil
			}
			if err = unix.PidfdSendSignal(fd, sig, nil, 0); err != nil {
				return fmt.Errorf("signal scope member: %w", err)
			}
			return nil
		}
	}
	return errScope
}

func (g *cgroup) kill() error {
	fd, err := unix.Openat(int(g.dir.Fd()), "cgroup.kill", unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open scoped cancellation: %w", err)
	}
	file := os.NewFile(uintptr(fd), "cgroup.kill")
	_, err = file.WriteString("1")
	return errors.Join(err, file.Close())
}

func (g *cgroup) remove() error {
	current, err := os.Stat(g.ref.Path)
	original, statErr := g.dir.Stat()
	if err != nil || statErr != nil || !os.SameFile(current, original) {
		return errScope
	}
	if err = unix.Rmdir(g.ref.Path); err != nil {
		return fmt.Errorf("remove empty attempt cgroup: %w", err)
	}
	return nil
}

func (g *cgroup) close() error {
	if err := g.dir.Close(); err != nil {
		return fmt.Errorf("close cgroup: %w", err)
	}
	return nil
}
