package holder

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
	"time"

	"github.com/joshsymonds/vada/internal/engine/proc"
)

// LaunchTimeout is how long Launch waits for a holder to serve its socket.
const LaunchTimeout = 30 * time.Second

// launchDialEvery is how often Launch dials a holder's socket while the holder does not serve it yet.
const launchDialEvery = 10 * time.Millisecond

// StopTimeout is how long the holder gets to exit after its interrupt. Its child ends in two graces, SIGQUIT, then
// SIGTERM once one grace has passed, then SIGKILL once another has, so the holder gets both graces and one more of room.
// A caller that waits for a holder's Stop bounds the wait by it plus a margin of its own.
const StopTimeout = 3 * DefaultGrace

// LaunchConfig describes one session's launch.
type LaunchConfig struct {
	// Binary overrides the Vada executable that runs the holder. Empty uses the default lookup.
	Binary string
	// Scope is the absolute path of systemd-run, which runs the holder in its own user scope. Empty starts the holder
	// plainly.
	Scope string
	// StateDir is the state directory whose holders subdirectory holds the session. Empty takes a fresh directory that
	// is removed once the holder ends or the launch fails.
	StateDir string
	// Session names the session.
	Session string
	// Step requests private temporary storage with the lifetime of this holder.
	Step bool
	// Child is the session's child as session.Command builds it.
	Child proc.Config
	// Clock times the wait for the holder. Nil takes SystemClock{}.
	Clock Clock
}

// Launch starts the session's child under vada holder and returns the child as a Process. When cfg.Scope is set, the
// holder runs in its own user scope, named for this launch, and a scope that fails fails the launch with its reason,
// with no plain start in its place. Every scope still loaded for the session, whatever its nonce, is stopped before the
// holder starts, and the Process stops the holder's scope once the holder has ended, so nothing the child started
// outlives its holder. Launch returns once the holder serves its socket and the attach at offset 0 succeeds. A holder
// that ends before it serves fails the launch with its status and stderr.
func Launch(ctx context.Context, cfg LaunchConfig) (*Process, error) {
	if cfg.Clock == nil {
		cfg.Clock = SystemClock{}
	}
	binary, err := Binary(cfg.Binary)
	if err != nil {
		return nil, err
	}
	stateDir, private := cfg.StateDir, cfg.StateDir == ""
	if private {
		if stateDir, err = os.MkdirTemp("", "vada-hold-"); err != nil {
			return nil, fmt.Errorf("holder: make state dir: %w", err)
		}
	}
	held, err := launchIn(ctx, cfg, binary, stateDir, private)
	if err != nil && private {
		if rmErr := os.RemoveAll(stateDir); rmErr != nil {
			err = errors.Join(err, fmt.Errorf("holder: remove %s: %w", stateDir, rmErr))
		}
	}
	return held, err
}

// launchIn starts the holder for cfg's session in stateDir and attaches to it. private reports whether Launch made
// stateDir, in which case the holder's Process removes stateDir rather than the session's directory.
func launchIn(ctx context.Context, cfg LaunchConfig, binary, stateDir string, private bool) (*Process, error) {
	dir, err := SessionDir(filepath.Join(stateDir, holdersName), cfg.Session)
	if err != nil {
		return nil, err
	}
	sock, err := SocketPath(dir)
	if err != nil {
		return nil, err
	}
	if clearErr := Clear(ctx, dir); clearErr != nil {
		return nil, clearErr
	}
	// Clear has stopped any holder of the session, so a scope still loaded for it holds only what an ended holder's child
	// left running, such as a daemon it forked. Its nonce is not this launch's, so every loaded scope of the session is
	// stopped, whatever its nonce, before this launch starts.
	if stopErr := newScopeStopper(cfg.Scope, scopeGlob(cfg.Session)).stop(ctx); stopErr != nil {
		return nil, stopErr
	}
	var scope scopeStopper
	var unit string
	if cfg.Scope != "" {
		nonce, nonceErr := newScopeNonce()
		if nonceErr != nil {
			return nil, nonceErr
		}
		// The nonce is recorded before the holder starts, so a reattach to this holder can name its scope.
		if writeErr := writeScopeNonce(dir, nonce); writeErr != nil {
			return nil, writeErr
		}
		unit = scopeUnit(cfg.Session, nonce)
		scope = newScopeStopper(cfg.Scope, unit)
	}
	if cfg.Step {
		env, envErr := stepEnv(dir, cfg.Child.Env)
		if envErr != nil {
			return nil, envErr
		}
		cfg.Child.Env = env
	}
	path, args := holderCommand(cfg, binary, stateDir, unit)
	held, err := proc.Start(proc.Config{
		Path:        path,
		Args:        args,
		Dir:         cfg.Child.Dir,
		Env:         cfg.Child.Env,
		StopTimeout: StopTimeout,
	})
	if err != nil {
		return nil, fmt.Errorf("holder: start holder for session %s: %w", cfg.Session, err)
	}
	if err = held.Stdin().Close(); err != nil {
		return nil, abandon(held, fmt.Errorf("holder: close holder stdin: %w", err))
	}
	go discard(held.Stdout())
	conn, err := dialServing(ctx, cfg.Clock, cfg.Session, held, sock)
	if err != nil {
		return nil, abandon(held, err)
	}
	if _, err = conn.Attach(0); err != nil {
		return nil, abandon(held, err)
	}
	remove := dir
	if private {
		remove = stateDir
	}
	// The scope is stopped once the holder ends, long after the launch, so its stop does not end with ctx.
	return newAttachedProcess(context.WithoutCancel(ctx), held, conn, sock, remove, 0, Frame{}, scope), nil
}

// holderCommand returns the program and argument vector that start the holder: vada holder, with the session and the
// state directory, and the child's path and arguments after the separator. When cfg.Scope is set, the program is the
// scope, named unit, and the holder's argv follows the scope's arguments. The scope's memory cap is the host's: a systemd
// drop-in for vada-hold-*.scope units sets it, as it does for terminal scopes. OOMPolicy=continue keeps the scope, and
// with it the holder, running past a kill at that cap, so the holder records it in the exit record. The scope's
// arguments are ScopeFlags's.
func holderCommand(cfg LaunchConfig, binary, stateDir, unit string) (string, []string) {
	argv := slices.Concat(
		[]string{"holder", "--session", cfg.Session, "--state-dir", stateDir, "--", cfg.Child.Path},
		cfg.Child.Args,
	)
	if cfg.Scope == "" {
		return binary, argv
	}
	scoped := append(ScopeFlags(unit), binary)
	return cfg.Scope, append(scoped, argv...)
}

// ScopeFlags returns the systemd-run arguments that run a command in a user scope named unit. They expand no variable in
// the command: systemd-run expands $NAME and ${NAME} in a scope's command line itself, and turns $$ into $, unless told
// not to, and the holder's argv carries the child's arguments verbatim.
func ScopeFlags(unit string) []string {
	return []string{
		"--user", "--scope", "--collect", "--expand-environment=no", "-p", "OOMPolicy=continue", "--unit", unit,
	}
}

// Binary returns the absolute path of the Vada executable. An empty path searches for vada
// beside the running executable first, then on PATH.
func Binary(path string) (string, error) {
	if path == "" {
		if exe, err := os.Executable(); err == nil {
			return defaultBinary(exe)
		}
		return defaultBinary("")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("holder: absolute path of vada: %w", err)
	}
	return abs, nil
}

// defaultBinary finds the client installed with exe, falling back to the first vada on PATH.
func defaultBinary(exe string) (string, error) {
	if exe != "" {
		beside := filepath.Join(filepath.Dir(exe), "vada")
		if client, err := exec.LookPath(beside); err == nil {
			return client, nil
		}
	}
	client, err := exec.LookPath("vada")
	if err != nil {
		return "", fmt.Errorf("holder: find vada: %w", err)
	}
	if !filepath.IsAbs(client) {
		return "", fmt.Errorf("holder: find vada: %w", exec.ErrDot)
	}
	return client, nil
}

// dialServing dials sock every launchDialEvery on clock until the holder serves it. It fails when held ends first, when
// LaunchTimeout passes on clock, or when ctx ends.
func dialServing(ctx context.Context, clock Clock, session string, held heldProcess, sock string) (*Conn, error) {
	deadline := clock.After(LaunchTimeout)
	for {
		conn, err := Dial(ctx, sock)
		if err == nil {
			return conn, nil
		}
		select {
		case <-held.Done():
			return nil, endedBeforeServing(session, held)
		case <-deadline:
			return nil, fmt.Errorf("holder for session %s did not serve within %v", session, LaunchTimeout)
		case <-ctx.Done():
			return nil, fmt.Errorf("holder for session %s: %w", session, ctx.Err())
		case <-clock.After(launchDialEvery):
		}
	}
}

// endedBeforeServing is the error for a holder that ended before it served its socket: its wait error, then its stderr.
// A holder that exited 0 has no wait error, so its status is named.
func endedBeforeServing(session string, held heldProcess) error {
	status := held.Wait()
	if status == nil {
		status = errors.New("exit status 0")
	}
	return fmt.Errorf("holder for session %s ended before serving: %w: %s",
		session, status, strings.TrimSpace(held.Stderr()))
}

// abandon stops held, the holder Launch started, and returns err, joined with the stop's error when the stop fails.
func abandon(held heldProcess, err error) error {
	if stopErr := held.Stop(); stopErr != nil {
		return errors.Join(err, fmt.Errorf("holder: stop holder: %w", stopErr))
	}
	return err
}

// discard reads the holder's stdout until it ends, then closes it. The holder writes nothing to its stdout, so a failed
// read ends the discard the same way the end of the stream does.
func discard(out io.ReadCloser) {
	defer out.Close()
	if _, err := io.Copy(io.Discard, out); err != nil {
		return
	}
}

// Live reports whether a holder holds the session in dir, which is whether the session's lock is held. A dir that does
// not exist has no holder, and neither does a dir whose lock file is missing: Live reports it not held and never creates
// the lock file.
func Live(dir string) (bool, error) {
	present, err := dirPresent(dir)
	if err != nil || !present {
		return false, err
	}
	return lockHeld(filepath.Join(dir, LockName))
}

// Ended waits until no holder holds the session in dir, then returns the exit record the holder wrote there, and whether
// it wrote one. A dir with no session lock has no holder, so Ended returns ErrGone for it, and so does a lock file that is
// removed while Ended waits. Ended never creates the lock file. It gives up when ctx ends first.
func Ended(ctx context.Context, dir string) (Exit, bool, error) {
	return endedOn(ctx, dir, SystemClock{})
}

// endedOn is Ended, with the clock its retry wait is timed on. A test drives that wait through a fake clock, so it can
// see Ended waiting on a held lock before it removes the lock file.
func endedOn(ctx context.Context, dir string, clock Clock) (Exit, bool, error) {
	lock, err := awaitExistingLock(ctx, filepath.Join(dir, LockName), clock)
	if err != nil {
		return Exit{}, false, fmt.Errorf("holder: wait for %s: %w", dir, err)
	}
	exit, found, err := readEndedExit(dir)
	if closeErr := lock.Close(); closeErr != nil {
		err = errors.Join(err, fmt.Errorf("holder: release lock of %s: %w", dir, closeErr))
	}
	return exit, found, err
}

// AttachError returns the error for an attach to the holder in dir that failed with cause. It is ErrGone when the holder's
// lock is free by now. Otherwise it wraps ErrUnattachable, and ErrNoAnswer as well when the attach ran out of its bound.
func AttachError(dir string, cause error) error {
	if errors.Is(cause, os.ErrDeadlineExceeded) {
		cause = fmt.Errorf("%w: %w", ErrNoAnswer, cause)
	}
	live, err := Live(dir)
	switch {
	case err != nil:
		return unattachable(errors.Join(cause, err))
	case !live:
		return errors.Join(ErrGone, cause)
	default:
		return unattachable(cause)
	}
}

// stopAfterExit runs once the holder's child has exited. It waits, past ctx, until the holder has released its lock, and
// then stops the holder's scope, so a ctx that ends meanwhile does not leave the scope running. A holder whose directory
// is already gone has released its lock.
func stopAfterExit(ctx context.Context, dir string, stopper scopeStopper) error {
	ctx = context.WithoutCancel(ctx)
	if _, _, err := Ended(ctx, dir); err != nil && !errors.Is(err, ErrGone) {
		return err
	}
	return stopper.stop(ctx)
}

// AttachLive attaches to the live holder serving dir at replayFrom, for a controller that reads the holder's frames itself.
// It returns the connection with the holder's attached frame, and the caller reads, writes and acks over it. ErrGone means no
// holder holds the session in dir. A live holder that speaks another wire version wraps ErrUnattachable with its
// VersionError, and nothing is sent to it. Any other failure to attach is what AttachError gives it.
func AttachLive(ctx context.Context, dir string, replayFrom int64) (*Conn, Frame, error) {
	return attachLive(ctx, dir, func(ctx context.Context, sock string) (*Conn, Frame, error) {
		return attachBounded(ctx, sock, replayFrom, WireVersion, AttachTimeout)
	})
}

// AttachLiveWithin is AttachLive with its attach bounded by bound on clock, in place of AttachTimeout on the wall clock. The
// dial, the hello and the attach give up once bound has passed on clock, and an attach that gives up is ErrNoAnswer, as
// AttachLive reports it. A caller that retries on the same clock waits for each attempt and each wait on one clock. Its
// errors and its checks are AttachLive's.
func AttachLiveWithin(
	ctx context.Context,
	dir string,
	replayFrom int64,
	clock Clock,
	bound time.Duration,
) (*Conn, Frame, error) {
	return attachLive(ctx, dir, func(ctx context.Context, sock string) (*Conn, Frame, error) {
		return attachOn(ctx, sock, replayFrom, WireVersion, clock, bound)
	})
}

// attachFunc makes one attempt to attach the holder on its socket sock.
type attachFunc func(ctx context.Context, sock string) (*Conn, Frame, error)

// attachLive is the attach of AttachLive. It checks that the holder in dir is live and speaks this wire version, and then makes
// attempt on the holder's socket. A failed attempt is what attachEndedError gives it.
func attachLive(ctx context.Context, dir string, attempt attachFunc) (*Conn, Frame, error) {
	live, err := Live(dir)
	switch {
	case err != nil:
		return nil, Frame{}, err
	case !live:
		return nil, Frame{}, ErrGone
	}
	version, err := readWire(dir)
	if err != nil {
		return nil, Frame{}, unattachable(err)
	}
	if version != WireVersion {
		versionErr := &VersionError{Session: filepath.Base(dir), Holder: version, Controller: WireVersion}
		return nil, Frame{}, unattachable(versionErr)
	}
	sock, err := SocketPath(dir)
	if err != nil {
		return nil, Frame{}, err
	}
	conn, attached, err := attempt(ctx, sock)
	if err != nil {
		return nil, Frame{}, attachEndedError(dir, err)
	}
	return conn, attached, nil
}

// attachOn is attachBounded with its bound on clock. It arms one timer on clock for the attempt, and when the timer fires the
// attempt's dial, hello and attach are cancelled, which closes the connection, so the holder sees the attempt end. The attempt
// is also cancelled when ctx ends.
func attachOn(
	ctx context.Context,
	sock string,
	replayFrom int64,
	version int,
	clock Clock,
	bound time.Duration,
) (*Conn, Frame, error) {
	attempt, cancel := context.WithCancel(ctx)
	defer cancel()
	expired := make(chan struct{})
	timer := clock.After(bound)
	go func() {
		select {
		case <-timer:
			close(expired)
			cancel()
		case <-attempt.Done():
		}
	}()
	raw, err := new(net.Dialer).DialContext(attempt, "unix", sock)
	if err != nil {
		return nil, Frame{}, attemptError(expired, bound, fmt.Errorf("holder: dial %s: %w", sock, err))
	}
	conn, attached, err := exchangeBounded(attempt, raw, sock, replayFrom, version, time.Time{})
	if err != nil {
		return nil, Frame{}, attemptError(expired, bound, err)
	}
	return conn, attached, nil
}

// attemptError returns cause as the error of an attempt. It wraps ErrNoAnswer when the attempt's bound passed, which is when
// expired is closed.
func attemptError(expired <-chan struct{}, bound time.Duration, cause error) error {
	select {
	case <-expired:
		return fmt.Errorf("%w: no answer within %v: %w", ErrNoAnswer, bound, cause)
	default:
		return cause
	}
}

// attachEndedError returns the error of an attach to the live holder in dir that failed with cause. A holder that has recorded its
// exit has ended its child, and has stopped serving its socket while it winds down: it closes the socket before its lock is released,
// so an attach in that window finds no one to answer it. Such an attach is ErrGone, as the holder has ended, and its exit record and
// spool are read as an ended holder's. Any other failure is AttachError's.
func attachEndedError(dir string, cause error) error {
	_, exited, err := readGoneExit(dir)
	if err == nil && exited {
		return errors.Join(ErrGone, cause)
	}
	return AttachError(dir, cause)
}

// StopScope stops the user scope that the holder in dir runs in, once the holder has ended, as a launched Process does when
// its holder's child ends. It waits, past ctx, for the holder's lock to be free, and then stops the scope named under scope,
// the systemd-run path the holder was launched with. A holder that ran plainly has no scope to stop.
func StopScope(ctx context.Context, dir, scope string) error {
	stopper, err := readScopeStopper(dir, scope)
	if err != nil {
		return err
	}
	return stopAfterExit(ctx, dir, stopper)
}

// A reattach keeps the original scratch directory. A new launch after Clear
// gets a fresh directory, which normal holder cleanup removes with the spool.
func stepEnv(dir string, env []string) ([]string, error) {
	if err := PrepareDir(dir); err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp(dir, "tmp-")
	if err != nil {
		return nil, fmt.Errorf("holder: create step scratch: %w", err)
	}
	if env == nil {
		env = os.Environ()
	}
	clean := slices.DeleteFunc(slices.Clone(env), func(v string) bool {
		return strings.HasPrefix(v, "TMPDIR=") || strings.HasPrefix(v, "TMP=") || strings.HasPrefix(v, "TEMP=")
	})
	return append(clean, "TMPDIR="+tmp, "TEMP="+tmp, "TMP="+tmp), nil
}
