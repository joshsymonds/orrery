package gitgate_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/journeys"
	"github.com/joshsymonds/orrery/internal/journeys/gitgate"
)

const (
	// helperVar makes the test binary a process held at the gate: it connects to the socket in socketVar, sends
	// nothing and waits. The gate releases it with a byte; closing the connection without one abandons it.
	helperVar = "ORRERY_GITGATE_HELPER"
	socketVar = "ORRERY_GITGATE_SOCKET"
	// released and abandoned are a holder's exit codes.
	released  = 0
	abandoned = 3
	// emptyTree is git's built-in empty tree, which any SHA-1 repository resolves without a commit.
	emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	// worldSocket is where Main reaches the gate inside the private world.
	worldSocket = "/work/gitgate.sock"
	// hangGuard bounds each wait so a broken gate fails the test instead of hanging it. It never elapses in a passing
	// run: every wait it guards ends on an event the test caused.
	hangGuard = time.Minute
)

// TestMain re-enters the test binary as git when it is invoked through a link named git, as the suite installs it in
// the private world, and as a held process when helperVar asks for one.
func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "git" {
		if err := gitgate.Main(context.Background(), os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv(helperVar) == "hold" {
		os.Exit(hold(os.Getenv(socketVar)))
	}
	os.Exit(m.Run())
}

func hold(socket string) int {
	var d net.Dialer
	conn, err := d.DialContext(context.Background(), "unix", socket)
	if err != nil {
		return 2
	}
	var b [1]byte
	n, _ := conn.Read(b[:])
	if conn.Close() != nil {
		return 4
	}
	if n == 1 {
		return released
	}
	return abandoned
}

// startHolder starts one held process on socket. Its exit code arrives on the channel; a kill reports -1.
func startHolder(ctx context.Context, socket string) (<-chan int, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, exe)
	cmd.Env = withCoverage(helperVar+"=hold", socketVar+"="+socket)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	done := make(chan int, 1)
	go func() {
		if err := cmd.Wait(); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				done <- exit.ExitCode()
				return
			}
			done <- -1
			return
		}
		done <- 0
	}()
	return done, nil
}

func exitOf(ctx context.Context, done <-chan int) (int, error) {
	select {
	case code := <-done:
		return code, nil
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func withCoverage(env ...string) []string {
	if cover := os.Getenv("GOCOVERDIR"); cover != "" {
		env = append(env, "GOCOVERDIR="+cover)
	}
	return env
}

// recorder is a minimal journeys.Recorder for observing the gate's barrier events.
type recorder struct {
	mu     sync.Mutex
	events []journeys.Event
	wake   chan struct{}
}

func newRecorder() *recorder { return &recorder{wake: make(chan struct{})} }

func (r *recorder) Emit(e journeys.Event) journeys.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	e.Data = bytes.Clone(e.Data)
	e.Seq = uint64(len(r.events)) + 1
	r.events = append(r.events, e)
	close(r.wake)
	r.wake = make(chan struct{})
	return e
}

func (r *recorder) Snapshot() []journeys.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.events)
}

func (r *recorder) Await(ctx context.Context, match func(journeys.Event) bool) (journeys.Event, error) {
	for {
		r.mu.Lock()
		i := slices.IndexFunc(r.events, match)
		if i >= 0 {
			e := r.events[i]
			r.mu.Unlock()
			return e, nil
		}
		wake := r.wake
		r.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return journeys.Event{}, ctx.Err()
		}
	}
}

// barrier returns the gate's barrier events in phase: "hold" for each arrival and "release" for the release.
func barrier(r *recorder, phase string) []journeys.Event {
	var out []journeys.Event
	for _, e := range r.Snapshot() {
		if e.Kind == journeys.Barrier && e.Name == "gitgate" && e.Phase == phase {
			out = append(out, e)
		}
	}
	return out
}

// serve starts a gate on a fresh socket, closed at cleanup.
func serve(t *testing.T, rec journeys.Recorder) (*gitgate.Gate, string) {
	t.Helper()
	socket := filepath.Join(t.TempDir(), "gate.sock")
	g, err := gitgate.Serve(t.Context(), socket, rec)
	if err != nil {
		t.Fatalf("Serve(%s): %v", socket, err)
	}
	t.Cleanup(func() {
		if err := g.Close(); err != nil {
			t.Errorf("close the gate: %v", err)
		}
	})
	return g, socket
}

func TestGateHoldsArrivalsUntilRelease(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
	defer cancel()
	rec := newRecorder()
	g, socket := serve(t, rec)
	holders := make([]<-chan int, 0, 2)
	for range 2 {
		done, err := startHolder(ctx, socket)
		if err != nil {
			t.Fatalf("start holder: %v", err)
		}
		holders = append(holders, done)
	}
	if err := g.Arrivals(ctx, 2); err != nil {
		t.Fatalf("Arrivals(2) = %v", err)
	}
	if holds := barrier(rec, "hold"); len(holds) != 2 {
		t.Fatalf("hold events = %+v; want one per arrived process", holds)
	}
	for i, done := range holders {
		select {
		case code := <-done:
			t.Fatalf("holder %d exited %d before the release", i, code)
		default:
		}
	}
	if releases := barrier(rec, "release"); len(releases) != 0 {
		t.Fatalf("release recorded before Release: %+v", releases)
	}
	g.Release()
	for i, done := range holders {
		if code, err := exitOf(ctx, done); err != nil || code != released {
			t.Fatalf("holder %d after Release: exit %d, %v; want released", i, code, err)
		}
	}
	if releases := barrier(rec, "release"); len(releases) != 1 {
		t.Fatalf("release events = %+v; want one", releases)
	}
	// A call arriving after the release passes straight through, so later inspections cannot hang.
	late, err := startHolder(ctx, socket)
	if err != nil {
		t.Fatalf("start late holder: %v", err)
	}
	if code, err := exitOf(ctx, late); err != nil || code != released {
		t.Fatalf("holder arriving after Release: exit %d, %v; want released", code, err)
	}
}

// An unmet barrier reports the cancellation and how far it got, so a verdict can tell it from a product failure.
func TestArrivalsReportsAnUnmetBarrier(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
	defer cancel()
	g, socket := serve(t, newRecorder())
	done, err := startHolder(ctx, socket)
	if err != nil {
		t.Fatalf("start holder: %v", err)
	}
	if err := g.Arrivals(ctx, 1); err != nil {
		t.Fatalf("Arrivals(1) = %v", err)
	}
	unmet, stop := context.WithCancel(ctx)
	stop()
	err = g.Arrivals(unmet, 2)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "1 of 2") {
		t.Fatalf("Arrivals(2) with one in flight = %v; want context.Canceled reporting 1 of 2 arrived", err)
	}
	g.Release()
	if code, err := exitOf(ctx, done); err != nil || code != released {
		t.Fatalf("holder after Release: exit %d, %v; want released", code, err)
	}
}

// Closing the gate abandons held calls without releasing them, removes its socket and ends later waits.
func TestCloseAbandonsHeldCalls(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
	defer cancel()
	rec := newRecorder()
	socket := filepath.Join(t.TempDir(), "gate.sock")
	g, err := gitgate.Serve(t.Context(), socket, rec)
	if err != nil {
		t.Fatalf("Serve(%s): %v", socket, err)
	}
	done, err := startHolder(ctx, socket)
	if err != nil {
		t.Fatalf("start holder: %v", err)
	}
	if err := g.Arrivals(ctx, 1); err != nil {
		t.Fatalf("Arrivals(1) = %v", err)
	}
	if err := g.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}
	if code, err := exitOf(ctx, done); err != nil || code != abandoned {
		t.Fatalf("holder after Close: exit %d, %v; want abandoned", code, err)
	}
	if _, err := os.Lstat(socket); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("socket after Close: %v; want it removed", err)
	}
	if err := g.Arrivals(ctx, 1); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Arrivals after Close = %v; want an immediate error", err)
	}
	if releases := barrier(rec, "release"); len(releases) != 0 {
		t.Fatalf("Close recorded a release: %+v", releases)
	}
}

// world is a private repository and PATH with two links to this binary named git ahead of the real git.
type world struct {
	root, repo, realGit, gate string
	links                     []string
}

func newWorld(t *testing.T) world {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("find the real git: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w := world{root: t.TempDir(), realGit: realGit}
	for _, name := range []string{"first", "second"} {
		dir := filepath.Join(w.root, name)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(exe, filepath.Join(dir, "git")); err != nil {
			t.Fatal(err)
		}
		w.links = append(w.links, dir)
	}
	w.gate = filepath.Join(w.links[0], "git")
	w.repo = filepath.Join(w.root, "repo")
	if out, errOut, err := w.run(t.Context(), realGit, w.path(true), nil, "init", "-q", w.repo); err != nil {
		t.Fatalf("git init: %v\n%s%s", err, out, errOut)
	}
	return w
}

// path is the world's PATH: both links, then the real git's directory when withGit is set.
func (w world) path(withGit bool) string {
	dirs := slices.Clone(w.links)
	if withGit {
		dirs = append(dirs, filepath.Dir(w.realGit))
	}
	return strings.Join(dirs, string(os.PathListSeparator))
}

// run runs program in the world's root with only the world's environment plus extra, so no host Git configuration
// or repository is read or written.
func (w world) run(
	ctx context.Context,
	program, path string,
	extra []string,
	args ...string,
) (string, string, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = w.root
	cmd.Env = withCoverage(append([]string{
		"PATH=" + path,
		"HOME=" + w.root,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CEILING_DIRECTORIES=" + w.root,
	}, extra...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

// Git calls other than the proof inspection run the next real git on PATH, skipping every link to this binary.
func TestMainPassesOtherCallsToTheNextGit(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
	defer cancel()
	w := newWorld(t)
	noReplace := []string{"GIT_NO_REPLACE_OBJECTS=1"}
	inspection := []string{"-C", w.repo, "rev-parse", "--verify", emptyTree + "^{tree}"}
	for _, c := range []struct {
		name  string
		extra []string
		args  []string
	}{
		{"inspection without GIT_NO_REPLACE_OBJECTS", nil, inspection},
		{"rev-parse without the tree", noReplace, []string{"-C", w.repo, "rev-parse", "--verify", emptyTree}},
		{"another command", noReplace, []string{"-C", w.repo, "cat-file", "-t", emptyTree}},
	} {
		want, wantErr, err := w.run(ctx, w.realGit, w.path(true), c.extra, c.args...)
		if err != nil || want == "" {
			t.Fatalf("%s: real git = %q, %v\n%s", c.name, want, err, wantErr)
		}
		got, gotErr, err := w.run(ctx, w.gate, w.path(true), c.extra, c.args...)
		if err != nil || got != want {
			t.Errorf("%s: through the gate = %q, %v\n%s; want real git's %q", c.name, got, err, gotErr, want)
		}
	}
}

// The proof inspection fails when the gate is unreachable instead of running git unheld.
func TestMainFailsInspectionWithoutTheGate(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
	defer cancel()
	if _, err := os.Lstat(worldSocket); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s on this host: %v; the test needs it absent", worldSocket, err)
	}
	w := newWorld(t)
	out, errOut, err := w.run(ctx, w.gate, w.path(true), []string{"GIT_NO_REPLACE_OBJECTS=1"},
		"-C", w.repo, "rev-parse", "--verify", emptyTree+"^{tree}")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || out != "" || !strings.Contains(errOut, worldSocket) {
		t.Fatalf("inspection without the gate = %q, %v\n%s; want a failure naming %s", out, err, errOut, worldSocket)
	}
}

// With no git on PATH but links to itself, Main reports the missing git rather than running itself again.
func TestMainRefusesWhenOnlyItselfIsOnPath(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), hangGuard)
	defer cancel()
	w := newWorld(t)
	out, errOut, err := w.run(ctx, w.gate, w.path(false), nil, "-C", w.repo, "status")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || out != "" || errOut == "" {
		t.Fatalf("git with only the gate on PATH = %q, %v\n%s; want a reported failure", out, err, errOut)
	}
}
