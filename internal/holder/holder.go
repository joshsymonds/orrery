package holder

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/runinfo"
)

// ErrUndrained means the session dir holds an exit file from an earlier holder, so no new holder may start on the
// session until that exit is drained.
var ErrUndrained = errors.New("holder: session has an undrained exit file")

// socketMode is the mode of the holder's socket: only the holder's user may connect.
const socketMode os.FileMode = 0o600

// maxWriteIDBytes is the longest write id the holder accepts, in bytes. A write id is 1 to maxWriteIDBytes bytes.
const maxWriteIDBytes = 256

// dirCheckEvery is how often, on the holder's clock, a holder checks that its lock file is still the file at its path.
const dirCheckEvery = time.Second

// Config describes one holder: the session it serves and the child it runs.
type Config struct {
	// Dir is the session's holder directory, from SessionDir.
	Dir string
	// Session names the session. The holder's hello answer carries it.
	Session string
	// Child describes the child. Its Clock, when nil, takes Clock.
	Child ChildConfig
	// Spool sizes the child's stdout spool.
	Spool SpoolConfig
	// Clock supplies the holder's timers: the check of its directory every dirCheckEvery, and the child's, its stop's
	// grace and a gate's limit, when ChildConfig.Clock is nil. Nil takes SystemClock{}. No timer stops the child for want
	// of a controller: a controller that is gone may be an orreryd that an upgrade or an OOM is restarting, whose next
	// start re-adopts the holder or clears it. The check stops the child once the holder's directory is gone for good.
	Clock Clock
	// Logger receives the holder's diagnostics. Nil discards them.
	Logger *slog.Logger

	// version is the WireVersion the holder answers with. Zero takes WireVersion.
	version int
	// peerUID returns the uid of a connection's peer. Nil takes PeerUID.
	peerUID func(*net.UnixConn) (int, error)
	// memory reads the memory accounting of the scope the holder runs in. The zero value takes systemMemoryCap().
	memory memoryCap
	// gpu runs nvidia-smi for a gate's GPU samples. Nil takes execGPUCommand.
	gpu gpuCommand
	// procfs is the root of the procfs a gate's pulse reads its processes from. Empty takes procRoot.
	procfs string
	source string
}

// withDefaults returns cfg with each zero field set to its default.
func (cfg Config) withDefaults() Config {
	// The selection belongs only to the gate whose report path the controller
	// supplied. A nested holder may inherit an outer gate's environment.
	if cfg.Child.GateLimit > 0 && os.Getenv(runinfo.Env) == filepath.Join(cfg.Dir, runinfo.FileName) {
		cfg.source = os.Getenv(runinfo.SourceEnv)
	}
	if cfg.Clock == nil {
		cfg.Clock = SystemClock{}
	}
	if cfg.Child.Clock == nil {
		cfg.Child.Clock = cfg.Clock
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.version == 0 {
		cfg.version = WireVersion
	}
	if cfg.peerUID == nil {
		cfg.peerUID = PeerUID
	}
	if cfg.memory == (memoryCap{}) {
		cfg.memory = systemMemoryCap()
	}
	if cfg.gpu == nil {
		cfg.gpu = execGPUCommand
	}
	if cfg.procfs == "" {
		cfg.procfs = procRoot
	}
	return cfg
}

// Run serves the session in cfg.Dir until its child ends. It takes the session's lock, refuses to start while an exit
// file from an earlier holder is undrained, and serves the socket. A stop from a controller, the end of ctx, or the loss
// of cfg.Dir stops the child: with no controller attached the child runs on until one attaches or stops it, or until
// the session's lock file is no longer the one Run locked, which is when cfg.Dir, or a directory above it, was removed
// or replaced. When the child ends, Run writes the exit file, ends the attached controller's stream with the rest of
// the output and the exit record, answers the stops and releases what it took. A holder whose directory is no longer
// its own writes no exit file and leaves the socket's path alone, since either may be another holder's by then. Run
// returns the exit record. Once the lock is released a stopper may remove cfg.Dir with the exit file in it, so the
// caller takes the child's status from the returned record, not from the file. A refusal or failure before the child
// ran returns the zero Exit with its error.
func Run(ctx context.Context, cfg Config) (Exit, error) {
	cfg = cfg.withDefaults()
	if err := PrepareDir(cfg.Dir); err != nil {
		return Exit{}, fmt.Errorf("holder: %w", err)
	}
	lock, err := Lock(filepath.Join(cfg.Dir, LockName))
	if err != nil {
		return Exit{}, fmt.Errorf("session %s: %w", cfg.Session, err)
	}
	h, err := openHolder(cfg, lock)
	if err != nil {
		return Exit{}, errors.Join(err, lock.Close())
	}
	exit, err := h.run(ctx)
	return exit, errors.Join(err, lock.Close())
}

// openHolder takes what the holder serves with: the socket, the spool and the child. lock is the session's lock, which
// the caller holds and releases. A failure releases what openHolder took first. A child that cannot start, or whose
// pids record cannot be written, is recorded in the exit file, so the spool it leaves has one.
func openHolder(cfg Config, lock *os.File) (*holder, error) {
	exitPath := filepath.Join(cfg.Dir, ExitName)
	_, statErr := os.Lstat(exitPath)
	if statErr == nil {
		return nil, fmt.Errorf("%w: %s", ErrUndrained, exitPath)
	}
	if !errors.Is(statErr, fs.ErrNotExist) {
		return nil, fmt.Errorf("holder: inspect exit file: %w", statErr)
	}
	// The wire file names the version this holder speaks before it listens, so a controller that finds the lock held
	// reads the version from it.
	if err := writeWire(cfg.Dir, cfg.version); err != nil {
		return nil, err
	}
	sockPath, err := SocketPath(cfg.Dir)
	if err != nil {
		return nil, err
	}
	// The lock is held, so a socket file already here is left over from an earlier holder.
	if err = os.Remove(sockPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("holder: remove stale socket: %w", err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("holder: listen on %s: %w", sockPath, err)
	}
	if err = os.Chmod(sockPath, socketMode); err != nil {
		return nil, errors.Join(fmt.Errorf("holder: set socket mode: %w", err), listener.Close())
	}
	spool, err := NewSpool(cfg.Dir, cfg.Spool)
	if err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	// The scope's kills are counted from here, so only the kills of this child's run are reported.
	killsBefore, _ := cfg.memory.kills()
	var blocks scopeSnapshot
	if cfg.Child.GateLimit > 0 && cfg.source != runinfo.Forwarded {
		blocks = cfg.memory.blockSnapshot()
	}
	child, err := StartChild(cfg.Child, spool)
	if err == nil {
		err = recordChild(cfg.Dir, child)
	}
	if err != nil {
		exitErr := WriteExit(exitPath, Exit{Reason: ReasonExited, Code: -1, Stderr: err.Error()})
		return nil, errors.Join(err, exitErr, spool.Close(), listener.Close())
	}
	return &holder{
		cfg:          cfg,
		exitPath:     exitPath,
		lock:         lock,
		listener:     listener,
		spool:        spool,
		child:        child,
		killsBefore:  killsBefore,
		blocks:       blocks,
		ended:        make(chan struct{}),
		conns:        make(map[*conn]struct{}),
		stoppers:     make(map[*conn]struct{}),
		writeIDs:     make(map[string]struct{}),
		queued:       make(chan struct{}, 1),
		writesClosed: make(chan struct{}),
	}, nil
}

// holder is one running holder: the socket it serves, the spool and child it runs, and its connections.
type holder struct {
	cfg      Config
	exitPath string
	// lock is the session's lock file, which Run holds for the holder's life. While cfg.Dir's lock path names it, the
	// directory is this holder's.
	lock     *os.File
	listener *net.UnixListener
	spool    *Spool
	child    *Child
	// selfReported belongs to the live publisher until it joins at exit.
	selfReported bool
	// killsBefore is the scope's oom_kill count before the child started.
	killsBefore int
	blocks      scopeSnapshot

	// serving counts the accept loop and every connection goroutine.
	serving sync.WaitGroup

	mu sync.Mutex
	// conns holds every open connection.
	conns map[*conn]struct{}
	// stoppers holds the connections that sent stop. Each is answered with stopped once the exit file is written.
	stoppers map[*conn]struct{}
	// exited is set once the exit file is written. A stop that arrives after that is answered at once.
	exited bool
	// endReason is why the child is stopped: ReasonStopped for a stop from a controller or the end of the context. It is
	// empty while the child is not stopped by the holder.
	endReason string
	// ctl is the attached controller, or nil when none is attached.
	ctl *controller
	// ended closes once the child has ended and exit holds its record. Each stream then sends the rest of the output and
	// the exit frame.
	ended chan struct{}
	exit  Exit
	// streaming counts the streams to attached controllers, so the end path waits for each to finish.
	streaming sync.WaitGroup

	// written holds the ids of the writes recorded, in the order received, and writeIDs holds the same ids for lookup.
	// An id lives until the controller settles it.
	written  []string
	writeIDs map[string]struct{}
	// queue holds the writes recorded and not yet written to the child, in the order received. queued signals the
	// writer that queue grew. writesClosed closes once no connection can record another write.
	queue        []stdinWrite
	queued       chan struct{}
	writesClosed chan struct{}
	// delivering is held while one write is written to the child's stdin and answered. The end path takes it before the
	// exit frame goes out, so a child that reads a write and ends at once cannot end the stream before that write's
	// written answer, which would answer a delivered write with the stream's end.
	delivering sync.Mutex
}

// controller is the connection attached to the child's stdout stream. quit closes when the controller is replaced or
// drops, which ends its stream.
type controller struct {
	conn *conn
	quit chan struct{}
}

// stdinWrite is one write recorded for the child's stdin. Its answer goes to peer.
type stdinWrite struct {
	id   string
	data []byte
	peer *conn
}

// run serves connections, and watches the holder's directory, until the child ends. Then it writes the exit file, ends
// each stream with the rest of the output and the exit record, answers the stops, closes the connections, drains the
// writes and closes the spool, and returns the exit record with what those steps report. A directory that is no longer
// the holder's gets no exit file, and its socket's path is left as it is: the record goes to the attached controller
// and the caller only, with dirGoneLine added to its stderr.
func (h *holder) run(ctx context.Context) (Exit, error) {
	accepting := make(chan struct{})
	go func() {
		defer close(accepting)
		h.accept()
	}()
	writing := make(chan struct{})
	go func() {
		defer close(writing)
		h.writeStdin()
	}()
	watching := make(chan struct{})
	go func() {
		defer close(watching)
		h.watchDir()
	}()
	publishing := make(chan struct{})
	pulse := h.startPulse()
	// Bind asynchronous device samples to the original tree tracker before
	// the publisher can replace it with a runner's tracker.
	sampling, stopSampling := context.WithCancel(ctx)
	gpu := h.startGPU(sampling)
	go func() {
		defer close(publishing)
		h.publishLive(pulse, stopSampling)
	}()

	select {
	case <-h.child.Done():
	case <-ctx.Done():
		h.requestStop()
	}
	<-h.child.Done()
	stopSampling()
	<-watching
	// The last live write ends before the exit record is written, so no live write follows the record.
	<-publishing

	if pulse != nil && h.ownsDir() && h.useReports(pulse) {
		// Pick up a last or sub-second sample, including stop evidence.
		_, end, _ := h.child.proc.Execution()
		if err := pulse.take(h.child, end); err != nil {
			h.cfg.Logger.DebugContext(ctx, "holder: final pulse", "err", err)
		}
	}
	exit := h.withMemoryKills(h.child.Exit(h.exitReason()))
	exit = h.withGateCost(exit, gpu)
	var writeErr error
	if h.ownsDir() {
		writeErr = WriteExit(h.exitPath, exit)
	} else {
		exit.Stderr = withLine(exit.Stderr, dirGoneLine(h.cfg.Dir))
		// The socket's path may name another holder's socket by now, so the close leaves it.
		h.listener.SetUnlinkOnClose(false)
	}
	// Close stops the accept loop and removes the socket file, unless the directory is no longer the holder's.
	closeErr := h.listener.Close()
	<-accepting
	// A write the child received before it ended is answered before the exit frame ends its controller's stream.
	h.delivering.Lock()
	h.endStreams(exit)
	h.delivering.Unlock()
	if writeErr == nil {
		h.answerStops()
	}
	connErr := h.closeConns()
	h.serving.Wait()
	close(h.writesClosed)
	<-writing
	return exit, errors.Join(writeErr, closeErr, connErr, h.spool.Close())
}

// withMemoryKills returns exit with the processes the scope's memory cap killed while the child ran: their count in
// MemoryKills, and a line that names the cap and the count added to Stderr, so whoever reads the record sees why the
// child or a process it started ended. A holder that runs in no holder scope, or cannot read its scope's count, reports
// no kills.
func (h *holder) withMemoryKills(exit Exit) Exit {
	after, ok := h.cfg.memory.kills()
	if !ok || after <= h.killsBefore {
		return exit
	}
	exit.MemoryKills = after - h.killsBefore
	exit.Stderr = withLine(exit.Stderr, memoryCapLine(exit.MemoryKills, h.cfg.memory.limit()))
	return exit
}

// withGateCost returns exit with what the holder's scope cost the gate: Cost when the scope's files can be read, and
// otherwise CostUnread, saying why. Cost carries the GPU use that gpu, the channel startGPU returned, delivers once its
// sampler has ended; a nil gpu samples nothing. Cost also carries the longest stall of the gate's run when its pulse
// sampled one: the larger of the current stall and the longest earlier one. A holder with no gate limit records no cost.
func (h *holder) withGateCost(exit Exit, gpu <-chan *GPUUse) Exit {
	if !h.child.gate {
		return exit
	}
	if h.samplesTree() || h.cfg.source == runinfo.Forwarded {
		if gpu != nil {
			<-gpu
		}
		return h.executionExit(exit)
	}
	cost, unread := h.cfg.memory.cost()
	if unread != "" {
		exit.CostUnread = unread
		return exit
	}
	if h.child.pulse != nil {
		if stall, ok := h.child.pulse.longestStall(); ok {
			cost.LongestStallUsec = &stall
		}
	}
	if gpu != nil {
		cost.GPU = <-gpu
	}
	exit.Cost = &cost
	return exit
}

// startGPU starts the GPU sampler of a gate child whose holder runs in a scope. The sampler takes a sample each
// gpuSampleEvery on the holder's clock, until ctx ends, and sends the GPU use it measured on the channel it returns,
// once it has ended. It returns nil for a child that is no gate, and for a holder that runs in no scope, since nothing
// is sampled then.
func (h *holder) startGPU(ctx context.Context) <-chan *GPUUse {
	if h.cfg.source == runinfo.Forwarded {
		return nil
	}
	if h.samplesTree() && h.child.gate {
		done := make(chan *GPUUse)
		tracker := h.child.pulse
		go func() { defer close(done); h.watchDevices(ctx, tracker) }()
		return done
	}
	if !h.child.gate {
		return nil
	}
	scope, ok := h.cfg.memory.dir()
	if !ok {
		return nil
	}
	clock := h.cfg.Clock
	sampler := gpuSampler{run: h.cfg.gpu, scope: scope, interval: gpuSampleEvery, logger: h.cfg.Logger}
	measured := make(chan *GPUUse, 1)
	go func() {
		measured <- sampler.watch(ctx, func() <-chan time.Time { return clock.After(gpuSampleEvery) })
	}()
	return measured
}

// withLine returns stderr with line added as its last line, after a newline when stderr does not end in one.
func withLine(stderr, line string) string {
	if stderr != "" && !strings.HasSuffix(stderr, "\n") {
		stderr += "\n"
	}
	return stderr + line
}

// watchDir checks every dirCheckEvery on the holder's clock that the holder's directory is still its own, until the
// child ends. Once it is not, the directory is gone for good: no controller can find the holder through it, attach to
// it, stop it or read its end. watchDir then stops the child as a stop from a controller does, and returns.
func (h *holder) watchDir() {
	for {
		select {
		case <-h.child.Done():
			return
		case <-h.cfg.Clock.After(dirCheckEvery):
		}
		if !h.ownsDir() {
			h.cfg.Logger.Warn("holder: directory removed or replaced; stopping the child", "dir", h.cfg.Dir)
			h.requestStop()
			return
		}
	}
}

// startPulse readies the pulse of a gate child: the sampling publishLive takes each tick. It reads the samples the
// child's runner reports and, for a holder with a scope of its own, samples that scope until a sample is read. A
// holder with a scope starts the child's pulse tracker here. A holder with no scope starts it once a sample is read,
// so it publishes no pulse before then. It returns nil for a child that is no gate.
func (h *holder) startPulse() *pulseSampling {
	if !h.child.gate {
		return nil
	}
	pulse := &pulseSampling{
		report: pulseReport{path: filepath.Join(h.cfg.Dir, PulseFileName)},
		logger: h.cfg.Logger,
	}
	if h.cfg.source == runinfo.Forwarded {
		return pulse
	}
	if h.samplesTree() {
		scope, _ := h.cfg.memory.dir()
		h.child.pulse = &pulseTracker{}
		pulse.scope = &pulseSampler{
			tree:   true,
			procfs: h.cfg.procfs,
			scope:  scope,
			self:   os.Getpid(),
			child:  h.child.Pid(),
		}
		return pulse
	}
	if scope, ok := h.cfg.memory.dir(); ok {
		h.child.pulse = &pulseTracker{}
		pulse.scope = &pulseSampler{procfs: h.cfg.procfs, scope: scope, self: os.Getpid(), child: h.child.Pid()}
	}
	return pulse
}

func (h *holder) samplesTree() bool {
	return h.cfg.source == runinfo.Direct || h.cfg.source == runinfo.Unplaced
}

// Only unplaced gates can declare a runner themselves. Discard the entire
// provisional tree at the first report file, not the first successful parse:
// a waiting, malformed or interrupted report must not price the transport.
func (h *holder) useReports(pulse *pulseSampling) bool {
	if h.cfg.source != runinfo.Unplaced || h.selfReported {
		return h.cfg.source == runinfo.Forwarded || h.selfReported
	}
	for _, path := range []string{pulse.report.path, filepath.Join(h.cfg.Dir, runinfo.FileName)} {
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			h.cfg.Logger.Warn("holder: check runner report", "err", err)
		}
		h.selfReported = true
		pulse.scope = nil
		h.child.pulse = nil
		return true
	}
	return false
}

// publishLive writes a running gate child's output to LiveFileName in the holder's directory once each liveEvery on
// the holder's clock, until the child ends. Each tick first takes the child's pulse sample, which pulse gives, so the
// write carries the sample of its own tick. A write is made, and a pulse sample taken, only while the directory is the
// holder's own: a directory that is gone or replaced never gets this holder's file, nor a pulse read from another
// holder's. A failed sample or write is logged, and the child runs on. A child that is no gate publishes nothing.
func (h *holder) publishLive(pulse *pulseSampling, stopDevices context.CancelFunc) {
	if !h.child.gate {
		return
	}
	for {
		select {
		case <-h.child.Done():
			return
		case at := <-h.cfg.Clock.After(liveEvery):
			select {
			case <-h.child.Done():
				return
			default:
			}
			if !h.ownsDir() {
				continue
			}
			if pulse.scope != nil && h.useReports(pulse) {
				stopDevices()
			}
			if err := pulse.take(h.child, at); err != nil {
				h.cfg.Logger.Debug("holder: sample pulse", "err", err)
			}
			if err := writeLive(h.cfg.Dir, h.child.live(at)); err != nil {
				h.cfg.Logger.Warn("holder: write live output", "dir", h.cfg.Dir, "err", err)
			}
		}
	}
}

// ownsDir reports whether the holder's directory is still its own: its lock file's path still names the file the
// holder locked. A lock file removed, or a directory removed or replaced, with the holder's directory or any directory
// above it, leaves the path naming no file or another one. A path that cannot be checked for another reason, such as a
// permission error, is logged and reported as owned, so only a missing or different lock file stops the child.
func (h *holder) ownsDir() bool {
	named, err := namesLock(filepath.Join(h.cfg.Dir, LockName), h.lock)
	if err != nil {
		h.cfg.Logger.Warn("holder: check the holder's directory", "dir", h.cfg.Dir, "err", err)
		return true
	}
	return named
}

// dirGoneLine is the stderr line of the exit record of a holder whose directory dir was removed or replaced.
func dirGoneLine(dir string) string {
	return fmt.Sprintf("orrery holder: the holder's directory %s was removed or replaced", dir)
}

// accept serves each connection the listener takes, until the listener closes.
func (h *holder) accept() {
	for {
		unixConn, err := h.listener.AcceptUnix()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				h.cfg.Logger.Error("holder: accept", "err", err)
			}
			return
		}
		peer := &conn{unix: unixConn}
		h.mu.Lock()
		h.conns[peer] = struct{}{}
		h.mu.Unlock()
		h.serving.Add(1)
		go h.serve(peer)
	}
}

// serve runs one connection. A peer of another user is closed with no frame. The first frame must be hello, which is
// answered; any other first frame closes the connection. After hello, stop stops the child, attach makes the
// connection the controller, ack trims the spool for the controller, and write records a stdin write from the
// controller. A refused attach, ack or write, and any other frame, gets an error frame and closes the connection.
func (h *holder) serve(peer *conn) {
	defer h.serving.Done()
	defer h.drop(peer)
	if !h.admit(peer) {
		return
	}
	frames := NewFrameReader(peer.unix)
	if !h.greet(peer, frames) {
		return
	}
	for {
		frame, err := frames.Read()
		if err != nil {
			return
		}
		switch frame.Type {
		case TypeStop:
			h.stop(peer)
		case TypeAttach:
			if !h.attach(peer, frame.ReplayFrom) {
				return
			}
		case TypeAck:
			if !h.ack(peer, frame) {
				return
			}
		case TypeWrite:
			if !h.write(peer, frame) {
				return
			}
		default:
			h.reject(peer, frame.Type)
			return
		}
	}
}

// admit reports whether the peer is this holder's own user. A peer whose uid cannot be read is refused too.
func (h *holder) admit(peer *conn) bool {
	uid, err := h.cfg.peerUID(peer.unix)
	if err != nil {
		h.cfg.Logger.Warn("holder: read peer uid", "err", err)
		return false
	}
	if uid != os.Getuid() {
		h.cfg.Logger.Warn("holder: refused a peer of another user", "uid", uid)
		return false
	}
	return true
}

// greet reads the first frame, which must be hello, and answers it. It reports whether the connection goes on.
func (h *holder) greet(peer *conn, frames *FrameReader) bool {
	first, err := frames.Read()
	if err != nil || first.Type != TypeHello {
		return false
	}
	if err = peer.write(Frame{Type: TypeHello, Version: h.cfg.version, Session: h.cfg.Session}); err != nil {
		h.cfg.Logger.Warn("holder: answer hello", "err", err)
		return false
	}
	return true
}

// reject answers a frame the holder does not serve with an error frame. The caller then closes the connection.
func (h *holder) reject(peer *conn, frameType string) {
	h.refuse(peer, fmt.Sprintf("holder: unexpected %q frame", frameType))
}

// refuse answers peer with an error frame carrying message. The caller then closes the connection.
func (h *holder) refuse(peer *conn, message string) {
	if err := peer.write(Frame{Type: TypeError, Message: message}); err != nil {
		h.cfg.Logger.Warn("holder: answer with error", "err", err)
	}
}

// stop handles a stop frame from peer. Before the exit file is written, peer is recorded to be answered with stopped,
// and the child is stopped. After it, peer is answered at once.
func (h *holder) stop(peer *conn) {
	h.mu.Lock()
	exited := h.exited
	if !exited {
		h.stoppers[peer] = struct{}{}
	}
	h.mu.Unlock()
	if exited {
		h.answerStopped(peer)
		return
	}
	h.requestStop()
}

// requestStop records a stop as the child's end reason, unless an earlier reason holds, and stops the child. Child.Stop
// is idempotent.
func (h *holder) requestStop() {
	h.mu.Lock()
	if h.endReason == "" {
		h.endReason = ReasonStopped
	}
	h.mu.Unlock()
	h.child.Stop()
}

// exitReason returns the reason the child ended: the end reason the holder set, or ReasonExited when it set none.
func (h *holder) exitReason() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.endReason == "" {
		return ReasonExited
	}
	return h.endReason
}

// answerStops marks the exit file written and sends stopped to every connection that sent stop.
func (h *holder) answerStops() {
	h.mu.Lock()
	h.exited = true
	stoppers := slices.Collect(maps.Keys(h.stoppers))
	h.mu.Unlock()
	for _, peer := range stoppers {
		h.answerStopped(peer)
	}
}

// answerStopped sends stopped to peer. A failed write is logged, not returned, because the peer may already have gone.
func (h *holder) answerStopped(peer *conn) {
	if err := peer.write(Frame{Type: TypeStopped}); err != nil {
		h.cfg.Logger.Warn("holder: answer stop", "err", err)
	}
}

// attach makes peer the controller and starts its stream from replayFrom. The new stream replaces the attached
// controller, whose connection closes. The attached frame lists the write ids recorded and not yet settled, and the
// spool's consumed and replay-from offsets, so the controller acks at or above them. An attach the spool cannot serve
// gets an error frame and closes the connection, and the current controller stays. It reports whether the connection
// goes on.
func (h *holder) attach(peer *conn, replayFrom int64) bool {
	h.mu.Lock()
	if h.ctl != nil && h.ctl.conn == peer {
		h.mu.Unlock()
		h.refuse(peer, "holder: this connection is already attached")
		return false
	}
	select {
	case <-h.ended:
		h.mu.Unlock()
		h.refuse(peer, "holder: the child has ended")
		return false
	default:
	}
	start, end := h.spool.Start(), h.spool.End()
	consumed, floor := h.spool.Consumed(), h.spool.ReplayFrom()
	if replayFrom < start || replayFrom > end {
		h.mu.Unlock()
		h.refuse(peer, fmt.Sprintf("holder: attach at offset %d: retained output is [%d, %d)", replayFrom, start, end))
		return false
	}
	prev := h.ctl
	ctl := &controller{conn: peer, quit: make(chan struct{})}
	h.ctl = ctl
	if prev != nil {
		close(prev.quit)
	}
	h.streaming.Add(1)
	attached := Frame{
		Type: TypeAttached, Start: start, End: end, Consumed: consumed, ReplayFrom: floor,
		Written: slices.Clone(h.written),
	}
	h.mu.Unlock()
	if prev != nil {
		h.drop(prev.conn)
	}
	go h.stream(ctl, attached, replayFrom)
	return true
}

// write handles a write frame from peer. Only the attached controller may write, with an id of 1 to maxWriteIDBytes
// bytes; any other write gets an error frame and closes the connection. An id not yet recorded is recorded at once and
// its data queued for the child's stdin, so a repeat that arrives while it waits is a duplicate too. A recorded id is
// answered as a duplicate and nothing is written. It reports whether the connection goes on.
func (h *holder) write(peer *conn, frame Frame) bool {
	h.mu.Lock()
	if h.ctl == nil || h.ctl.conn != peer {
		h.mu.Unlock()
		h.refuse(peer, "holder: write from a connection that is not attached")
		return false
	}
	if n := len(frame.ID); n == 0 || n > maxWriteIDBytes {
		h.mu.Unlock()
		h.refuse(peer, fmt.Sprintf("holder: write id is %d bytes, want 1 to %d", n, maxWriteIDBytes))
		return false
	}
	_, seen := h.writeIDs[frame.ID]
	if !seen {
		h.writeIDs[frame.ID] = struct{}{}
		h.written = append(h.written, frame.ID)
		h.queue = append(h.queue, stdinWrite{id: frame.ID, data: frame.Data, peer: peer})
	}
	h.mu.Unlock()
	if seen {
		if err := peer.write(Frame{Type: TypeWritten, ID: frame.ID, Duplicate: true}); err != nil {
			h.cfg.Logger.Warn("holder: answer duplicate write", "err", err)
			return false
		}
		return true
	}
	select {
	case h.queued <- struct{}{}:
	default:
	}
	return true
}

// writeStdin writes the recorded writes to the child's stdin in the order they were recorded, and answers each. A
// write the pipe holds up holds up only the writes behind it, not the connections. Once writesClosed closes, it writes
// what is still queued and returns.
func (h *holder) writeStdin() {
	for {
		h.mu.Lock()
		if len(h.queue) > 0 {
			next := h.queue[0]
			h.queue = h.queue[1:]
			h.mu.Unlock()
			h.deliver(next)
			continue
		}
		h.mu.Unlock()
		select {
		case <-h.queued:
		case <-h.writesClosed:
			h.mu.Lock()
			drained := len(h.queue) == 0
			h.mu.Unlock()
			if drained {
				return
			}
		}
	}
}

// deliver writes one recorded write to the child's stdin and answers its peer: written once the data is written, or an
// error frame when the child's stdin refuses it. The connection stays open either way. It holds delivering throughout,
// so the answer reaches the peer before any exit frame.
func (h *holder) deliver(recorded stdinWrite) {
	h.delivering.Lock()
	defer h.delivering.Unlock()
	answer := Frame{Type: TypeWritten, ID: recorded.id}
	if err := h.child.Write(recorded.data); err != nil {
		answer = Frame{Type: TypeError, ID: recorded.id, Message: err.Error()}
	}
	if err := recorded.peer.write(answer); err != nil {
		h.cfg.Logger.Warn("holder: answer write", "err", err)
	}
}

// ack trims the spool to the attached controller's consumed and replay-from offsets, and forgets the writes it settled.
// An ack from any other connection, or one the spool refuses, gets an error frame and closes the connection, and
// forgets nothing. It reports whether the connection goes on.
func (h *holder) ack(peer *conn, frame Frame) bool {
	h.mu.Lock()
	var err error
	if h.ctl == nil || h.ctl.conn != peer {
		err = errors.New("connection is not attached")
	} else {
		err = h.spool.Ack(frame.Consumed, frame.ReplayFrom)
	}
	if err == nil {
		h.forget(frame.Settled)
	}
	h.mu.Unlock()
	if err != nil {
		h.refuse(peer, fmt.Sprintf("holder: ack: %v", err))
		return false
	}
	return true
}

// forget drops the settled write ids from the id set and from the written list, so an attach no longer reports them and
// a write under one is applied again. The caller holds h.mu. An id that is not recorded is skipped.
func (h *holder) forget(settled []string) {
	if len(settled) == 0 {
		return
	}
	gone := make(map[string]struct{}, len(settled))
	for _, id := range settled {
		gone[id] = struct{}{}
		delete(h.writeIDs, id)
	}
	h.written = slices.DeleteFunc(h.written, func(id string) bool {
		_, ok := gone[id]
		return ok
	})
}

// stream serves ctl's stream. A failure gets an error frame and detaches the controller, unless the controller was
// already replaced or dropped, which ends the stream on its own.
func (h *holder) stream(ctl *controller, attached Frame, replayFrom int64) {
	defer h.streaming.Done()
	err := h.streamTo(ctl, attached, replayFrom)
	if err == nil {
		return
	}
	select {
	case <-ctl.quit:
		return
	default:
	}
	h.cfg.Logger.Warn("holder: stream to controller", "err", err)
	h.refuse(ctl.conn, err.Error())
	h.drop(ctl.conn)
}

// streamTo writes attached, then the stdout from replayFrom: from the spool while it holds bytes past the last frame,
// then live as the child writes more. Once the child has ended it writes the rest and the exit frame. It returns nil
// when ctl is replaced or dropped.
func (h *holder) streamTo(ctl *controller, attached Frame, replayFrom int64) error {
	if err := ctl.conn.write(attached); err != nil {
		return err
	}
	buf := make([]byte, ChunkBytes)
	off := replayFrom
	for {
		// Changed is taken before End, so an append between the two is never missed.
		changed := h.spool.Changed()
		end := h.spool.End()
		if off < end {
			count, readErr := h.spool.ReadAt(buf[:min(end-off, ChunkBytes)], off)
			if readErr != nil {
				return readErr
			}
			out := Frame{Type: TypeOut, Offset: off, Data: buf[:count]}
			off += int64(count)
			if writeErr := ctl.conn.write(out); writeErr != nil {
				return writeErr
			}
			continue
		}
		select {
		case <-ctl.quit:
			return nil
		case <-changed:
		case <-h.ended:
			if off == h.spool.End() {
				exit := h.exit
				return ctl.conn.write(Frame{Type: TypeExit, Exit: &exit})
			}
		}
	}
}

// endStreams records the child's exit record and closes ended, so each stream sends the rest of the output and the
// exit frame. It returns once every stream has finished.
func (h *holder) endStreams(exit Exit) {
	h.mu.Lock()
	h.exit = exit
	close(h.ended)
	h.mu.Unlock()
	h.streaming.Wait()
}

// drop forgets peer and closes it. A peer that is the attached controller detaches, which ends its stream and leaves
// the child running with no controller.
func (h *holder) drop(peer *conn) {
	h.mu.Lock()
	delete(h.conns, peer)
	if h.ctl != nil && h.ctl.conn == peer {
		close(h.ctl.quit)
		h.ctl = nil
	}
	h.mu.Unlock()
	if err := peer.close(); err != nil {
		h.cfg.Logger.Warn("holder: close connection", "err", err)
	}
}

// closeConns closes every open connection, so each serve goroutine ends.
func (h *holder) closeConns() error {
	h.mu.Lock()
	open := slices.Collect(maps.Keys(h.conns))
	h.mu.Unlock()
	var err error
	for _, peer := range open {
		err = errors.Join(err, peer.close())
	}
	return err
}

// conn is one accepted connection. Writes to it come from more than one goroutine, so each write holds writeMu.
type conn struct {
	unix      *net.UnixConn
	writeMu   sync.Mutex
	closeOnce sync.Once
}

// write sends one frame to the peer.
func (c *conn) write(frame Frame) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return WriteFrame(c.unix, frame)
}

// close closes the connection. Only the first call closes it, so later calls return nil.
func (c *conn) close() error {
	var err error
	c.closeOnce.Do(func() {
		if closeErr := c.unix.Close(); closeErr != nil {
			err = fmt.Errorf("holder: close connection: %w", closeErr)
		}
	})
	return err
}

// executionExit runs only after the publishers have joined. Never fill a
// forwarded sample's holes with local time, scope totals or helper output.
func (h *holder) executionExit(exit Exit) Exit {
	if h.cfg.source == runinfo.Forwarded || h.selfReported {
		exit.Cost = h.forwardedCost()
	} else if tracker := h.child.pulse; tracker != nil {
		start, end, state := h.child.proc.Execution()
		tracker.flushDevices()
		readings := tracker.window.finish(start, end, state)
		readings.Scope.Source = runinfo.Direct
		h.blocks.finish(h.cfg.memory, readings)
		if scope, ok := h.cfg.memory.dir(); ok {
			if held, known := readHeldUsec(filepath.Join(scope, "cpu.pressure")); known {
				readings.Progress.HeldUsec = &held
			}
		}
		output := exit.StdoutBytes + exit.StderrBytes
		readings.Progress.OutputBytes = &output
		exit.Cost = executionCost(readings)
	}
	if exit.Cost == nil {
		exit.CostUnread = "no destination execution report"
	}
	return exit
}

func (h *holder) forwardedCost() *GateCost {
	tracker := h.child.pulse
	if tracker == nil {
		tracker = &pulseTracker{}
	}
	var info runinfo.Info
	if h.ownsDir() {
		// The controller may clear a stopped holder before reading its run-info.
		info = h.reportedInfo()
		if info.Execution != nil {
			tracker.window.complete(info.Execution)
		}
	}
	stall, measured := tracker.longestStall()
	if tracker.window.readings == nil {
		// An unplaced grant cannot tell the controller that an exit's
		// scalar pair is absent. Send a real pair or optional progress,
		// never a stall beside two invented zero counters.
		if h.selfReported && info.HasCost {
			return reportedScalarCost(info, stall, measured)
		}
		if !measured {
			return nil
		}
		if !h.selfReported {
			return &GateCost{LongestStallUsec: &stall}
		}
	}
	readings := tracker.window.finish(time.Time{}, time.Time{}, nil)
	readings.Scope.Source = runinfo.Forwarded
	if readings.Progress.LongestStallUsec == nil && measured {
		readings.Progress.LongestStallUsec = &stall
	}
	return executionCost(readings)
}

func executionCost(readings *fleetv1.FleetReadings) *GateCost {
	return &GateCost{
		Execution:        readings,
		CPUUsec:          readings.GetCpuUsec(),
		PeakBytes:        readings.Actual.GetRamBytes(),
		HeldUsec:         readings.Progress.HeldUsec,
		LongestStallUsec: readings.Progress.LongestStallUsec,
		GPU:              executionGPU(readings),
	}
}

func executionGPU(readings *fleetv1.FleetReadings) *GPUUse {
	var gpuTime *int64
	for _, device := range readings.Devices {
		if device.GpuUsec != nil {
			if gpuTime == nil {
				gpuTime = new(int64)
			}
			*gpuTime += *device.GpuUsec
		}
	}
	if gpuTime != nil && readings.Actual.VramBytes != nil {
		return &GPUUse{GPUUsec: *gpuTime, PeakVRAMBytes: *readings.Actual.VramBytes}
	}
	return nil
}

func reportedScalarCost(info runinfo.Info, stall int64, measured bool) *GateCost {
	cost := &GateCost{CPUUsec: info.CPUUsec, PeakBytes: info.PeakBytes, HeldUsec: info.HeldUsec}
	if measured {
		cost.LongestStallUsec = &stall
	}
	if info.HasGPU {
		cost.GPU = &GPUUse{GPUUsec: info.GPUUsec, PeakVRAMBytes: info.PeakVRAMBytes}
	}
	return cost
}

func (h *holder) reportedInfo() runinfo.Info {
	path := filepath.Join(h.cfg.Dir, runinfo.FileName)
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return runinfo.Info{}
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			h.cfg.Logger.Debug("holder: destination report", "err", err)
		}
		return runinfo.Info{}
	}
	info, err := runinfo.Parse(data)
	if err != nil {
		h.cfg.Logger.Debug("holder: destination report", "err", err)
		return runinfo.Info{}
	}
	return info
}
