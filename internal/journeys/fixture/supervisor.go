package fixture

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/journeys"
)

const fixtureSource = "fixture"

const (
	// notifyReady is the sd_notify(3) state orreryd sends once it serves.
	notifyReady = "READY=1"
	// notifyBuffer holds one notification datagram.
	notifyBuffer = 4096
	// killed is the exit outcome of a process stop had to kill once its context ended.
	killed = "killed"
)

// readiness is how a launch says it is ready. notify waits for READY=1 on the NOTIFY_SOCKET the supervisor gives it, as
// orreryd sends it. line waits for an output line that starts with line, as serve writes once it listens. The zero
// readiness waits for nothing beyond a successful start.
type readiness struct {
	notify bool
	line   string
}

// launch is one process of the world: its binary and arguments, its complete environment, its working directory (empty
// keeps the supervisor's) and its readiness.
type launch struct {
	name, path, dir string
	args, env       []string
	ready           readiness
}

// supervisor owns the world's processes from their start until close, independent of the context that bounded the
// start. Each process's output goes to name.log in the supervisor's directory.
type supervisor struct {
	dir      string
	launches []launch
	rec      journeys.Recorder
	procs    []*proc
}

// proc is one supervised process. waitErr is set before exited closes, and outErr before output closes. signaled is
// set once stop has asked it to end, and forced once stop has had to kill it.
type proc struct {
	startID  string
	name     string
	cmd      *exec.Cmd
	log      *os.File
	ready    chan error
	notify   net.PacketConn
	pipe     *os.File
	signaled atomic.Bool
	forced   atomic.Bool
	exited   chan struct{}
	waitErr  error
	output   chan struct{}
	outErr   error
}

// startAll starts launches in order, each once the one before it is ready. A launch that cannot start, exits before it
// is ready or is still waiting when ctx ends fails the start, and everything started so far is stopped.
func startAll(ctx context.Context, rec journeys.Recorder, dir string, launches []launch) (*supervisor, error) {
	sup := &supervisor{rec: rec, dir: dir, launches: launches}
	for _, l := range launches {
		p, err := sup.begin(ctx, dir, l)
		if err != nil {
			return nil, errors.Join(err, sup.close(ctx))
		}
		sup.procs = append(sup.procs, p)
	}
	return sup, nil
}

// close stops each process, latest first. It fails for a process that exited before close, exited uncleanly, or had to
// be killed once ctx ended. Once ctx has ended, every process still running is killed at once, so close records the
// first process it had to kill as the culprit, after every exit. Before that it records the shutdown phase each killed
// process was in, because the process's log goes with the world. A second close has nothing left to stop.
func (s *supervisor) close(ctx context.Context) error {
	var errs []error
	culprit := ""
	for _, p := range slices.Backward(s.procs) {
		early, err := p.stop(ctx)
		if early {
			err = errors.Join(fmt.Errorf("fixture: %s exited before close", p.name), err)
		}
		if culprit == "" && p.forced.Load() {
			culprit = p.name
		}
		errs = append(errs, err)
		if p.forced.Load() {
			errs = append(errs, s.recordDrain(p))
		}
	}
	s.procs = nil
	if culprit != "" {
		s.rec.Emit(journeys.Event{
			Source: fixtureSource, Kind: journeys.Cleanup, Name: culprit, Phase: "exit", Outcome: killed,
		})
	}
	return errors.Join(errs...)
}

// shutdownPhaseLine matches the line orreryd logs as each phase of its shutdown starts and ends. It is anchored to the
// line's start, so the same words inside another line's value do not match. Only the phase's name and step are recorded,
// and orreryd's own code names both.
var shutdownPhaseLine = regexp.MustCompile(
	`(?m)^time=\S+ level=INFO msg="shutdown phase" phase=(?:"([^"\\]+)"|([^"\s]+)) step=(start|done)\b`)

// recordDrain records the last shutdown phase the log of the killed process p names. A phase that only started is the
// one the process was killed in. A log that names none records nothing.
func (s *supervisor) recordDrain(p *proc) error {
	log, err := os.ReadFile(p.log.Name())
	if err != nil {
		return fmt.Errorf("fixture: read %s log: %w", p.name, err)
	}
	phases := shutdownPhaseLine.FindAllSubmatch(log, -1)
	if len(phases) == 0 {
		return nil
	}
	last := phases[len(phases)-1]
	s.rec.Emit(journeys.Event{
		Source: fixtureSource, Kind: journeys.Cleanup, Name: p.name, Phase: "drain",
		Outcome: fmt.Sprintf("%s%s %s", last[1], last[2], last[3]), Cause: p.startID,
	})
	return nil
}

// begin starts one launch and waits for its readiness. On failure, the launch leaves nothing running.
func (s *supervisor) begin(ctx context.Context, dir string, l launch) (*proc, error) {
	p, err := prepare(ctx, dir, l)
	if err != nil {
		return nil, err
	}
	p.startID = s.emit(p, "start", "")
	done, startErr := childproc.Start(p.cmd)
	if p.pipe != nil {
		// Only the child holds the write end now, so the output ends when the child and its descendants close it.
		if closeErr := p.pipe.Close(); closeErr != nil {
			err = fmt.Errorf("fixture: close %s output pipe: %w", l.name, closeErr)
		}
	}
	if startErr != nil {
		s.emit(p, "exit", "unstarted")
		return nil, errors.Join(fmt.Errorf("fixture: start %s: %w", l.name, startErr), err, p.abandon())
	}
	go s.reap(p, done)
	if err == nil {
		err = p.awaitReady(ctx)
	}
	if err != nil {
		_, stopErr := p.stop(ctx)
		return nil, errors.Join(err, stopErr)
	}
	if l.ready != (readiness{}) {
		s.emit(p, "ready", "")
	}
	return p, nil
}

func (s *supervisor) emit(p *proc, step, outcome string) string {
	return s.rec.Emit(
		journeys.Event{
			Source:  fixtureSource,
			Kind:    journeys.Process,
			Name:    p.name,
			Phase:   step,
			Outcome: outcome,
			Cause:   p.startID,
		},
	).ID
}

// reap waits for p's exit and records it.
func (s *supervisor) reap(p *proc, done <-chan error) {
	err := <-done
	if err != nil {
		p.waitErr = fmt.Errorf("fixture: %s: %w", p.name, err)
	}
	if p.pipe == nil {
		p.outErr = p.log.Close()
		close(p.output)
	}
	outcome := "exited"
	switch {
	// A process that exited cleanly as stop gave up on it was not killed.
	case err != nil && p.forced.Load():
		outcome = killed
	case err != nil:
		outcome = "failed"
	case p.signaled.Load():
		outcome = "stopped"
	}
	s.emit(p, "exit", outcome)
	close(p.exited)
}

// prepare opens a launch's log and its readiness source and builds its command, without starting it. The process runs
// in a process group of its own, is killed if the fixture dies, and is not bound to ctx.
func prepare(ctx context.Context, dir string, l launch) (*proc, error) {
	logPath := filepath.Clean(filepath.Join(dir, l.name+".log"))
	log, err := os.OpenFile(logPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("fixture: open %s log: %w", l.name, err)
	}
	// #nosec G204 -- the fixture runs only the world's own binaries, with arguments it builds itself.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), l.path, l.args...)
	cmd.Env, cmd.Dir, cmd.Stdout, cmd.Stderr = slices.Clone(l.env), l.dir, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	p := &proc{name: l.name, cmd: cmd, log: log, exited: make(chan struct{}), output: make(chan struct{})}
	switch {
	case l.ready.notify:
		err = p.listenNotify(ctx)
	case l.ready.line != "":
		err = p.watchOutput(l.ready.line)
	}
	if err != nil {
		return nil, errors.Join(err, log.Close())
	}
	return p, nil
}

// listenNotify gives the process a private abstract notify socket, so the address fits whatever the directory, and
// reads it until READY=1 arrives or the socket closes.
func (p *proc) listenNotify(ctx context.Context) error {
	addr := "@orrery-fixture-" + rand.Text()
	conn, err := (&net.ListenConfig{}).ListenPacket(ctx, "unixgram", addr)
	if err != nil {
		return fmt.Errorf("fixture: %s notify socket: %w", p.name, err)
	}
	p.notify, p.ready = conn, make(chan error, 1)
	p.cmd.Env = append(p.cmd.Env, "NOTIFY_SOCKET="+addr)
	go readNotify(conn, p.ready)
	return nil
}

// watchOutput sends the process's output through a pipe that drain copies to the log, watching for the ready line.
func (p *proc) watchOutput(prefix string) error {
	r, w, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("fixture: %s output pipe: %w", p.name, err)
	}
	p.pipe, p.ready = w, make(chan error, 1)
	p.cmd.Stdout, p.cmd.Stderr = w, w
	go p.drain(r, prefix)
	return nil
}

// readNotify sends nil on ready once a datagram carries READY=1, or the read error that ended the socket first.
func readNotify(conn net.PacketConn, ready chan<- error) {
	buf := make([]byte, notifyBuffer)
	for {
		n, _, err := conn.ReadFrom(buf)
		if err != nil {
			ready <- fmt.Errorf("notify socket: %w", err)
			return
		}
		if slices.Contains(strings.Split(string(buf[:n]), "\n"), notifyReady) {
			ready <- nil
			return
		}
	}
}

// drain copies the process's output to its log until every writer has closed it, and sends nil on ready at the first
// line that starts with prefix. It keeps reading after that, so the process never blocks on a full pipe. It owns the
// read end and the log, and closes both.
func (p *proc) drain(r *os.File, prefix string) {
	defer close(p.output)
	in := bufio.NewReader(r)
	lineStart, sent := true, false
	var readErr, writeErr error
	for {
		chunk, err := in.ReadSlice('\n')
		if !sent && lineStart && bytes.HasPrefix(chunk, []byte(prefix)) {
			p.ready <- nil
			sent = true
		}
		if writeErr == nil {
			_, writeErr = p.log.Write(chunk)
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			break
		}
		lineStart = err == nil
	}
	if !sent {
		p.ready <- errors.New("output ended before the ready line")
	}
	p.outErr = errors.Join(readErr, writeErr, r.Close(), p.log.Close())
}

// abandon releases what prepare opened for a process that did not start. A piped output ends on its own, since the
// pipe's last writer is closed, and drain closes the log.
func (p *proc) abandon() error {
	err := p.closeNotify()
	if p.pipe == nil {
		err = errors.Join(err, p.log.Close())
	}
	return err
}

// awaitReady waits until p is ready, exits, or ctx ends, then closes its notify socket.
func (p *proc) awaitReady(ctx context.Context) (err error) {
	defer func() { err = errors.Join(err, p.closeNotify()) }()
	if p.ready == nil {
		return nil
	}
	select {
	case err = <-p.ready:
		if err != nil {
			return fmt.Errorf("fixture: %s not ready: %w", p.name, err)
		}
		return nil
	case <-p.exited:
		return fmt.Errorf("fixture: %s exited before it was ready", p.name)
	case <-ctx.Done():
		return fmt.Errorf("fixture: wait for %s: %w", p.name, ctx.Err())
	}
}

func (p *proc) closeNotify() error {
	if p.notify == nil {
		return nil
	}
	conn := p.notify
	p.notify = nil
	if err := conn.Close(); err != nil {
		return fmt.Errorf("fixture: close %s notify socket: %w", p.name, err)
	}
	return nil
}

// stop ends p and reports whether it had already exited on its own. It sends SIGTERM and waits for the exit, killing
// the process once ctx ends, then kills whatever is left in its process group and waits for its output to end.
func (p *proc) stop(ctx context.Context) (bool, error) {
	early := done(p.exited)
	var errs []error
	if !early {
		errs = append(errs, p.terminate(ctx))
	}
	errs = append(errs, p.waitErr, p.killGroup())
	if !done(p.output) {
		select {
		case <-p.output:
		case <-ctx.Done():
			errs = append(errs, fmt.Errorf("fixture: %s output still open: %w", p.name, ctx.Err()))
			return early, errors.Join(errs...)
		}
	}
	return early, errors.Join(append(errs, p.outErr)...)
}

func (p *proc) terminate(ctx context.Context) error {
	p.signaled.Store(true)
	var errs []error
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		errs = append(errs, fmt.Errorf("fixture: signal %s: %w", p.name, err))
	}
	select {
	case <-p.exited:
	case <-ctx.Done():
		p.forced.Store(true)
		errs = append(errs, fmt.Errorf("fixture: %s did not stop: %w", p.name, ctx.Err()))
		if err := p.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			errs = append(errs, fmt.Errorf("fixture: kill %s: %w", p.name, err))
		}
		// SIGKILL cannot be caught or ignored, so the exit follows at once and reap records it.
		<-p.exited
	}
	return errors.Join(errs...)
}

// killGroup kills what remains of p's process group once p has exited. A group with no members left is already gone.
func (p *proc) killGroup() error {
	if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("fixture: kill what is left of %s: %w", p.name, err)
	}
	return nil
}

func done(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// Stop ends one named process and leaves the rest of the world live. The
// scenario controls orchestration from one goroutine, as it does for Close.
func (w *World) Stop(ctx context.Context, name string) error {
	s := w.sup
	for i, p := range s.procs {
		if p.name != name {
			continue
		}
		early, err := p.stop(ctx)
		s.procs = slices.Delete(s.procs, i, i+1)
		if early {
			return errors.Join(fmt.Errorf("fixture: %s exited before stop", name), err)
		}
		return err
	}
	return fmt.Errorf("fixture: %s is not running", name)
}

// Restart reuses the same executable, inputs and directories after Stop.
// Keep a distinct log for each generation.
func (w *World) Restart(ctx context.Context, name string) error {
	s := w.sup
	if slices.ContainsFunc(s.procs, func(p *proc) bool { return p.name == name }) {
		return fmt.Errorf("fixture: %s is already running", name)
	}
	for _, l := range s.launches {
		if l.name != name {
			continue
		}
		dir, err := os.MkdirTemp(s.dir, "restart-")
		if err != nil {
			return fmt.Errorf("fixture: new log directory: %w", err)
		}
		p, err := s.begin(ctx, dir, l)
		if err != nil {
			return err
		}
		s.procs = append(s.procs, p)
		return nil
	}
	return fmt.Errorf("fixture: unknown process %s", name)
}

// CrashDaemon interrupts publication without waiting for graceful shutdown,
// which drains active commands. Leave the independent holder and node live.
func (w *World) CrashDaemon() error {
	for i, p := range w.sup.procs {
		if p.name != "daemon" {
			continue
		}
		p.forced.Store(true)
		if err := p.cmd.Process.Kill(); err != nil {
			return fmt.Errorf("crash daemon: %w", err)
		}
		<-p.exited
		<-p.output
		w.sup.procs = slices.Delete(w.sup.procs, i, i+1)
		var exit *exec.ExitError
		if !errors.As(p.waitErr, &exit) {
			return errors.New("expected daemon to exit by signal")
		}
		status, ok := exit.ProcessState.Sys().(syscall.WaitStatus)
		if !ok || status.Signal() != syscall.SIGKILL {
			return fmt.Errorf("unexpected daemon exit: %w", p.waitErr)
		}
		return p.outErr
	}
	return errors.New("daemon is not running")
}
