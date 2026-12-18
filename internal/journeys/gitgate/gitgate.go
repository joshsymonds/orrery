// Package gitgate holds the engine's real proof inspections at the Git boundary of a private journey world. The suite
// installs the test binary as git ahead of the real git on the world's PATH. Main holds each proof inspection on a
// socket served by a Gate until the scenario releases it, then every call runs the next real git on PATH.
package gitgate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/journeys"
)

// Socket is where Main reaches the gate inside the private world.
const Socket = "/work/gitgate.sock"

// name is the Source and Name of the gate's Barrier events. Phase hold records a held inspection, release the
// release, and leave an inspection that ended while held.
const (
	name         = "gitgate"
	phaseHold    = "hold"
	phaseRelease = "release"
	phaseLeave   = "leave"
)

// Main runs as git. A proof inspection, git rev-parse --verify <candidate>^{tree} with GIT_NO_REPLACE_OBJECTS=1 as
// internal/enginehost/proofcontext.go resolves a candidate's tree, first waits at Socket until the gate releases it. It
// fails without running git when the gate is unreachable, abandons it or ctx ends. Every call then execs the next git
// on PATH that is not this binary, so Main returns only on failure.
func Main(ctx context.Context, args []string) error {
	if inspection(args) {
		if err := await(ctx, Socket); err != nil {
			return err
		}
	}
	git, err := nextGit()
	if err != nil {
		return err
	}
	err = unix.Exec(git, append([]string{git}, args...), os.Environ())
	return fmt.Errorf("gitgate: exec %s: %w", git, err)
}

// inspection reports whether args, after git's leading -C and -c options, are the proof context's tree inspection.
func inspection(args []string) bool {
	if os.Getenv("GIT_NO_REPLACE_OBJECTS") != "1" {
		return false
	}
	for len(args) > 1 && (args[0] == "-C" || args[0] == "-c") {
		args = args[2:]
	}
	last := len(args) - 1
	return last >= 0 && slices.Equal(args[:last], []string{"rev-parse", "--verify"}) &&
		strings.HasSuffix(args[last], "^{tree}")
}

// await connects to the gate at socket and waits for its release byte. A closed connection without the byte is an
// abandoned hold.
func await(ctx context.Context, socket string) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return fmt.Errorf("gitgate: reach the gate at %s: %w", socket, err)
	}
	read := make(chan error, 1)
	go func() {
		var b [1]byte
		_, readErr := io.ReadFull(conn, b[:])
		read <- readErr
	}()
	var held error
	select {
	case readErr := <-read:
		if readErr != nil {
			held = fmt.Errorf("gitgate: abandoned at %s: %w", socket, readErr)
		}
	case <-ctx.Done():
		held = fmt.Errorf("gitgate: held at %s: %w", socket, ctx.Err())
	}
	// Closing also ends the read above when ctx ended first; its result goes to the buffered channel.
	if err = conn.Close(); err != nil {
		return errors.Join(held, fmt.Errorf("gitgate: close %s: %w", socket, err))
	}
	return held
}

// nextGit returns the first executable git on PATH that is not this binary. Relative PATH entries are skipped, as
// os/exec refuses them.
func nextGit() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("gitgate: find this binary: %w", err)
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		git, lookupErr := exec.LookPath(filepath.Join(dir, "git"))
		if lookupErr != nil {
			continue
		}
		// A directory without an executable git is not a candidate; the search moves on as a PATH lookup does.
		resolved, statErr := filepath.EvalSymlinks(git)
		if statErr == nil && resolved != self {
			return git, nil
		}
	}
	return "", fmt.Errorf("gitgate: no git on PATH other than %s", self)
}

// Gate holds the inspections that connect to its socket until Release, recording each hold, leave and the release as
// Barrier events. Calls arriving after the release pass straight through. Close, or the end of Serve's ctx, abandons
// held calls without releasing them.
type Gate struct {
	listener *net.UnixListener
	rec      journeys.Recorder
	stop     func() bool
	done     sync.WaitGroup
	once     sync.Once
	closeErr error

	mu       sync.Mutex
	held     map[*net.UnixConn]int // the peer pid of each held connection
	changed  chan struct{}         // closed and replaced on every change Arrivals waits on
	released bool
	closed   bool
	err      error // failures of accepting and of held connections
}

// Serve listens on socket and holds the inspections that reach it until Release. Close stops it; so does the end of
// ctx.
func Serve(ctx context.Context, socket string, rec journeys.Recorder) (*Gate, error) {
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("gitgate: listen on %s: %w", socket, err)
	}
	g := &Gate{listener: listener, rec: rec, held: map[*net.UnixConn]int{}, changed: make(chan struct{})}
	g.done.Add(1)
	go g.accept()
	g.stop = context.AfterFunc(ctx, g.shutdown)
	return g, nil
}

// Arrivals waits until n distinct processes are held at the gate. An unmet barrier returns ctx's error with how many
// were held; a closed, released or failed gate returns at once.
func (g *Gate) Arrivals(ctx context.Context, n int) error {
	for {
		g.mu.Lock()
		count, changed, closed, released, err := g.inFlight(), g.changed, g.closed, g.released, g.err
		g.mu.Unlock()
		switch {
		case closed:
			return fmt.Errorf("gitgate: closed with %d of %d git inspections held", count, n)
		case released:
			return fmt.Errorf("gitgate: released before %d git inspections were held", n)
		case err != nil:
			return fmt.Errorf("gitgate: failed with %d of %d git inspections held: %w", count, n, err)
		case count >= n:
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return fmt.Errorf("gitgate: %d of %d git inspections held: %w", count, n, ctx.Err())
		}
	}
}

// Release lets every held and later call through. Only the first call records a release; after Close it does nothing.
func (g *Gate) Release() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.released || g.closed {
		return
	}
	g.released = true
	g.emit(phaseRelease)
	for conn := range g.held {
		g.err = errors.Join(g.err, pass(conn))
	}
	clear(g.held)
	g.wake()
}

// Close stops accepting, abandons held calls, removes the socket and waits for the gate's goroutines. It reports any
// failure the gate met. Later calls return the same result.
func (g *Gate) Close() error {
	g.stop()
	g.shutdown()
	return g.closeErr
}

func (g *Gate) shutdown() {
	g.once.Do(func() {
		g.mu.Lock()
		g.closed = true
		abandoned := make([]*net.UnixConn, 0, len(g.held))
		for conn := range g.held {
			abandoned = append(abandoned, conn)
		}
		clear(g.held)
		g.wake()
		g.mu.Unlock()
		// Closing a listener made by net.ListenUnix also removes its socket.
		err := g.listener.Close()
		for _, conn := range abandoned {
			err = errors.Join(err, conn.Close())
		}
		g.done.Wait()
		g.mu.Lock()
		err = errors.Join(err, g.err)
		g.mu.Unlock()
		if err != nil {
			g.closeErr = fmt.Errorf("gitgate: close: %w", err)
		}
	})
}

func (g *Gate) accept() {
	defer g.done.Done()
	for {
		conn, err := g.listener.AcceptUnix()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				g.fail(fmt.Errorf("gitgate: accept: %w", err))
			}
			return
		}
		g.done.Add(1)
		go g.serve(conn)
	}
}

// serve holds conn until the gate releases or closes it, or its process leaves. Whoever removes conn from held
// closes it.
func (g *Gate) serve(conn *net.UnixConn) {
	defer g.done.Done()
	_, pid, err := holder.PeerCredentials(conn)
	if err != nil {
		g.fail(errors.Join(fmt.Errorf("gitgate: %w", err), conn.Close()))
		return
	}
	g.mu.Lock()
	switch {
	case g.closed:
		g.mu.Unlock()
		g.fail(conn.Close())
		return
	case g.released:
		g.mu.Unlock()
		g.fail(pass(conn))
		return
	}
	g.held[conn] = pid
	g.emit(phaseHold)
	g.wake()
	g.mu.Unlock()
	// A held process never writes, so the read ends when it leaves or the gate closes conn.
	var b [1]byte
	_, readErr := conn.Read(b[:])
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.held[conn]; !ok {
		return
	}
	delete(g.held, conn)
	g.emit(phaseLeave)
	g.wake()
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		g.err = errors.Join(g.err, fmt.Errorf("gitgate: held connection: %w", readErr))
	}
	g.err = errors.Join(g.err, conn.Close())
}

func (g *Gate) fail(err error) {
	if err == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.err = errors.Join(g.err, err)
	g.wake()
}

// inFlight counts the distinct processes held. The caller holds g.mu.
func (g *Gate) inFlight() int {
	pids := make(map[int]struct{}, len(g.held))
	for _, pid := range g.held {
		pids[pid] = struct{}{}
	}
	return len(pids)
}

// emit records a Barrier event. The caller holds g.mu, so events follow the gate's own order.
func (g *Gate) emit(phase string) {
	g.rec.Emit(journeys.Event{Source: name, Kind: journeys.Barrier, Name: name, Phase: phase})
}

// wake ends the current waits of Arrivals. The caller holds g.mu.
func (g *Gate) wake() {
	close(g.changed)
	g.changed = make(chan struct{})
}

// pass releases one connection: the byte lets its process run git.
func pass(conn *net.UnixConn) error {
	_, err := conn.Write([]byte{1})
	if err != nil {
		err = fmt.Errorf("gitgate: release: %w", err)
	}
	return errors.Join(err, conn.Close())
}
