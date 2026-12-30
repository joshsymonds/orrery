package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/transport"
	wire "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"

	"github.com/joshsymonds/vada/internal/clock"
	"github.com/joshsymonds/vada/internal/delivery/capture"
	"github.com/joshsymonds/vada/internal/delivery/rollout"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	"github.com/joshsymonds/vada/internal/holder"
)

// WorkerFlag is private to the local command host. The working directory is the spool. The host owns the process group, timeout and terminal receipt.
const WorkerFlag = "--delivery-worker"
const refresh = 100 * time.Millisecond

// expiredBeforeLaunch is the Limit of a command whose deadline passed before its
// host could launch it. Nothing ran, so it is not started, not lost.
const expiredBeforeLaunch = "The deadline passed before the command started."

type job struct {
	Notify     bool               `json:"notify,omitempty"` // initial asynchronous session submission
	Design     string             `json:"design,omitempty"`
	Source     *transport.Source  `json:"source,omitempty"`
	RootID     string             `json:"rootId,omitempty"`
	Closure    string             `json:"closure,omitempty"`
	Outputs    []string           `json:"outputs,omitempty"`
	RequestDir string             `json:"requestDir"`
	OnNode     bool               `json:"onNode"`
	Disposable bool               `json:"disposable"`
	Profile    *profile           `json:"profile,omitempty"`
	SourceHost string             `json:"sourceHost"`
	Root       string             `json:"root"`
	Repo       string             `json:"repo"`
	Dir        string             `json:"dir"`
	Attempt    *v1.CommandAttempt `json:"attempt"`
	Argv       []string           `json:"argv"`
	Artifact   string             `json:"artifact"`
	Prepare    bool               `json:"prepare"`
	// releasePack returns controller memory as soon as staging ends.
	releasePack func()
	// runs counts the commands of a recovery in this process.
	runs int
}

type preparation struct {
	Argv   []string       `json:"argv"`
	Result capture.Result `json:"result"`
	Ended  int64          `json:"ended"`
}

type receipt struct {
	Acknowledged   int64                   `json:"acknowledged,omitempty"`
	Prepared       int64                   `json:"prepared,omitempty"`
	CPU            int64                   `json:"cpu,omitempty"`
	Fence          int64                   `json:"fence,omitempty"`
	Boot           string                  `json:"boot,omitempty"`
	Closure        string                  `json:"closure,omitempty"`
	Artifacts      []*wire.CommandArtifact `json:"artifacts,omitempty"`
	Execution      string                  `json:"execution"`
	Result         capture.Result          `json:"result"`
	Ended          int64                   `json:"ended"`
	Manifest       *v1.InputManifest       `json:"manifest"`
	Limit          string                  `json:"limit"`
	Setup          []preparation           `json:"setup"`
	BindingMissing bool                    `json:"bindingMissing"`
	Missing        string                  `json:"missing"`
	// Replace says when a placed run may be started again: replaceNever or replaceLost.
	Replace string `json:"replace"`
}

const (
	// replaceNever means that nothing of the run ever began, so a replacement repeats no effect.
	replaceNever = "never started"
	// replaceLost means that its effects are unknown. Only repeatable work may start again.
	replaceLost = "lost"
)

func lostReceipt(reason string) *receipt {
	return &receipt{Result: capture.Result{ExitCode: capture.NoExit}, Limit: reason}
}

// writingPrefix begins the name of a private record that is not complete.
const writingPrefix = ".writing-"

func persist(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode private record: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), writingPrefix+"*")
	if err != nil {
		return fmt.Errorf("create private record: %w", err)
	}
	tmp := filepath.Clean(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return fmt.Errorf("commit private record: %w", errors.Join(err, os.Remove(tmp)))
	}
	return syncDirectory(filepath.Dir(path))
}

func syncDirectory(dir string) error {
	f, err := os.Open(filepath.Clean(dir))
	if err != nil {
		return fmt.Errorf("open spool: %w", err)
	}
	return errors.Join(f.Sync(), f.Close())
}

func readPrivate(path string, value any) error {
	// Resolve the record within its spool, including any symbolic links.
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return fmt.Errorf("open private record directory: %w", err)
	}
	b, err := root.ReadFile(filepath.Base(path))
	err = errors.Join(err, root.Close())
	if err == nil {
		err = json.Unmarshal(b, value)
	}
	if err != nil {
		return fmt.Errorf("read private record: %w", err)
	}
	return nil
}

func mark(dir, name string) error {
	f, err := os.OpenFile(filepath.Clean(filepath.Join(dir, name)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("mark %s: %w", name, err)
	}
	return errors.Join(f.Close(), syncDirectory(dir))
}

// Worker acquires a lifetime lease before accepting a job. The permanent
// acceptance marker fences a crash between accepting and observing spawn.
func Worker() error {
	dir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("locate spool: %w", err)
	}
	if !filepath.IsAbs(dir) || filepath.Base(filepath.Dir(dir)) != "commands" {
		return errors.New("invalid spool directory")
	}
	return work(filepath.Clean(dir))
}
func work(dir string) error {
	const inherited = 3
	lock := os.NewFile(inherited, "command lease")
	if lock == nil {
		return errors.New("missing command lease")
	}
	info, err := lock.Stat()
	expected, statErr := os.Stat(filepath.Join(dir, "lock"))
	if err != nil || statErr != nil || !os.SameFile(info, expected) {
		return errors.New("invalid command lease")
	}
	syscall.CloseOnExec(inherited)
	defer lock.Close()
	var j job
	if failure := readPrivate(filepath.Join(dir, "request"), &j); failure != nil {
		return failure
	}
	if failure := mark(dir, "accepted"); failure != nil {
		return failure
	}
	clk, err := clock.FromEnv(os.Getenv)
	if err != nil {
		return fmt.Errorf("open command clock: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if deadline := j.Attempt.Deadline; deadline != 0 {
		left := time.UnixMilli(deadline).Sub(clk.Now())
		if left <= 0 {
			return persist(filepath.Join(dir, "receipt"), j.failure(clk, expiredBeforeLaunch))
		}
		var stop context.CancelFunc
		ctx, stop = clock.WithTimeout(ctx, clk, left)
		defer stop()
	}
	if j.late(clk) {
		return persist(filepath.Join(dir, "receipt"), j.failure(clk, notStarted))
	}
	if exists(dir, "cancel") {
		cancel()
	}
	go watchStop(ctx, dir, cancel)
	return j.carryOut(ctx, clk, dir)
}

// carryOut runs the command, leaves its receipt and watches over the result if
// that was planned.
func (j *job) carryOut(ctx context.Context, clk clock.Clock, dir string) error {
	var ack int64
	if j.Source != nil {
		if err := j.validateStart(ctx); err != nil {
			return persist(filepath.Join(dir, "receipt"), j.failure(clk, err.Error()))
		}
		ack = clk.Now().UnixMilli()
		if err := recordLaunch(ctx, dir, ack); err != nil {
			return persist(filepath.Join(dir, "receipt"), j.failure(clk, err.Error()))
		}
	}
	result := j.execute(ctx, clk)
	if j.Source != nil {
		result.Acknowledged = ack
		result.CPU = cpuUsed()
	}
	if err := persist(filepath.Join(dir, "receipt"), result); err != nil {
		return err
	}
	if outcomeOf(result).NotStarted || result.Result.ExitCode == rollout.Unsettled {
		// Never start recovery against a supervisor that can still write.
		return nil
	}
	return j.supervise(clk, dir) //nolint:contextcheck // Stopping the command does not stop the watch over its result.
}

func watchStop(ctx context.Context, dir string, cancel context.CancelFunc) {
	tick := time.NewTicker(refresh)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if exists(dir, "cancel") {
				cancel()
				return
			}
		}
	}
}

func exists(dir, name string) bool {
	_, err := os.Lstat(filepath.Join(dir, name))
	return !errors.Is(err, os.ErrNotExist)
}

func (j *job) failure(clk clock.Clock, why string) *receipt {
	r := lostReceipt(why)
	r.Execution = j.Attempt.Execution
	r.Fence = j.Attempt.Placement.GetFence()
	r.Boot = j.Attempt.Placement.GetBoot()
	r.Ended = clk.Now().UnixMilli()
	return r
}

func (c *Controller) spool(a *v1.CommandAttempt) string {
	return filepath.Join(c.root, "commands", a.Execution)
}

func (c *Controller) stage(s *state, a *v1.CommandAttempt, argv ...string) error {
	dir := c.spool(a)
	if err := holder.PrepareDir(dir); err != nil {
		return fmt.Errorf("prepare command spool: %w", err)
	}
	j := job{
		Root:    c.root,
		Repo:    s.agreement().Repository,
		Attempt: a,
		Argv:    a.Manifest.Argv,
		Dir:     filepath.Join(c.root, "attempt-"+a.Execution),
	}
	if deliveryAttempt(a) {
		j.Design = s.id
	}
	if len(argv) > 0 {
		j.Argv = argv
	}
	switch a.Origin {
	case workspaceCapture:
		i := s.invocation(a.Actor)
		j.Dir = i.Workspace
		j.SourceHost = i.GetHost()
		if j.SourceHost == "" {
			j.SourceHost = c.host
		}
	case baseCapture:
		j.Dir = filepath.Join(c.root, "comparison-"+a.Actor+"-"+a.Id)
	case installedCapture:
		j.Artifact = s.Agreements[s.candidate(a.Subject.Id).Generation-1].Artifact
	case prepareRole:
		j.Dir = c.preparedDir(a)
		j.Prepare = true
	}
	return persist(filepath.Join(dir, "request"), j)
}

func (c *Controller) beforeDispatch(ctx context.Context, s *state, a *v1.CommandAttempt, dir string) error {
	if a.Cancel != "" && !exists(dir, "cancel") && exists(dir, "request") {
		if err := mark(dir, "cancel"); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}

	if a.Cancel != "" || exists(dir, "accepted") {
		return nil
	}
	failure := c.dispatchAuthority(ctx, s, a)
	if failure == nil {
		return nil
	}
	if err := markOnce(dir, "cancel"); err != nil {
		return err
	}
	// Only a direct command fenced before any offer or acceptance
	// is known not to have run. Recovery can race a launched worker.
	if a.Origin == deliveryCommand && a.Schedule == nil && !exists(dir, "offered") && !exists(dir, "accepted") {
		cancelAttempt(a, dispatchWithheld)
	}
	return c.record(ctx, s, a, failure)
}

func (c *Controller) follow(ctx context.Context, s *state, a *v1.CommandAttempt) error {
	dir := c.spool(a)
	if s.Execution == paused && a.Cancel == "" && !exists(dir, "accepted") {
		return nil
	}
	if err := c.beforeDispatch(ctx, s, a, dir); err != nil || a.Ended != 0 {
		return err
	}
	if failure := c.accept(ctx, a); failure != nil {
		return failure
	}
	if _, busy := c.checking.LoadOrStore(a.Execution, true); busy {
		return nil
	}
	id, key, execution, host := s.id, a.Id, a.Execution, a.Host
	c.wg.Go(func() {
		result, err := c.watchDesign(ctx, dir, execution, host, id)
		gate := c.gate(id)
		gate.Lock()
		defer gate.Unlock()
		defer c.checking.Delete(execution)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = c.collect(ctx, id, key, execution, result)
		}
		if err != nil {
			c.recoverLater(ctx, id, err)
		}
	})
	return nil
}

func (c *Controller) collect(ctx context.Context, id, key, execution string, r *receipt) error {
	s, err := c.load(ctx, id)
	if err != nil {
		return err
	}
	a := s.attempt(key)
	if a == nil || a.Execution != execution || a.Ended != 0 {
		return nil
	}
	if a.Candidate != "" && !s.stillSubmitted(s.candidate(a.Candidate)) || s.closed() && a.Origin != hostedOrigin {
		cancelAttempt(a, superseded)
	}
	if failure := c.record(ctx, s, a, r); failure != nil {
		return failure
	}
	if a.Ended != 0 {
		c.teardown(ctx, s, a)
	}
	return nil
}

func (c *Controller) monitor(ctx context.Context, dir, execution string) (*receipt, error) {
	tick := time.NewTicker(refresh)
	defer tick.Stop()
	for {
		r, err := c.probe(ctx, dir, execution)
		if !errors.Is(err, errAwait) {
			return r, err
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return nil, fmt.Errorf("detach: %w", ctx.Err())
		}
	}
}

func (c *Controller) probe(ctx context.Context, dir, execution string) (*receipt, error) {
	if !exists(dir, "request") {
		return lostReceipt("Command spool missing. Verify effects before retrying."), nil
	}
	lock, err := holder.Lock(filepath.Join(dir, "lock"))
	if errors.Is(err, holder.ErrLocked) {
		if !exists(dir, "receipt") {
			return nil, errAwait
		}
		// The command has ended, and its host still watches over the result.
		return watched(dir, execution, true)
	}
	if err != nil {
		return nil, fmt.Errorf("contact command host: %w", err)
	}
	defer lock.Close()
	if exists(dir, "receipt") {
		return watched(dir, execution, false)
	}
	if exists(dir, "accepted") {
		lost := lostReceipt("Execution lost after acceptance. Inspect effects and fence before retrying.")
		var partial capture.Result
		if readPrivate(filepath.Join(dir, "progress"), &partial) == nil {
			lost.Result = partial
			lost.Result.ExitCode = capture.NoExit
			lost.Result.Truncated = true
		}
		return lost, nil
	}
	if exists(dir, "cancel") {
		return lostReceipt("Cancelled before acceptance"), nil
	}
	// Each launcher can die before exec. Only the worker accepts the command.
	// One reconnect is safe while the original lease and acceptance are both absent.
	if exists(dir, "reconnected") {
		return lostReceipt("Worker failed to accept. Inspect the command host."), nil
	}
	name := "offered"
	if exists(dir, name) {
		name = "reconnected"
	}
	if failure := mark(dir, name); failure != nil {
		return nil, failure
	}
	if failure := c.spawnWorker(ctx, dir, lock); failure != nil {
		return nil, failure
	}
	return nil, errAwait
}

func (c *Controller) spawnWorker(ctx context.Context, dir string, lock *os.File) error {
	binary, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve worker: %w", err)
	}
	args := []string{WorkerFlag}
	if c.WorkerScope != "" {
		args = append(holder.ScopeFlags("vada-command-"+filepath.Base(dir)), binary, WorkerFlag)
		binary = c.WorkerScope
	}
	//nolint:gosec // Re-execute this binary with the generated spool path.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), binary, args...)
	cmd.Dir = dir
	cmd.Env = capture.HostEnvironment()
	var j job
	if failure := readPrivate(filepath.Join(dir, "request"), &j); failure != nil {
		return failure
	}
	if j.Source != nil {
		cmd.Env = append(cmd.Env, capture.WorkerMark(filepath.Base(dir)))
	}
	for _, key := range []string{clock.Env, "GIT_CONFIG_NOSYSTEM", "GIT_CONFIG_GLOBAL", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.ExtraFiles = []*os.File{lock}
	if err = cmd.Start(); err != nil {
		return fmt.Errorf("launch command host: %w", err)
	}
	go func() {
		if cmd.Wait() != nil {
			return
		}
	}()
	return nil
}

func (c *Controller) dropTemporary(a *v1.CommandAttempt) {
	if a.Execution == "" {
		return
	}
	if err := os.RemoveAll(filepath.Join(c.spool(a), "tmp")); err != nil {
		c.log.Warn("retained command scratch", "attempt", a.Id, "error", err)
	}
}

func (c *Controller) teardown(ctx context.Context, s *state, a *v1.CommandAttempt) {
	var j job
	if readPrivate(filepath.Join(c.spool(a), "request"), &j) != nil {
		return
	}
	if a.Origin == workspaceCapture {
		c.releaseWorkspace(ctx, s, s.invocation(a.Actor))
	}
	if j.Prepare && a.Status.Phase == passed && a.Manifest.Environment == s.Environment.GetVersion() &&
		s.invocation(a.Actor).GetState() == queued {
		return
	}
	if c.placed(&j) {
		if j.Prepare && a.Status.Phase == passed {
			c.cleanRoleOnHost(ctx, a)
		}
		return
	}
	c.dropTemporary(a)
	disposable := []string{
		deliveryCommand,
		deliveryRead,
		baseCapture,
		acceptedCapture,
		candidateCapture,
		priorCapture,
		hostedOrigin,
		artifactOrigin,
		shippingOrigin,
	}
	if a.Candidate != "" || slices.Contains(disposable, a.Origin) || j.Prepare {
		eraseFiles(j.Dir, c.spool(a))
		c.cleanup(ctx, s.agreement().Repository, j.Dir)
	}
}

// Serialize first acceptance with pause and withdrawal on the Design gate.
// After acceptance, contact is independent of controller and client lifetime.
func (c *Controller) accept(ctx context.Context, a *v1.CommandAttempt) error {
	dir := c.spool(a)
	if exists(dir, "accepted") {
		return nil
	}
	j, valid := readJob(dir, a.Execution, a.Host)
	if !valid {
		return nil
	}
	if c.placed(j) {
		return markOnce(dir, "accepted")
	}
	_, err := c.probe(ctx, dir, a.Execution)
	if errors.Is(err, errAwait) {
		return nil
	}
	return err
}
