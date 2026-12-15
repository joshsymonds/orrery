// Package integration_test builds the orrery and orreryd binaries and proves each orrery subcommand
// by running the built orrery against private tmux servers and a listening test socket.
package integration_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/archive"
	"github.com/joshsymonds/orrery/internal/childproc"
	"github.com/joshsymonds/orrery/internal/clientinbox"
	"github.com/joshsymonds/orrery/internal/deskstream"
	"github.com/joshsymonds/orrery/internal/exectest"
	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
	"github.com/joshsymonds/orrery/internal/help"
	"github.com/joshsymonds/orrery/internal/paneregistry"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/push"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/shell"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/summary"
	"github.com/joshsymonds/orrery/internal/tmuxconf"
	"github.com/joshsymonds/orrery/internal/tmuxctl"
	"github.com/joshsymonds/orrery/internal/tmuxtest"
)

const (
	binDirEnv       = "ORRERY_TEST_BIN_DIR"
	noConfig        = "/dev/null"
	exampleQuestion = "example question? yes or no"
	exampleHookJSON = `{"event":"example"}`
	exampleContext  = "http://example.invalid/ctx/example-context"
	sentinelKey     = "z"
	pollEvery       = 10 * time.Millisecond
	// testHost is the host name every orreryd a test starts runs with, through its --host test seam.
	testHost = "synthetic-host"
	// judgeDelay is the --judge-delay test seam the daemons of the notice tests run with, so a plain done is judged at
	// once and not after route.JudgeDelay of real time. route's own tests check that wait on fake timers.
	judgeDelay = "0s"
	// judgeTimeout is the --judge-timeout test seam the push daemons run with: a bound no judge of a passing run reaches, so
	// a judge that a loaded machine runs slowly is not cut off as late, as the 15-second default cut one off on the gate
	// box. Their tests stop orreryd only once its judges have answered. The other daemons keep the default, since a test
	// that stops orreryd with a judge still in flight waits on it at shutdown. route's own tests check the default bound
	// on fake timers.
	judgeTimeout = "1h"
	// controlTimeout is the --control-timeout test seam every serve a test starts runs with: a bound no forward of a
	// passing run reaches, so a command that orreryd carries out slowly on a loaded machine, as a session start that
	// spawns a holder and a claude is, is not cut off as late, as the 10-second default cut one off on the gate box.
	// server's own tests check the default bound and the answer of a forward that outlives it.
	controlTimeout = "1h"
	// openTreeErrorLog starts the line an attached orrery open writes when its tree's popup command fails.
	openTreeErrorLog = "orrery open: tree: "
	// serveListeningLog starts the stderr line orrery serve writes once its API listener is bound, before the address.
	serveListeningLog = "orrery serve: listening on "
)

// cleanupGrace is how long a cleanup waits for a process it asked to end before it kills the process. It is a fallback
// for a test that ended early, not an assertion: no test fails when it fires.
const cleanupGrace = 10 * time.Second

// TestMain builds the binaries the tests run. Every test runs in parallel: each starts its own tmux server, orreryd and
// directories, and much of the package's time is idle waiting, such as a session start retrying an absent socket for
// rpcretry.Window. No test sets the process environment: a test that needs its own HOME, PATH or XDG directories
// passes them to the processes it starts, as openEnv does.
func TestMain(m *testing.M) {
	if mark := os.Getenv(reaperEnv); mark != "" {
		os.Exit(reap(mark))
	}
	os.Exit(runWithBinaries(m))
}

// runWithBinaries builds orrery and orreryd into a fresh directory, points the tests at it, and runs them.
func runWithBinaries(m *testing.M) int {
	dir, err := os.MkdirTemp("", "orrery-bin-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "make binary directory: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	// The reaper starts first, so every process started after it carries the run's mark.
	reaperStdin, err := startReaper()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	// The write end stays open until the test binary exits, which is what ends the reaper's wait.
	defer runtime.KeepAlive(reaperStdin)
	// The isolation comes next: it unsets every ORRERY_ variable, and the test's own ones are set after it.
	guardLog, err := isolateFromHost(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolate the tests from the host: %v\n", err)
		return 1
	}
	// The migrated store image every fixture seeds from is made while the binaries build, so the tests that start at
	// once copy it and do not all wait for its migrations.
	prepared := make(chan error, 1)
	go func() { prepared <- storetest.Prepare() }()
	// One go build builds both commands at once, where two builds ran one after the other. With -o naming a directory,
	// each binary lands there under its command's name.
	out, buildErr := exec.Command("go", "build", "-o", dir+string(os.PathSeparator), "../../cmd/orrery", "../../cmd/orreryd").
		CombinedOutput()
	if prepareErr := <-prepared; prepareErr != nil {
		fmt.Fprintf(os.Stderr, "make the migrated store image: %v\n", prepareErr)
		return 1
	}
	if buildErr != nil {
		fmt.Fprintf(os.Stderr, "build orrery and orreryd: %v\n%s", buildErr, out)
		return 1
	}
	if err = os.Setenv(binDirEnv, dir); err != nil {
		fmt.Fprintf(os.Stderr, "set %s: %v\n", binDirEnv, err)
		return 1
	}
	wrapper, err := writeFakeClaudeWrapper(dir, engineFakeClaude)
	if err == nil {
		err = os.Setenv(fakeClaudeEnv, wrapper)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	code := m.Run()
	if calls, readErr := os.ReadFile(guardLog); readErr == nil && len(calls) > 0 {
		fmt.Fprintf(os.Stderr, "a test ran claude from PATH, not a fake; the guard recorded:\n%s", calls)
		return 1
	}
	return code
}

// isolateFromHost keeps every process a test starts away from the developer's own claude and orreryd. It runs before
// any test, so it may set the process environment. XDG_RUNTIME_DIR becomes a directory under dir, where no orreryd
// listens, and the ORRERY_ variables and NOTIFY_SOCKET are unset, so no orrery or orreryd finds the live daemon's
// socket. XDG_CONFIG_HOME, XDG_STATE_HOME and XDG_DATA_HOME become empty directories under dir, so a process whose test
// names none of its own reads no hosts.toml, roles or store of the machine. PATH starts with a directory under dir whose
// claude records its arguments in the returned log and exits 97, so a process that looks claude up on PATH, rather than
// running a test's fake, reaches the guard and not the real claude. A test's own fake leads PATH ahead of it where the
// test puts it there.
func isolateFromHost(dir string) (string, error) {
	runtime := filepath.Join(dir, "runtime")
	guard := filepath.Join(dir, "guard")
	homes := map[string]string{
		"XDG_CONFIG_HOME": filepath.Join(dir, "config"),
		"XDG_STATE_HOME":  filepath.Join(dir, "state"),
		"XDG_DATA_HOME":   filepath.Join(dir, "data"),
	}
	for name, d := range homes {
		if err := os.Mkdir(d, 0o700); err != nil {
			return "", fmt.Errorf("make %s: %w", d, err)
		}
		if err := os.Setenv(name, d); err != nil {
			return "", fmt.Errorf("set %s: %w", name, err)
		}
	}
	for _, d := range []string{runtime, guard} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return "", fmt.Errorf("make %s: %w", d, err)
		}
	}
	log := filepath.Join(dir, "guard.calls")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> '%s'\n"+
		"echo 'claude guard: a test ran claude from PATH' >&2\nexit 97\n", log)
	if err := exectest.Write(filepath.Join(guard, "claude"), []byte(script), 0o700); err != nil {
		return "", fmt.Errorf("write the claude guard: %w", err)
	}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "ORRERY_") || name == "NOTIFY_SOCKET" {
			if err := os.Unsetenv(name); err != nil {
				return "", fmt.Errorf("unset %s: %w", name, err)
			}
		}
	}
	if err := os.Setenv("XDG_RUNTIME_DIR", runtime); err != nil {
		return "", fmt.Errorf("set XDG_RUNTIME_DIR: %w", err)
	}
	if err := os.Setenv("PATH", guard+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return "", fmt.Errorf("set PATH: %w", err)
	}
	return log, nil
}

// outcome is what one orrery run printed and how it exited.
type outcome struct {
	stdout string
	stderr string
	code   int
}

// runOrrery runs the built orrery with args, stdin, and env added to the test's environment.
func runOrrery(t *testing.T, stdin string, env []string, args ...string) outcome {
	t.Helper()
	return runCommand(t, "orrery", stdin, append(os.Environ(), env...), args...)
}

// runCommand runs the built binary name with args in the test's directory and env, which is the whole environment,
// and returns what it printed and how it exited.
func runCommand(t *testing.T, name, stdin string, env []string, args ...string) outcome {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), filepath.Join(os.Getenv(binDirEnv), name), args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatalf("run %s %v: %v", name, args, err)
	}
	code := 0
	if exitErr != nil {
		code = exitErr.ExitCode()
	}
	return outcome{stdout: stdout.String(), stderr: stderr.String(), code: code}
}

// scrubbedEnv returns the test's environment without the variables orreryd and the hook read from a developer's
// shell, plus extra. NOTIFY_SOCKET is dropped too, so a test daemon never notifies the systemd that runs the tests.
// A test that starts a daemon or a hook passes every value it relies on in extra.
func scrubbedEnv(extra ...string) []string {
	var env []string
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "ORRERY_") || strings.HasPrefix(entry, "ANTHROPIC_BASE_URL=") ||
			strings.HasPrefix(entry, "TMUX=") || strings.HasPrefix(entry, "TMUX_PANE=") ||
			strings.HasPrefix(entry, "XDG_RUNTIME_DIR=") || strings.HasPrefix(entry, "NOTIFY_SOCKET=") {
			continue
		}
		env = append(env, entry)
	}
	return append(env, extra...)
}

// orreryProcess is one binary started by a test. done closes once the process has exited, and waitErr is set
// before done closes. asked is set before the test, or its cleanup, makes the process end or waits for it to, and
// mayExit marks a process the test starts expecting it to exit on its own.
type orreryProcess struct {
	name   string
	cmd    *exec.Cmd
	stderr lockedBuffer
	// logPath is the file under the test's artifact directory that holds everything the process writes to stderr,
	// written as it runs, so a run that go test's timeout kills still leaves it on disk.
	logPath string
	done    chan struct{}
	waitErr error
	asked   atomic.Bool
	mayExit bool
	// node is the controller's node beside an orreryd, which runs the pane summaries and notices that the orreryd's
	// panes produce. It is nil for any other process, and for an orreryd whose start found a node an earlier start of the
	// test had launched.
	node *orreryProcess
}

// stopIfFailed ends the test at once when it has already failed. Every wait that polls with no deadline of its own
// calls it on each round, so a failure reported from another goroutine, such as an orreryd that exited while the test
// still needed it, ends the wait in place of a hang until the test binary's timeout.
func stopIfFailed(t *testing.T) {
	t.Helper()
	if t.Failed() {
		t.FailNow()
	}
}

// lockedBuffer is a buffer that a running process's stderr is copied into while a test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends p under the lock.
func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns what has been written so far.
func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// startBinary starts the built binary name with args and env and kills it at cleanup if it is still running. An orreryd
// that exits before the test asks it to fails the test from its watcher, and the test's next poll ends it (see
// stopIfFailed).
func startBinary(t *testing.T, name string, env []string, args ...string) *orreryProcess {
	t.Helper()
	return startProcess(t, name, env, false, args...)
}

// startExitingOrreryd is startBinary for an orreryd the test expects to exit on its own, as one refused at start does.
// Its exit fails nothing.
func startExitingOrreryd(t *testing.T, env []string, args ...string) *orreryProcess {
	t.Helper()
	return startProcess(t, "orreryd", env, true, args...)
}

// runsUntilStopped reports whether the built binary name, run with args, serves until its test stops it, so that an exit
// before then fails the test: orreryd, orrery serve, and the orrery node beside an orreryd.
func runsUntilStopped(name string, args []string) bool {
	return name == "orreryd" || (name == "orrery" && (slices.Contains(args, "serve") || slices.Contains(args, "node")))
}

// startNodeBeside starts the controller's node that serves the daemon socket, unless a node already serves it, and returns
// the node it started, or nil when one already served it. A node outlives an orreryd restart, as the controller's node
// does in production, so a restarted orreryd finds the node its first start launched. The node runs as the controller's
// machine runs it: orrery node --controller testHost
// --session-socket sessions.sock --root <the test's directory> (see nodeRoots), with the tmux server and daemon socket of
// args and the environment of the orreryd,
// except NOTIFY_SOCKET, which would make the node notify the test's systemd. orreryd binds no hook socket and no notices
// socket, so the node binds both, and the hooks, seen marks and desk of the controller's machine reach orreryd through
// it. With --sessions the node starts once sessions.sock listens: the node dials it, and orreryd writes the Gradle
// environment before it listens. SHELL is the daemon's --session-shell, or /bin/sh when args name none, since the node
// requires SHELL to be absolute and starts its sessions with it. The node's summaries
// and holders run claude from its PATH, as the controller's machine does, so when args name a --claude, the node's PATH
// leads with a claude that runs that binary.
func startNodeBeside(t *testing.T, daemon *orreryProcess, socket string, env, args []string) *orreryProcess {
	t.Helper()
	if nodeServes(t, socket) {
		return nil
	}
	if slices.Contains(args, "--sessions") {
		daemon.waitForListener(t, protocol.SessionSocketPath(socket))
	}
	var nodeArgs []string
	for _, flag := range []string{"-L", "-S"} {
		if value := flagValue(args, flag); value != "" {
			nodeArgs = append(nodeArgs, flag, value)
		}
	}
	nodeArgs = append(nodeArgs, "--socket", socket, "node", "--controller", testHost,
		"--session-socket", protocol.SessionSocketPath(socket))
	nodeArgs = append(nodeArgs, nodeRoots(env)...)
	// The node runs the holders of the controller's sessions, so it runs them under the scope the daemon was given, as
	// the controller's node does with the daemon's --holder-scope.
	if scope := flagValue(args, "--holder-scope"); scope != "" {
		nodeArgs = append(nodeArgs, "--holder-scope", scope)
	}
	sessionShell := "/bin/sh"
	if shell := flagValue(args, "--session-shell"); shell != "" {
		sessionShell = shell
	}
	nodeEnv := append(withoutEnv(env, "NOTIFY_SOCKET"), "SHELL="+sessionShell)
	if claude := flagValue(args, "--claude"); claude != "" {
		shimDir := t.TempDir()
		exectest.WriteFile(t, filepath.Join(shimDir, "claude"), []byte("#!/bin/sh\nexec '"+claude+"' \"$@\"\n"), 0o700)
		path := shimDir + string(os.PathListSeparator) + envLookup(env)("PATH")
		nodeEnv = append(withoutEnv(nodeEnv, "PATH"), "PATH="+path)
	}
	node := launchProcess(t, "orrery", nodeEnv, false, nodeArgs...)
	node.waitForListener(t, socket)
	return node
}

// nodeRoots returns the --root flags that give the node the directory the test's repositories and worktrees lie in: the
// parent of the environment's HOME, which the fixtures make a directory of the test's own (engineFixture's HOME is a
// directory directly under the fixture root that holds the repositories). A production controller's node is given the
// roots of its repositories (nix/home-manager.nix node.roots), and the node admits git, files and gates only under its
// roots, so a test's controller work is refused without one. Nothing is given when HOME is unset or relative.
func nodeRoots(env []string) []string {
	home := envLookup(env)("HOME")
	if !filepath.IsAbs(home) {
		return nil
	}
	return []string{"--root", filepath.Dir(home)}
}

// nodeServes reports whether a node already serves the daemon socket. Only the controller's node binds that socket, so a
// dial that connects reaches a live node, and a socket a dead node left behind refuses the dial.
func nodeServes(t *testing.T, socket string) bool {
	t.Helper()
	conn, err := net.Dial("unix", socket)
	if err != nil {
		return false
	}
	if closeErr := conn.Close(); closeErr != nil {
		t.Fatalf("close probe connection: %v", closeErr)
	}
	return true
}

// daemonSocketOf returns the daemon socket that an orreryd started with args and env serves, as protocol.SocketPath
// resolves it.
func daemonSocketOf(t *testing.T, args, env []string) string {
	t.Helper()
	socket, err := protocol.SocketPath(flagValue(args, "--socket"), envLookup(env))
	if err != nil {
		t.Fatalf("daemon socket of orreryd %v: %v", args, err)
	}
	return socket
}

// flagValue returns the value that follows flag in args, or "" when args do not name it.
func flagValue(args []string, flag string) string {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			return args[i+1]
		}
	}
	return ""
}

// envLookup returns the value of the variable key in env, the last one that env sets, as a process started with env
// reads it.
func envLookup(env []string) func(string) string {
	return func(key string) string {
		value := ""
		for _, entry := range env {
			if v, ok := strings.CutPrefix(entry, key+"="); ok {
				value = v
			}
		}
		return value
	}
}

// withoutEnv returns env without the entries of the variable name.
func withoutEnv(env []string, name string) []string {
	var out []string
	for _, entry := range env {
		if !strings.HasPrefix(entry, name+"=") {
			out = append(out, entry)
		}
	}
	return out
}

// startProcess starts the built binary name with args and env and kills it at cleanup if it is still running. mayExit is
// whether it may exit before the test asks. An orreryd that is not expected to exit gets the controller's node beside it,
// which the test ends after the orreryd. An orreryd that exits before the test asks it to fails the test from its
// watcher, and the test's next poll ends it (see stopIfFailed).
func startProcess(t *testing.T, name string, env []string, mayExit bool, args ...string) *orreryProcess {
	t.Helper()
	if name == "orreryd" {
		// Every orreryd a test starts names testHost as its host, so no desk line, notice or pool carries the
		// machine's own name.
		args = append([]string{"--host", testHost}, args...)
	}
	var socket string
	var node *orreryProcess
	if name == "orreryd" && !mayExit {
		socket = daemonSocketOf(t, args, env)
		// Registered before the orreryd's own cleanup, so the cleanups run in the other order: the orreryd ends first, and
		// then the node this start launched, which outlives the orreryd beside it. A start that found a node launches none.
		t.Cleanup(func() {
			if node != nil {
				terminate(node)
			}
		})
	}
	p := launchProcess(t, name, env, mayExit, args...)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("%s log: %s", name, p.logPath)
		}
	})
	t.Cleanup(func() { terminate(p) })
	if socket != "" {
		node = startNodeBeside(t, p, socket, env, args)
		p.node = node
	}
	return p
}

// launchProcess starts the built binary name with args and env, and registers no cleanup: its caller ends it. mayExit is
// whether it may exit before the test asks.
func launchProcess(t *testing.T, name string, env []string, mayExit bool, args ...string) *orreryProcess {
	t.Helper()
	p := &orreryProcess{
		name:    name,
		cmd:     exec.Command(filepath.Join(os.Getenv(binDirEnv), name), args...),
		done:    make(chan struct{}),
		mayExit: mayExit,
	}
	p.cmd.Env = env
	logFile := processLog(t, name)
	p.logPath = logFile.Name()
	p.cmd.Stderr = io.MultiWriter(&p.stderr, logFile)
	// The kernel kills the process when the test binary dies, however it dies, so a killed or timed-out test leaves no
	// daemon behind; the reaper ends what the daemon started (see startReaper).
	waited, err := childproc.Start(p.cmd)
	if err != nil {
		t.Fatalf("start %s %v: %v", name, args, errors.Join(err, logFile.Close()))
	}
	go func() {
		p.waitErr = <-waited
		closeErr := logFile.Close()
		if runsUntilStopped(name, args) && !p.mayExit && !p.asked.Load() {
			t.Errorf("%s exited while the test still needed it: %v; log %s; stderr %q",
				name, errors.Join(p.waitErr, closeErr), p.logPath, p.stderr.String())
		}
		close(p.done)
	}()
	return p
}

// processLog creates the file a process the test starts writes its stderr to, named for the test and the binary,
// under the test's artifact directory. With go test -artifacts the directory is kept under -outputdir.
func processLog(t *testing.T, name string) *os.File {
	t.Helper()
	prefix := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()) + "-" + name + "-*.log"
	file, err := os.CreateTemp(t.ArtifactDir(), prefix)
	if err != nil {
		t.Fatalf("create the %s log: %v", name, err)
	}
	return file
}

// terminate stops p when it is still running at its test's cleanup, as the test would have: SIGTERM, then the wait for
// its exit. On SIGTERM an orreryd stops its sessions and ends its summary, judge and grant runs before it exits, so
// none of them writes into the test's directories once terminate returns. SIGKILL would skip that, and a run still
// writing then races the removal of the test's temporary directory. When p has not exited cleanupGrace after SIGTERM,
// it gets SIGKILL.
func terminate(p *orreryProcess) {
	p.asked.Store(true)
	select {
	case <-p.done:
		return
	default:
	}
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.done:
		return
	case <-time.After(cleanupGrace):
	}
	_ = p.cmd.Process.Kill()
	<-p.done
}

// waitForListener polls the unix socket at address until a client connects, failing the test if the process exits
// first. It has no deadline of its own.
func (p *orreryProcess) waitForListener(t *testing.T, address string) {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		conn, err := net.Dial("unix", address)
		if err == nil {
			if closeErr := conn.Close(); closeErr != nil {
				t.Fatalf("close probe connection: %v", closeErr)
			}
			return
		}
		select {
		case <-p.done:
			t.Fatalf("%s exited before listening on %s; stderr %q", p.name, address, p.stderr.String())
		case <-ticker.C:
			stopIfFailed(t)
		}
	}
}

// stop sends SIGTERM and returns the exit outcome. It has no deadline of its own.
func (p *orreryProcess) stop(t *testing.T) outcome {
	t.Helper()
	p.asked.Store(true)
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("signal %s: %v", p.name, err)
	}
	return p.exitOutcome(t)
}

// waitForStoreOpen polls the process's stderr until it holds storeOpenLog, failing the test if the process exits
// first. It sets no deadline of its own: it waits for an event whose timing the product does not bound, and the test
// binary's timeout ends a wait that never ends.
func (p *orreryProcess) waitForStoreOpen(t *testing.T) {
	t.Helper()
	line := storeOpenLog
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for !strings.Contains(p.stderr.String(), line) {
		select {
		case <-p.done:
			// The line may have been written just before the exit.
			if strings.Contains(p.stderr.String(), line) {
				return
			}
			t.Fatalf("%s exited before logging %s; stderr %q", p.name, line, p.stderr.String())
		case <-ticker.C:
			stopIfFailed(t)
		}
	}
}

// exitOutcome returns the exit outcome once the process exits. It has no deadline of its own.
func (p *orreryProcess) exitOutcome(t *testing.T) outcome {
	t.Helper()
	p.asked.Store(true)
	<-p.done
	code := 0
	var exitErr *exec.ExitError
	if errors.As(p.waitErr, &exitErr) {
		code = exitErr.ExitCode()
	} else if p.waitErr != nil {
		t.Fatalf("wait %s: %v", p.name, p.waitErr)
	}
	return outcome{stderr: p.stderr.String(), code: code}
}

// wantExit fails the test unless out exited with code, showing both streams.
func wantExit(t *testing.T, out outcome, code int) {
	t.Helper()
	if out.code != code {
		t.Fatalf("exit %d, want %d; stdout %q stderr %q", out.code, code, out.stdout, out.stderr)
	}
}

// newServerName returns a name no other test's tmux server has.
func newServerName(t *testing.T) string {
	t.Helper()
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("random server name: %v", err)
	}
	return fmt.Sprintf("orrery-integration-%d-%x", os.Getpid(), suffix)
}

// newServer returns a client for a unique private tmux server, killed at cleanup.
func newServer(t *testing.T) (*tmuxctl.Client, string) {
	t.Helper()
	name := newServerName(t)
	client, err := tmuxctl.New(tmuxctl.Server{Name: name})
	if err != nil {
		t.Fatalf("New(Name=%q): %v", name, err)
	}
	t.Cleanup(func() {
		// Stop returns once every pane's process group is gone, so no stand-in writes into the TempDir after it.
		if killErr := tmuxtest.Stop(t, tmuxctl.Server{Name: name}); killErr != nil {
			t.Errorf("kill-server: %v", killErr)
		}
	})
	return client, name
}

// startPane starts detached session s1 running command and returns the ID of its only pane.
func startPane(t *testing.T, client *tmuxctl.Client, command string) string {
	t.Helper()
	if _, err := client.Run(t.Context(), "-f", noConfig, "new-session", "-d", "-s", "s1", "-c", t.TempDir(),
		command); err != nil {
		t.Fatalf("new-session: %v", err)
	}
	out, err := client.Run(t.Context(), "list-panes", "-t", "s1", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("list-panes: %v", err)
	}
	return strings.TrimSpace(out)
}

// splitPane adds a detached pane running command to the window of pane and returns its ID.
func splitPane(t *testing.T, client *tmuxctl.Client, pane, command string) string {
	t.Helper()
	out, err := client.Run(t.Context(), "split-window", "-d", "-P", "-F", "#{pane_id}", "-t", pane, command)
	if err != nil {
		t.Fatalf("split-window: %v", err)
	}
	return strings.TrimSpace(out)
}

// screen returns the captured text of pane.
func screen(t *testing.T, client *tmuxctl.Client, pane string) string {
	t.Helper()
	out, err := client.Run(t.Context(), "capture-pane", "-p", "-J", "-t", pane)
	if err != nil {
		t.Fatalf("capture-pane %s: %v", pane, err)
	}
	return out
}

// waitForScreen polls pane until its screen shows want. It has no deadline of its own.
func waitForScreen(t *testing.T, client *tmuxctl.Client, pane, want string) {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for !strings.Contains(screen(t, client, pane), want) {
		stopIfFailed(t)
		<-ticker.C
	}
}

// waitForCommand waits until want is the foreground command of pane.
func waitForCommand(t *testing.T, client *tmuxctl.Client, pane, want string) {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		out, err := client.Run(t.Context(), "display-message", "-p", "-t", pane, "#{pane_current_command}")
		if err != nil {
			t.Fatalf("display-message %s: %v", pane, err)
		}
		if strings.TrimSpace(out) == want {
			return
		}
		stopIfFailed(t)
		<-ticker.C
	}
}

// assertNothingTyped sends the sentinel key and waits for it to echo. Keys reach the pane in order, so any
// refused key sent before the sentinel would already be on screen; the check then finds no typed "1".
func assertNothingTyped(t *testing.T, client *tmuxctl.Client, name, pane string) {
	t.Helper()
	wantExit(t, runOrrery(t, "", nil, "-L", name, "send", "--pane", pane, "--keys", sentinelKey), 0)
	waitForScreen(t, client, pane, sentinelKey)
	if got := screen(t, client, pane); strings.Contains(got, "1") {
		t.Fatalf("pane %s shows a typed 1:\n%s", pane, got)
	}
}

func TestHookAbsentSocketIsSilentWithJunkArgs(t *testing.T) {
	t.Parallel()
	absent := filepath.Join(t.TempDir(), "absent.sock")
	out := runOrrery(t, exampleHookJSON, nil, "--socket", absent, "hook", "--junk", "-x", "extra")
	wantExit(t, out, 0)
	if out.stdout != "" || out.stderr != "" {
		t.Fatalf("hook printed stdout %q stderr %q, want nothing", out.stdout, out.stderr)
	}
}

func TestHookExitsSilentlyWhenGlobalFlagsFail(t *testing.T) {
	t.Parallel()
	socket := filepath.Join(t.TempDir(), "absent.sock")
	cases := []struct {
		name string
		args []string
	}{
		{name: "unknown flag before hook", args: []string{"--bogus", "hook"}},
		{name: "-L and -S together before hook", args: []string{
			"-L", "orrery-integration-unused", "-S", "/dev/null", "hook",
		}},
		{name: "flag value consumes hook", args: []string{"-L", "hook"}},
		{name: "socket twice and unknown flag before hook", args: []string{
			"--socket", socket, "--socket", socket, "--bogus", "hook", "--junk", "extra",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := runOrrery(t, exampleHookJSON, nil, tc.args...)
			wantExit(t, out, 0)
			if out.stdout != "" || out.stderr != "" {
				t.Fatalf("hook printed stdout %q stderr %q, want nothing", out.stdout, out.stderr)
			}
		})
	}
}

func TestListJSONPrintsPanes(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")

	out := runOrrery(t, "", nil, "-L", name, "list", "--json")
	wantExit(t, out, 0)
	if out.stderr != "" {
		t.Fatalf("list wrote stderr %q", out.stderr)
	}
	var panes []protocol.Pane
	if err := json.Unmarshal([]byte(out.stdout), &panes); err != nil {
		t.Fatalf("decode list output %q: %v", out.stdout, err)
	}
	if len(panes) != 1 || panes[0].ID != pane {
		t.Fatalf("panes %+v, want exactly pane %s", panes, pane)
	}
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("hostname: %v", err)
	}
	if panes[0].Host != host {
		t.Fatalf("pane host %q, want %q", panes[0].Host, host)
	}
	if panes[0].Session != "s1" {
		t.Fatalf("pane session %q, want s1", panes[0].Session)
	}
}

// seenDaemonEnv points orreryd's socket under the test's temp dir, so `orrery seen` never reaches the owner's
// live daemon. The socket has no listener here, which ReportSeen treats as no daemon.
func seenDaemonEnv(t *testing.T) []string {
	t.Helper()
	return []string{"ORRERY_SOCKET=" + filepath.Join(t.TempDir(), "orreryd.sock")}
}

func TestSeenSetsOption(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")

	before := time.Now().Unix()
	wantExit(t, runOrrery(t, "", seenDaemonEnv(t), "-L", name, "seen", "--pane", pane), 0)
	after := time.Now().Unix()

	got, ok, err := client.PaneOption(t.Context(), pane, protocol.OptionSeen)
	if err != nil {
		t.Fatalf("read %s: %v", protocol.OptionSeen, err)
	}
	if !ok {
		t.Fatalf("%s is unset after seen", protocol.OptionSeen)
	}
	seen, err := strconv.ParseInt(got, 10, 64)
	if err != nil {
		t.Fatalf("%s = %q, not a unix time: %v", protocol.OptionSeen, got, err)
	}
	if seen < before || seen > after {
		t.Fatalf("%s = %d, want between %d and %d", protocol.OptionSeen, seen, before, after)
	}
}

func TestSeenReportsSeenFrame(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")

	socket := filepath.Join(t.TempDir(), "orreryd.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { listener.Close() })

	frames := make(chan protocol.HookFrame, 1)
	failures := make(chan error, 1)
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			failures <- acceptErr
			return
		}
		defer conn.Close()
		frame, readErr := protocol.ReadFrame(conn)
		if readErr != nil {
			failures <- readErr
			return
		}
		frames <- frame
	}()

	wantExit(t, runOrrery(t, "", []string{"ORRERY_SOCKET=" + socket}, "-L", name, "seen", "--pane", pane), 0)

	got, ok, err := client.PaneOption(t.Context(), pane, protocol.OptionSeen)
	if err != nil {
		t.Fatalf("read %s: %v", protocol.OptionSeen, err)
	}
	if !ok {
		t.Fatalf("%s is unset after seen", protocol.OptionSeen)
	}
	wrote, err := strconv.ParseInt(got, 10, 64)
	if err != nil {
		t.Fatalf("%s = %q, not a unix time: %v", protocol.OptionSeen, got, err)
	}

	select {
	case frame := <-frames:
		if frame.TmuxPane != pane || frame.Seen != wrote {
			t.Fatalf("seen frame pane %q seen %d, want pane %q seen %d", frame.TmuxPane, frame.Seen, pane, wrote)
		}
	case err = <-failures:
		t.Fatalf("read seen frame: %v", err)
	}
}

func TestSendRefusesSendFlagsAfterKeys(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "cat")
	// The sentinel send refuses a pane whose foreground is still the shell that starts cat (see cli.ErrClaudeGone).
	waitForCommand(t, client, pane, "cat")

	refused := [][]string{
		{"--expect-question", "0000"},
		{"-expect-question=0000"},
		{"--text=example"},
		{"-text"},
		{"--keys"},
		{"-pane=" + pane},
	}
	for _, extra := range refused {
		args := append([]string{"-L", name, "send", "--pane", pane, "--keys", "1"}, extra...)
		out := runOrrery(t, "", nil, args...)
		wantExit(t, out, 2)
		if !strings.HasPrefix(out.stderr, "orrery: ") {
			t.Fatalf("args %v: stderr %q, want orrery: prefix", args, out.stderr)
		}
	}
	assertNothingTyped(t, client, name, pane)
}

func TestSendGuardedKeysRequireMatchingQuestion(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "printf '"+exampleQuestion+"\\n'; exec cat")
	if err := client.SetPaneOption(t.Context(), pane, protocol.OptionQuestion, exampleQuestion); err != nil {
		t.Fatalf("set question: %v", err)
	}
	waitForScreen(t, client, pane, exampleQuestion)
	// The send refuses a pane whose foreground is still the sh that printed the question (see cli.ErrClaudeGone).
	waitForCommand(t, client, pane, "cat")

	wrong := protocol.QuestionHash("example other question?")
	out := runOrrery(t, "", nil, "-L", name, "send", "--pane", pane, "--expect-question", wrong, "--keys", "1")
	wantExit(t, out, 3)
	if out.stdout != "" {
		t.Fatalf("refused send printed stdout %q", out.stdout)
	}
	assertNothingTyped(t, client, name, pane)

	right := protocol.QuestionHash(exampleQuestion)
	wantExit(t, runOrrery(t, "", nil, "-L", name, "send", "--pane", pane, "--expect-question", right,
		"--keys", "1"), 0)
	waitForScreen(t, client, pane, "1")
}

func TestDebugSummarizeWritesSummaryAndLabel(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")

	dir := t.TempDir()
	transcript := filepath.Join(dir, "transcript.jsonl")
	transcriptLines := `{"type":"user","message":{"role":"user","content":"example prompt"}}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"example reply"}]}}` + "\n"
	if err := os.WriteFile(transcript, []byte(transcriptLines), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}
	fakeClaude := filepath.Join(dir, "fake-claude.sh")
	script := "#!/bin/sh\ncat >/dev/null\nprintf 'summary: example session in progress\\nlabel: example task name\\n'\n"
	exectest.WriteFile(t, fakeClaude, []byte(script), 0o700)

	out := runOrrery(t, "", []string{"ANTHROPIC_BASE_URL=" + exampleContext},
		"-L", name, "debug", "summarize", "--pane", pane, "--transcript", transcript, "--claude", fakeClaude)
	wantExit(t, out, 0)
	if out.stdout != "" || out.stderr != "" {
		t.Fatalf("debug summarize printed stdout %q stderr %q, want nothing", out.stdout, out.stderr)
	}

	for option, want := range map[string]string{
		protocol.OptionSummary: "example session in progress",
		protocol.OptionLabel:   "example task name",
	} {
		got, ok, err := client.PaneOption(t.Context(), pane, option)
		if err != nil {
			t.Fatalf("read %s: %v", option, err)
		}
		if !ok || got != want {
			t.Fatalf("%s = %q (set %t), want %q", option, got, ok, want)
		}
	}
}

func TestDebugQueueReplayPrintsCountsOnly(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	project := filepath.Join(root, "example-project")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatalf("make project directory: %v", err)
	}
	// One interactive transcript: a typed enqueue that a remove delivers, then a turn end.
	transcriptLines := `{"type":"queue-operation","operation":"enqueue","timestamp":"2026-01-01T00:00:00Z",` +
		`"sessionId":"example-session","content":"example queued text"}` + "\n" +
		`{"type":"queue-operation","operation":"remove","timestamp":"2026-01-01T00:00:01Z",` +
		`"sessionId":"example-session","content":"example queued text","reason":"delivered_to_agent"}` + "\n" +
		`{"type":"system","subtype":"turn_duration","timestamp":"2026-01-01T00:00:02Z","durationMs":1000}` + "\n"
	if err := os.WriteFile(filepath.Join(project, "transcript.jsonl"), []byte(transcriptLines), 0o600); err != nil {
		t.Fatalf("write transcript: %v", err)
	}

	out := runOrrery(t, "", nil, "debug", "queue-replay", "--before", "2026-01-01T00:00:00Z", "--root", root)
	wantExit(t, out, 0)
	if out.stderr != "" {
		t.Fatalf("debug queue-replay stderr %q, want nothing", out.stderr)
	}
	want := "transcripts 1\n" +
		"typed 1\n" +
		"closed 1\n" +
		"never_taken_before 0\n" +
		"never_taken_after 0\n" +
		"other 0\n" +
		"falsified 0\n" +
		"idle_hidden 0\n" +
		"notices_typed 0\n"
	if out.stdout != want {
		t.Fatalf("debug queue-replay stdout %q, want %q", out.stdout, want)
	}
}

func TestDebugQueueReplayExitCodes(t *testing.T) {
	t.Parallel()
	const before = "2026-01-01T00:00:00Z"
	missingRoot := filepath.Join(t.TempDir(), "missing")
	cases := []struct {
		name string
		env  []string
		args []string
		code int
	}{
		{
			name: "no --root and HOME empty",
			env:  []string{"HOME="},
			args: []string{"debug", "queue-replay", "--before", before},
			code: 2,
		},
		{
			name: "root cannot be read",
			args: []string{"debug", "queue-replay", "--before", before, "--root", missingRoot},
			code: 1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := runOrrery(t, "", tc.env, tc.args...)
			wantExit(t, out, tc.code)
			if !strings.HasPrefix(out.stderr, "orrery: ") {
				t.Fatalf("stderr %q, want orrery: prefix", out.stderr)
			}
			if out.stdout != "" {
				t.Fatalf("failed debug queue-replay printed stdout %q, want nothing", out.stdout)
			}
		})
	}
}

func TestHookExitSilenceIsLimitedToHookCommands(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
	}{
		{name: "bad global flag before list", args: []string{"--bogus", "list", "--json"}},
		{name: "unknown subcommand naming hook", args: []string{"bogus", "hook"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := runOrrery(t, "", nil, tc.args...)
			wantExit(t, out, 2)
			if !strings.HasPrefix(out.stderr, "orrery: ") {
				t.Fatalf("stderr %q, want orrery: prefix", out.stderr)
			}
		})
	}
}

func TestUsageAndFailureExitCodes(t *testing.T) {
	t.Parallel()
	// No server is started here: every case exits before any tmux call.
	const name = "orrery-integration-unused"
	cases := []struct {
		name string
		args []string
		code int
	}{
		{name: "no subcommand", args: []string{}, code: 2},
		{name: "unknown subcommand", args: []string{"bogus"}, code: 2},
		{name: "both -L and -S", args: []string{"-L", name, "-S", "/dev/null", "list", "--json"}, code: 2},
		{name: "debug without subcommand", args: []string{"debug"}, code: 2},
		{name: "debug summarize without flags", args: []string{"debug", "summarize"}, code: 2},
		{name: "debug queue-replay without --before", args: []string{"debug", "queue-replay"}, code: 2},
		{
			name: "debug queue-replay with unparseable --before",
			args: []string{"debug", "queue-replay", "--before", "yesterday"},
			code: 2,
		},
		{
			name: "debug queue-replay with an extra argument",
			args: []string{"debug", "queue-replay", "--before", "2026-01-01T00:00:00Z", "extra"},
			code: 2,
		},
		{name: "list without --json is a runtime error", args: []string{"-L", name, "list"}, code: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := runOrrery(t, "", nil, tc.args...)
			wantExit(t, out, tc.code)
			if !strings.HasPrefix(out.stderr, "orrery: ") {
				t.Fatalf("stderr %q, want orrery: prefix", out.stderr)
			}
		})
	}
}

// Synthetic values for the end-to-end test. The proxy context is invented.
const (
	exampleContextName = "example-context"
	exampleProxyURL    = "https://proxy.example.com/ctx/" + exampleContextName
	exampleModel       = "example-model"
	exampleProjectName = "example-project"
	exampleTitle       = exampleProjectName + " · s1:0"
	exampleSummary     = "example summary"
	exampleLastMessage = "example last reply"
	exampleLabel       = "example label"
	exampleFollowUp    = "example follow-up reply"
	exampleExchanges   = 8 // exchanges in the transcript whose session gets its label
	labelPrompt        = "label: <3 to 4 words"
	exampleTranscript  = `{"type":"user","message":{"role":"user","content":"example prompt"}}` + "\n" +
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"example reply"}]}}` + "\n"
	// judgeNeededReply is the claude result line a judge run prints unless the test writes judgeReplyFile: a verdict
	// that the done needs the user. The other replies are the ones a test writes for the judge's other outcomes.
	judgeNeededReply = `{"type":"result","subtype":"success","is_error":false,` +
		`"structured_output":{"needed":true,"why":"example question"}}`
	judgeUnneededReply = `{"type":"result","subtype":"success","is_error":false,` +
		`"structured_output":{"needed":false,"why":"example finished work"}}`
	judgeFailedReply = `{"type":"result","subtype":"error_during_execution","is_error":true}`
	judgeReplyFile   = "judge-reply"
	// doneJudgeSchemaField is the property a done judge's schema requires and a closure judge's does not.
	doneJudgeSchemaField = `"needed"`
	// judgeRunScript answers a judge run, the one given --json-schema, with the reply in judgeReplyFile beside the fake
	// claude, or else judgeNeededReply, and marks the run done. Each fake claude runs it before it answers a summary.
	judgeRunScript = `case " $* " in
*" --json-schema "*)
	if [ -f "$D/` + judgeReplyFile + `" ]; then cat "$D/` + judgeReplyFile + `"; else printf '%s\n' '` +
		judgeNeededReply + `'; fi
	: > "$R/done"
	exit 0
	;;
esac
`
	// fakeClaudeScript stands in for the claude binary. Each run records its argv, the summarizer environment and
	// its stdin under calls/run.*, marks itself done, and replies with the summary line. A judge run replies with
	// its verdict instead.
	fakeClaudeScript = `#!/bin/sh
D=$(dirname "$0")
mkdir -p "$D/calls"
R=$(mktemp -d "$D/calls/run.XXXXXX")
printf '%s\n' "$@" > "$R/args"
env | grep -E '^(ANTHROPIC_BASE_URL|ORRERY_SUMMARIZER)=' > "$R/env"
cat > "$R/stdin"
` + judgeRunScript + `printf 'summary: example summary\n'
: > "$R/done"
`
	// labelFakeClaudeScript is fakeClaudeScript replying with a label line as well as the summary.
	labelFakeClaudeScript = `#!/bin/sh
D=$(dirname "$0")
mkdir -p "$D/calls"
R=$(mktemp -d "$D/calls/run.XXXXXX")
printf '%s\n' "$@" > "$R/args"
env | grep -E '^(ANTHROPIC_BASE_URL|ORRERY_SUMMARIZER)=' > "$R/env"
cat > "$R/stdin"
` + judgeRunScript + `printf 'summary: example summary\nlabel: example label\n'
: > "$R/done"
`
)

// notice is one notice the desk stream carried: its state, title and body.
type notice struct {
	state string
	title string
	body  string
}

// noticeReader is an `orrery notices` process relaying one daemon's notices socket. Its stdin is a pipe the test holds
// open, so the process keeps relaying until the reader closes it. Each line it prints is queued on lines in order, and
// lines closes once the process has exited, which it does when the stream ends.
type noticeReader struct {
	lines chan []byte
}

// startNoticeReader starts `orrery --socket socket notices` with env, waits for the stream's hello line, and stops the
// process at cleanup.
func startNoticeReader(t *testing.T, env []string, socket string) *noticeReader {
	t.Helper()
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatalf("make notices stdin: %v", err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatalf("make notices stdout: %v", err)
	}
	cmd := exec.Command(filepath.Join(os.Getenv(binDirEnv), "orrery"), "--socket", socket, "notices")
	cmd.Env = env
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	err = cmd.Start()
	// The child holds its own copies of these ends, so the parent's are closed here.
	if closeErr := errors.Join(stdinR.Close(), stdoutW.Close()); closeErr != nil {
		t.Fatalf("close notices pipe ends: %v", closeErr)
	}
	if err != nil {
		t.Fatalf("start orrery notices: %v", err)
	}
	done := make(chan struct{})
	go func() {
		// The exit status is not asserted: the stream's end is what tests wait for, and it is read from lines.
		_ = cmd.Wait()
		close(done)
	}()
	lines := make(chan []byte, 16)
	go func() {
		defer close(lines)
		defer stdoutR.Close()
		scanner := bufio.NewScanner(stdoutR)
		for scanner.Scan() {
			lines <- append([]byte(nil), scanner.Bytes()...)
		}
	}()
	t.Cleanup(func() {
		if closeErr := stdinW.Close(); closeErr != nil {
			t.Errorf("close notices stdin: %v", closeErr)
		}
		select {
		case <-done:
		case <-time.After(cleanupGrace):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	r := &noticeReader{lines: lines}
	if hello := r.receive(t); hello.Kind != deskstream.KindHello {
		t.Fatalf("first notices line %+v, want kind %q", hello, deskstream.KindHello)
	}
	return r
}

// receive returns the next line the stream sent, failing the test if the stream ends first. It has no deadline of its
// own.
func (r *noticeReader) receive(t *testing.T) deskstream.Line {
	t.Helper()
	raw, ok := <-r.lines
	if !ok {
		t.Fatal("notices stream ended before its next line")
	}
	return decodeLine(t, raw)
}

// finish waits until the stream has ended and returns the notices not yet read. It has no deadline of its own.
// A test calls it after orreryd exits, since orreryd's streams end when it does.
func (r *noticeReader) finish(t *testing.T) []notice {
	t.Helper()
	var got []notice
	for {
		raw, ok := <-r.lines
		if !ok {
			return got
		}
		got = append(got, noticeOf(t, decodeLine(t, raw)))
	}
}

// decodeLine decodes one line of the desk stream.
func decodeLine(t *testing.T, raw []byte) deskstream.Line {
	t.Helper()
	var line deskstream.Line
	if err := json.Unmarshal(raw, &line); err != nil {
		t.Fatalf("decode notices line %q: %v", raw, err)
	}
	return line
}

// noticeOf returns the notice a stream line carries, failing the test if the line is not a notice.
func noticeOf(t *testing.T, line deskstream.Line) notice {
	t.Helper()
	if line.Kind != deskstream.KindNotice {
		t.Fatalf("notices line %+v, want kind %q", line, deskstream.KindNotice)
	}
	return notice{state: line.State, title: line.Title, body: line.Body}
}

// nextNotice returns the next notice the stream sent. It has no deadline of its own.
func nextNotice(t *testing.T, r *noticeReader) notice {
	t.Helper()
	return noticeOf(t, r.receive(t))
}

// readOption returns the pane-scoped option name on pane, or "" when it is unset.
func readOption(t *testing.T, client *tmuxctl.Client, pane, name string) string {
	t.Helper()
	got, _, err := client.PaneOption(t.Context(), pane, name)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return got
}

// waitForOption polls pane until option reads want, for an option that daemon writes on its own time, such as a summary
// run's. It has no deadline of its own, and fails at once when daemon exits first and option still does not read want.
// A registry update's options are applied a moment after the update is written, so a test waits for them here too.
// requireOption reads an option that is already set.
func waitForOption(t *testing.T, daemon *orreryProcess, client *tmuxctl.Client, pane, name, want string) {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for readOption(t, client, pane, name) != want {
		select {
		case <-daemon.done:
			if got := readOption(t, client, pane, name); got != want {
				t.Fatalf("%s exited with %s = %q on %s, want %q; stderr %q",
					daemon.name, name, got, pane, want, daemon.stderr.String())
			}
			return
		case <-ticker.C:
			stopIfFailed(t)
		}
	}
}

// requireOption fails the test unless pane's option reads want.
func requireOption(t *testing.T, client *tmuxctl.Client, pane, name, want string) {
	t.Helper()
	if got := readOption(t, client, pane, name); got != want {
		t.Fatalf("%s = %q on %s, want %q", name, got, pane, want)
	}
}

// finishedRuns returns the fake claude run directories under dir that have marked themselves done.
func finishedRuns(t *testing.T, dir string) []string {
	t.Helper()
	runs, err := filepath.Glob(filepath.Join(dir, "calls", "run.*"))
	if err != nil {
		t.Fatalf("glob runs: %v", err)
	}
	var done []string
	for _, run := range runs {
		if _, statErr := os.Stat(filepath.Join(run, "done")); statErr == nil {
			done = append(done, run)
		}
	}
	return done
}

// judgeRuns returns the finished fake claude runs under dir that judged a done: those given --json-schema with the
// done judge's schema, whose answer is needed. A closure judge run is given --json-schema too, and is not one.
func judgeRuns(t *testing.T, dir string) []string {
	t.Helper()
	var judges []string
	for _, run := range finishedRuns(t, dir) {
		args := readLines(t, filepath.Join(run, "args"))
		at := slices.Index(args, "--json-schema")
		if at >= 0 && at+1 < len(args) && strings.Contains(args[at+1], doneJudgeSchemaField) {
			judges = append(judges, run)
		}
	}
	return judges
}

// writeJudgeReply makes the fake claude beside dir answer its judge runs with reply.
func writeJudgeReply(t *testing.T, dir, reply string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, judgeReplyFile), reply, 0o600)
}

// waitForRunWithStdin polls until a finished fake claude run that is not a judge run received stdin containing text,
// and returns that run's directory. A done's judge run reads the Stop's last message as the summarizer's run does, and
// carries --json-schema, which no summary or intent run does.
func waitForRunWithStdin(t *testing.T, dir, text string) string {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		for _, run := range finishedRuns(t, dir) {
			if slices.Contains(readLines(t, filepath.Join(run, "args")), "--json-schema") {
				continue
			}
			stdin, err := os.ReadFile(filepath.Join(run, "stdin"))
			if err != nil {
				t.Fatalf("read run stdin: %v", err)
			}
			if strings.Contains(string(stdin), text) {
				return run
			}
		}
		stopIfFailed(t)
		<-ticker.C
	}
}

// waitForFinishedRuns polls until n fake claude runs under dir have marked themselves done. It has no deadline of
// its own.
func waitForFinishedRuns(t *testing.T, dir string, n int) {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		if len(finishedRuns(t, dir)) >= n {
			return
		}
		stopIfFailed(t)
		<-ticker.C
	}
}

// readLines returns the lines of the file at path.
func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// hasPair reports whether args holds flag immediately followed by value.
func hasPair(args []string, flag, value string) bool {
	for i := range len(args) - 1 {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

// assertSummaryRun fails unless the fake claude run got --model model, the session's base URL, and the summarizer
// sentinel.
func assertSummaryRun(t *testing.T, run, model string) {
	t.Helper()
	args := readLines(t, filepath.Join(run, "args"))
	if !hasPair(args, "--model", model) {
		t.Fatalf("claude argv %q, want --model %s", args, model)
	}
	env := readLines(t, filepath.Join(run, "env"))
	for _, want := range []string{
		"ANTHROPIC_BASE_URL=" + exampleProxyURL,
		protocol.EnvSummarizer + "=" + protocol.SummarizerValue,
	} {
		if !slices.Contains(env, want) {
			t.Fatalf("claude environment %q lacks %s", env, want)
		}
	}
}

func TestOrrerydDrivesHooksEndToEnd(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")

	dir := t.TempDir()
	fakeClaude := filepath.Join(dir, "fake-claude.sh")
	exectest.WriteFile(t, fakeClaude, []byte(fakeClaudeScript), 0o700)
	project := filepath.Join(dir, exampleProjectName)
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatalf("make project: %v", err)
	}
	socket := filepath.Join(dir, "orreryd.sock")

	daemon := startBinary(t, "orreryd", scrubbedEnv("XDG_STATE_HOME="+t.TempDir(), "HOME="+dir),
		append(sessionFlags(t), "-L", name, "--socket", socket, "--judge-delay", judgeDelay,
			"--claude", fakeClaude, "--summary-model", exampleContextName+"="+exampleModel)...)
	daemon.waitForListener(t, socket)
	notices := startNoticeReader(t, scrubbedEnv(), socket)

	session := startClaudeSession(t, client, dir, pane, project)
	session.appendTranscript(t, exampleTranscript)
	session.setStatus(t, paneregistry.StatusBusy, "")
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWorking))
	waitForOption(t, daemon, client, pane, protocol.OptionSummary, exampleSummary)
	runs := finishedRuns(t, dir)
	if len(runs) != 1 {
		t.Fatalf("finished claude runs %v, want exactly one", runs)
	}
	// The node runs the pane's summaries with no --summary-model mapping, as every host's node does, so the default model.
	assertSummaryRun(t, runs[0], protocol.DefaultSummaryModel)

	session.appendTranscript(t, toolUseLine(t, "toolu_example", "example-tool", map[string]any{"command": "example"}))
	session.setStatus(t, paneregistry.StatusWaiting, paneregistry.WaitingPermission)
	waiting := nextNotice(t, notices)
	question := readOption(t, client, pane, protocol.OptionQuestion)
	want := notice{state: string(protocol.StateWaiting), title: exampleTitle, body: question}
	if question == "" || waiting != want {
		t.Fatalf("waiting notice %+v, want state waiting, title %q, body %q", waiting, exampleTitle, question)
	}

	session.appendTranscript(t, assistantTextLine(t, exampleLastMessage))
	session.setStatus(t, paneregistry.StatusIdle, "")
	done := nextNotice(t, notices)
	if done != (notice{state: string(protocol.StateDone), title: exampleTitle, body: exampleSummary}) {
		t.Fatalf("done notice %+v, want state done, title %q, body %q", done, exampleTitle, exampleSummary)
	}
	waitForRunWithStdin(t, dir, exampleLastMessage)

	// The summarizer's own session changes nothing: its waiting entry must not bind the pane that is done, since a
	// leaked one would notify from that pane. A sentinel session in a second pane then waits for permission and notifies
	// exactly once, and its waiting state marks the sentinel applied. orreryd reads registry entries in order, so the
	// summarizer's entry was read before the sentinel's.
	sentinelPane := splitPane(t, client, pane, "sleep 300")
	summarizer := startClaudeSession(t, client, dir, pane, project,
		protocol.EnvSummarizer+"="+protocol.SummarizerValue)
	summarizer.appendTranscript(t,
		toolUseLine(t, "toolu_summarizer", "example-summarizer-tool", map[string]any{"command": "example"}))
	summarizer.setStatus(t, paneregistry.StatusWaiting, paneregistry.WaitingPermission)
	sentinel := startClaudeSession(t, client, dir, sentinelPane, project)
	sentinel.appendTranscript(t,
		toolUseLine(t, "toolu_sentinel", "example-sentinel-tool", map[string]any{"command": "example"}))
	sentinel.setStatus(t, paneregistry.StatusWaiting, paneregistry.WaitingPermission)
	waitForOption(t, daemon, client, sentinelPane, protocol.OptionState, string(protocol.StateWaiting))
	// The pane's state is written before its transition reaches orreryd, so the sentinel's question is awaited on the
	// stream rather than stopping orreryd at the state. It is the first notice after the done: a summarizer's leaked
	// notice, read first, would come before it and fail this check.
	sentinelQuestion := nextNotice(t, notices)
	if sentinelQuestion.state != string(protocol.StateWaiting) || sentinelQuestion.title != exampleTitle ||
		!strings.Contains(sentinelQuestion.body, "example-sentinel-tool") {
		t.Fatalf(
			"notice after the done %+v, want the sentinel question, state waiting, title %q",
			sentinelQuestion,
			exampleTitle,
		)
	}

	// orreryd writes every queued notice to its open streams before it exits, so once the stream has ended the reader
	// holds every notice the run produced.
	wantExit(t, daemon.stop(t), 0)
	if got := notices.finish(t); len(got) != 0 {
		t.Fatalf("notices after the sentinel question %+v, want none", got)
	}
}

// writeFile writes content to path with perm, failing the test on error.
func writeFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	// Many of the files are programs a test runs, so each is written as exectest writes one: no parallel test's fork
	// can hold it open for writing when it is exec'd (ETXTBSY).
	exectest.WriteFile(t, path, []byte(content), perm)
}

// sessionFlags returns the flags that enable the session service of an orreryd a test starts. Panes reach orreryd only
// through the controller's node, which reports them and reads the desk through sessions.sock, so a test that drives
// hooks and expects their notices, summaries or desk streams starts its orreryd with these.
func sessionFlags(t *testing.T) []string {
	t.Helper()
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	return []string{"--sessions", "--session-shell", shell}
}

// startSummaryDaemon starts orreryd on a socket in a fresh directory, with script as the summarizer's claude binary,
// and waits for its listener. It returns the daemon, its socket, and the directory that holds the fake claude's runs.
func startSummaryDaemon(t *testing.T, server, script string) (*orreryProcess, string, string) {
	t.Helper()
	dir := t.TempDir()
	fakeClaude := filepath.Join(dir, "fake-claude.sh")
	writeFile(t, fakeClaude, script, 0o700)
	socket := filepath.Join(dir, "orreryd.sock")
	// HOME is dir, so the daemon's session registry is the test's own and not the developer's.
	daemon := startBinary(t, "orreryd", scrubbedEnv("XDG_STATE_HOME="+dir, "HOME="+dir),
		slices.Concat([]string{"-L", server, "--socket", socket, "--judge-delay", judgeDelay,
			"--claude", fakeClaude, "--summary-model", exampleContextName + "=" + exampleModel}, sessionFlags(t))...)
	daemon.waitForListener(t, socket)
	return daemon, socket, dir
}

func TestOrrerydForgetsPaneOnSessionEnd(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	daemon, _, dir := startSummaryDaemon(t, name, gatedFakeClaudeScript)
	session := startClaudeSession(t, client, dir, pane, dir)
	session.appendTranscript(t, exampleTranscript)

	// The busy entry starts the pane's summary run, which the fake holds, and the idle entry's request waits behind it.
	// The session's end forgets the pane while the run is held, and the run is released only then, so it finishes for a
	// forgotten pane.
	session.setStatus(t, paneregistry.StatusBusy, "")
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWorking))
	// The fake reads its stdin before it waits for the release file, so a summary run that has received the transcript
	// is the working summary, held in flight and not yet replied.
	held := waitForHeldRun(t, dir, "example prompt")
	session.appendTranscript(t, assistantTextLine(t, exampleLastMessage))
	session.setStatus(t, paneregistry.StatusIdle, "")
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateDone))
	session.end(t)
	waitForOption(t, daemon, client, pane, protocol.OptionState, "")

	// The sentinel is a distinct session on a second pane of the same server, node and registry. The node processes
	// updates serially, so once the sentinel's waiting state is applied, the original pane's session end has been
	// processed, and its Forget with it. The original pane stays unbound.
	sentinelPane := splitPane(t, client, pane, "sleep 300")
	sentinel := startClaudeSession(t, client, dir, sentinelPane, dir)
	sentinel.appendTranscript(t,
		toolUseLine(t, "toolu_sentinel", "example-sentinel-tool", map[string]any{"command": "example"}))
	sentinel.setStatus(t, paneregistry.StatusWaiting, paneregistry.WaitingPermission)
	waitForOption(t, daemon, client, sentinelPane, protocol.OptionState, string(protocol.StateWaiting))
	if _, err := os.Stat(filepath.Join(held, "done")); err == nil {
		t.Fatalf("held summary run %s finished before the release file", held)
	}
	requireOption(t, client, pane, protocol.OptionSummary, "")
	t.Log("held summary, session ended, sentinel applied before release")

	writeFile(t, filepath.Join(dir, summaryReleaseFile), "", 0o600)
	// Once the controller's node has logged that it dropped the run's reply, the run can write nothing, and the Stop's
	// request went with the SessionEnd, so no later run writes either. The node runs the pane's summaries, not orreryd.
	daemon.node.waitForForgottenRun(t, client, pane)
	for _, option := range []string{protocol.OptionSummary, protocol.OptionLabel} {
		requireOption(t, client, pane, option, "")
	}
	t.Log("forgotten reply dropped, summary and label empty")
	wantExit(t, daemon.stop(t), 0)
}

// waitForHeldRun polls until a fake claude run that is not a judge run has received stdin containing text and has not
// marked itself done, and returns that run's directory. The gated fake reads its stdin before it waits for the release
// file, so such a run is a summary run in flight and held. It has no deadline of its own.
func waitForHeldRun(t *testing.T, dir, text string) string {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		runs, err := filepath.Glob(filepath.Join(dir, "calls", "run.*"))
		if err != nil {
			t.Fatalf("glob runs: %v", err)
		}
		for _, run := range runs {
			stdin, err := os.ReadFile(filepath.Join(run, "stdin"))
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				t.Fatalf("read run stdin: %v", err)
			}
			if !strings.Contains(string(stdin), text) {
				continue
			}
			if slices.Contains(readLines(t, filepath.Join(run, "args")), "--json-schema") {
				continue
			}
			if _, statErr := os.Stat(filepath.Join(run, "done")); errors.Is(statErr, os.ErrNotExist) {
				return run
			}
		}
		stopIfFailed(t)
		<-ticker.C
	}
}

// waitForForgottenRun waits until p logs summary.ForgottenRunLog for pane, which it does once a run in flight at the
// pane's SessionEnd has finished and written nothing. It has no deadline of its own, and fails at once when the run
// ends any other way: p logs summary.FailedRunLog for pane, or the run writes the pane's summary, or p exits.
func (p *orreryProcess) waitForForgottenRun(t *testing.T, client *tmuxctl.Client, pane string) {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		for line := range strings.SplitSeq(p.stderr.String(), "\n") {
			if !strings.Contains(line, "pane="+pane) {
				continue
			}
			if strings.Contains(line, summary.ForgottenRunLog) {
				return
			}
			if strings.Contains(line, summary.FailedRunLog) {
				t.Fatalf("the summary run of forgotten pane %s failed: %s", pane, line)
			}
		}
		if got := readOption(t, client, pane, protocol.OptionSummary); got != "" {
			t.Fatalf("%s = %q on forgotten pane %s; stderr %q", protocol.OptionSummary, got, pane, p.stderr.String())
		}
		select {
		case <-p.done:
			t.Fatalf("%s exited before it logged %q for pane %s; stderr %q", p.name, summary.ForgottenRunLog, pane,
				p.stderr.String())
		case <-ticker.C:
			stopIfFailed(t)
		}
	}
}

func TestOrrerydAsksLabelAfterSessionEnd(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	daemon, _, dir := startSummaryDaemon(t, name, labelFakeClaudeScript)

	// The first session is labeled by its first run, which its busy entry starts at exampleExchanges exchanges.
	first := startClaudeSession(t, client, dir, pane, dir)
	first.appendTranscript(t, strings.Repeat(exampleTranscript, exampleExchanges))
	first.setStatus(t, paneregistry.StatusBusy, "")
	waitForOption(t, daemon, client, pane, protocol.OptionLabel, exampleLabel)
	first.appendTranscript(t, assistantTextLine(t, exampleLastMessage))
	first.setStatus(t, paneregistry.StatusIdle, "")
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateDone))
	first.end(t)
	waitForOption(t, daemon, client, pane, protocol.OptionLabel, "")

	// The next session has one exchange, far below the first session's label count, yet its first run asks for a label.
	// Its entry starts waiting rather than busy: a busy entry's summary request falls within the throttle of the first
	// session's runs, which Forget does not reset, and a throttled request runs nothing. The stop is not throttled, so
	// its run is the session's first, and that run asks for the label.
	next := startClaudeSession(t, client, dir, pane, dir)
	next.appendTranscript(t, exampleTranscript)
	next.setStatus(t, paneregistry.StatusWaiting, paneregistry.WaitingInput)
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateWaiting))
	next.appendTranscript(t, assistantTextLine(t, exampleFollowUp))
	next.setStatus(t, paneregistry.StatusIdle, "")
	run := waitForRunWithStdin(t, dir, exampleFollowUp)
	stdin, err := os.ReadFile(filepath.Join(run, "stdin"))
	if err != nil {
		t.Fatalf("read run stdin: %v", err)
	}
	if !strings.Contains(string(stdin), labelPrompt) {
		t.Fatalf("next session's run stdin lacks %q; stdin %q", labelPrompt, stdin)
	}
	waitForOption(t, daemon, client, pane, protocol.OptionState, string(protocol.StateDone))
	wantExit(t, daemon.stop(t), 0)
}

// waitUntil polls ok until it reports true. It has no deadline of its own.
func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for !ok() {
		stopIfFailed(t)
		<-ticker.C
	}
}

// viewer is a tmux client attached to session s1 of a private server. The client runs under script in outerPane
// on a second private server, so keys sent to outerPane reach the client.
type viewer struct {
	inner     *tmuxctl.Client
	outer     *tmuxctl.Client
	outerPane string
}

// attachViewer attaches a client to session s1 of the server named innerName, and waits until that server lists it.
func attachViewer(t *testing.T, inner *tmuxctl.Client, innerName string) viewer {
	t.Helper()
	outer, _ := newServer(t)
	attach := fmt.Sprintf("script -qfc 'env -u TMUX tmux -L %s attach -t s1' /dev/null", innerName)
	if _, err := outer.Run(t.Context(), "-f", noConfig, "new-session", "-d", "-s", "o1",
		"-c", t.TempDir(), attach); err != nil {
		t.Fatalf("outer new-session: %v", err)
	}
	pane, err := outer.Run(t.Context(), "list-panes", "-t", "o1", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("outer list-panes: %v", err)
	}
	detachFirst(t, inner, outer, strings.TrimSpace(pane))
	waitUntil(t, func() bool {
		out, listErr := inner.Run(t.Context(), "list-clients", "-F", "#{client_name}")
		if listErr != nil {
			t.Fatalf("list-clients: %v", listErr)
		}
		return strings.TrimSpace(out) != ""
	})

	return viewer{inner: inner, outer: outer, outerPane: strings.TrimSpace(pane)}
}

// detachFirst makes the viewer's client detach from inner before the outer server's cleanup kills it. Killed first, the
// outer server takes away the pane of script while its client is still attached, and script takes seconds to exit.
// The outer pane stays once script exits, so the outer server keeps running until its own cleanup, and the cleanup
// here returns once script has exited.
func detachFirst(t *testing.T, inner, outer *tmuxctl.Client, pane string) {
	t.Helper()
	if _, err := outer.Run(t.Context(), "set-option", "-w", "-t", pane, "remain-on-exit", "on"); err != nil {
		t.Fatalf("outer remain-on-exit: %v", err)
	}
	pid, err := outer.Run(t.Context(), "display-message", "-p", "-t", pane, "#{pane_pid}")
	if err != nil {
		t.Fatalf("outer pane_pid: %v", err)
	}
	pgid, err := strconv.Atoi(strings.TrimSpace(pid))
	if err != nil {
		t.Fatalf("outer pane_pid %q: %v", pid, err)
	}
	t.Cleanup(func() {
		if _, detachErr := inner.Run(context.Background(), "detach-client", "-s", "s1"); detachErr != nil {
			t.Errorf("detach the viewer's client: %v", detachErr)
			return
		}
		tmuxtest.WaitGroupGone(pgid, nil)
	})
}

// clientActivity returns the latest client_activity among the clients of the server behind client, or 0 when none.
func clientActivity(t *testing.T, client *tmuxctl.Client) int64 {
	t.Helper()
	out, err := client.Run(t.Context(), "list-clients", "-F", "#{client_activity}")
	if err != nil {
		t.Fatalf("list-clients: %v", err)
	}
	var latest int64
	for line := range strings.SplitSeq(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		n, parseErr := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
		if parseErr != nil {
			t.Fatalf("client_activity %q: %v", line, parseErr)
		}
		latest = max(latest, n)
	}
	return latest
}

// typeKey types one key through the outer pane and waits until the server records the client's input. Activity has
// one-second resolution, so the clock must first pass the client's last activity for the new one to differ.
func (v viewer) typeKey(t *testing.T) {
	t.Helper()
	baseline := clientActivity(t, v.inner)
	waitUntil(t, func() bool {
		return time.Now().Unix() > baseline
	})

	if _, err := v.outer.Run(t.Context(), "send-keys", "-t", v.outerPane, "-l", "x"); err != nil {
		t.Fatalf("send-keys to outer pane: %v", err)
	}
	waitUntil(t, func() bool {
		return clientActivity(t, v.inner) > baseline
	})
}

// TestOrrerydMarksViewedPaneSeenOnDone drives the built orreryd while a client shows window 0 of s1 and has just
// typed. paneA in window 0 is marked seen when it finishes. paneB in window 1, which the client does not show, stays
// unseen when it finishes.
func TestOrrerydMarksViewedPaneSeenOnDone(t *testing.T) {
	t.Parallel()
	inner, name := newServer(t)
	paneA := startPane(t, inner, "sleep 300")
	if _, err := inner.Run(t.Context(), "new-window", "-d", "-t", "s1:1", "sleep 300"); err != nil {
		t.Fatalf("new-window: %v", err)
	}
	out, err := inner.Run(t.Context(), "list-panes", "-t", "s1:1", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("list-panes window 1: %v", err)
	}
	paneB := strings.TrimSpace(out)

	view := attachViewer(t, inner, name)
	daemon, _, dir := startSummaryDaemon(t, name, fakeClaudeScript)
	sessionA := startClaudeSession(t, inner, dir, paneA, dir)
	sessionA.appendTranscript(t, exampleTranscript)
	sessionB := startClaudeSession(t, inner, dir, paneB, dir)
	sessionB.appendTranscript(t, exampleTranscript)
	view.typeKey(t)

	// paneB finishes first. The observer runs under the daemon's lock, and the updates for paneA wait for that lock, so
	// paneA's seen mark cannot land before paneB's observer has returned.
	sessionB.setStatus(t, paneregistry.StatusBusy, "")
	waitForOption(t, daemon, inner, paneB, protocol.OptionState, string(protocol.StateWorking))
	sessionB.appendTranscript(t, assistantTextLine(t, exampleLastMessage))
	sessionB.setStatus(t, paneregistry.StatusIdle, "")
	waitForOption(t, daemon, inner, paneB, protocol.OptionState, string(protocol.StateDone))

	sessionA.setStatus(t, paneregistry.StatusBusy, "")
	waitForOption(t, daemon, inner, paneA, protocol.OptionState, string(protocol.StateWorking))
	sessionA.appendTranscript(t, assistantTextLine(t, exampleLastMessage))
	sessionA.setStatus(t, paneregistry.StatusIdle, "")
	waitForOption(t, daemon, inner, paneA, protocol.OptionState, string(protocol.StateDone))
	waitUntil(t, func() bool {
		return readOption(t, inner, paneA, protocol.OptionSeen) != ""
	})

	if got := readOption(t, inner, paneB, protocol.OptionSeen); got != "" {
		t.Fatalf("%s on the pane in a window the client does not show = %q, want unset", protocol.OptionSeen, got)
	}
}

func TestOrrerydUsageExitCodes(t *testing.T) {
	t.Parallel()
	// Every case exits before any tmux call or socket use, so the socket below is never created.
	socket := filepath.Join(t.TempDir(), "orreryd.sock")
	cases := []struct {
		name string
		args []string
	}{
		{name: "no socket", args: []string{"-L", "orrery-integration-unused"}},
		{name: "summary model without =", args: []string{"--socket", socket, "--summary-model", exampleContextName}},
		{name: "summary model with empty context", args: []string{
			"--socket", socket, "--summary-model", "=" + exampleModel,
		}},
		{name: "summary model with empty model", args: []string{
			"--socket", socket, "--summary-model", exampleContextName + "=",
		}},
		{name: "summary model repeated", args: []string{
			"--socket", socket,
			"--summary-model", exampleContextName + "=" + exampleModel,
			"--summary-model", exampleContextName + "=other-model",
		}},
		{name: "-L and -S", args: []string{
			"--socket", socket, "-L", "orrery-integration-unused", "-S", "/dev/null",
		}},
		{name: "unexpected argument", args: []string{"--socket", socket, "extra"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := runCommand(t, "orreryd", "", scrubbedEnv("XDG_STATE_HOME="+t.TempDir()), tc.args...)
			wantExit(t, out, 2)
			if !strings.HasPrefix(out.stderr, "orreryd: ") {
				t.Fatalf("stderr %q, want orreryd: prefix", out.stderr)
			}
		})
	}
}

// clientRow is one client of a tmux server as list-clients reports it.
type clientRow struct {
	tty     string
	session string
	width   int
	height  int
}

// clientRows lists each client of the server behind client with the session it shows and its size.
func clientRows(t *testing.T, client *tmuxctl.Client) []clientRow {
	t.Helper()
	out, err := client.Run(t.Context(), "list-clients", "-F",
		"#{client_tty} #{client_session} #{client_width} #{client_height}")
	if err != nil {
		t.Fatalf("list-clients: %v", err)
	}
	var rows []clientRow
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 4 {
			t.Fatalf("list-clients line %q: want 4 fields", line)
		}
		width, widthErr := strconv.Atoi(fields[2])
		if widthErr != nil {
			t.Fatalf("list-clients width in %q: %v", line, widthErr)
		}
		height, heightErr := strconv.Atoi(fields[3])
		if heightErr != nil {
			t.Fatalf("list-clients height in %q: %v", line, heightErr)
		}
		rows = append(rows, clientRow{tty: fields[0], session: fields[1], width: width, height: height})
	}
	return rows
}

// attachClient starts a client of cols by rows on session of the server named name, through script, and returns
// its tty once the server lists it. The client stays attached until cleanup.
func attachClient(t *testing.T, client *tmuxctl.Client, name, session string, cols, rows int) string {
	t.Helper()
	known := knownClients(t, client)
	sc := startScript(t, fmt.Sprintf("stty cols %d rows %d; env -u TMUX tmux -L %s attach -t %s", cols, rows, name,
		session))
	return waitForNewClient(t, client, session, known, sc)
}

// knownClients returns the ttys of the clients the server behind client lists now.
func knownClients(t *testing.T, client *tmuxctl.Client) map[string]bool {
	t.Helper()
	known := map[string]bool{}
	for _, row := range clientRows(t, client) {
		known[row.tty] = true
	}
	return known
}

// waitForNewClient waits until the server behind client lists a client attached to session that known does not hold,
// and returns its tty. sc is the run that attaches it. It has no deadline of its own, and fails at once when sc exits
// first, or when the new client attached to another session, which it does not leave on its own.
func waitForNewClient(t *testing.T, client *tmuxctl.Client, session string, known map[string]bool,
	sc *scriptClient) string {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		for _, row := range clientRows(t, client) {
			if known[row.tty] {
				continue
			}
			if row.session != session {
				t.Fatalf("new client %s attached to %s, want %s; output %q", row.tty, row.session, session,
					sc.output.String())
			}
			return row.tty
		}
		select {
		case <-sc.done:
			t.Fatalf("the client exited before the server listed it on %s; output %q", session, sc.output.String())
		case <-ticker.C:
			stopIfFailed(t)
		}
	}
}

// scriptClient is a command run under script on a terminal of its own, such as a tmux client. done closes once script
// has exited, and output holds what the terminal printed, the command's errors among it.
type scriptClient struct {
	done   chan struct{}
	output lockedBuffer
}

// startScript runs command under script with env, its stdin a pipe held open until cleanup, and returns the run.
func startScript(t *testing.T, command string, env ...string) *scriptClient {
	t.Helper()
	sc := &scriptClient{done: make(chan struct{})}
	cmd := exec.CommandContext(t.Context(), "script", "-qfc", command, "/dev/null")
	cmd.Env = scrubbedEnv(append([]string{"TERM=xterm-256color"}, env...)...)
	cmd.Stdout = &sc.output
	cmd.Stderr = &sc.output
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatalf("start client: %v", err)
	}
	go func() {
		_ = cmd.Wait()
		close(sc.done)
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		<-sc.done
	})
	return sc
}

// popupError returns an error unless the invoking and other clients still show session, and a client shows the
// popup session name at a size smaller than the invoking client. A popup drawn on the other client is sized from
// that larger client, so it fails the size check.
func popupError(t *testing.T, client *tmuxctl.Client, name, session, invokingTTY, otherTTY string) error {
	t.Helper()
	var invoking, other, popup *clientRow
	rows := clientRows(t, client)
	for i := range rows {
		switch {
		case rows[i].tty == invokingTTY:
			invoking = &rows[i]
		case rows[i].tty == otherTTY:
			other = &rows[i]
		case rows[i].session == name:
			popup = &rows[i]
		}
	}
	if invoking == nil || other == nil {
		return fmt.Errorf("invoking %s or other %s client not listed in %v", invokingTTY, otherTTY, rows)
	}
	if invoking.session != session {
		return fmt.Errorf("invoking client %s moved to session %s", invokingTTY, invoking.session)
	}
	if other.session != session {
		return fmt.Errorf("other client %s moved to session %s", otherTTY, other.session)
	}
	if popup == nil {
		return fmt.Errorf("no client attached to %s in %v", name, rows)
	}
	if popup.width >= invoking.width || popup.height >= invoking.height {
		return fmt.Errorf("popup client is %dx%d, not smaller than invoking client %dx%d",
			popup.width, popup.height, invoking.width, invoking.height)
	}
	return nil
}

func TestShellOpensPopupOnInvokingClient(t *testing.T) {
	t.Parallel()
	// Synthetic directory names. Each holds a character that tmux would expand in a -c argument or a command
	// string if the argument were not escaped.
	dirNames := []string{"example dir", "example#(id)", "example#{session_name}"}
	for _, dirName := range dirNames {
		t.Run(dirName, func(t *testing.T) {
			// Each case has its own tmux server, clients and directory.
			t.Parallel()
			client, name := newServer(t)
			startPane(t, client, "sleep 300")
			dir := filepath.Join(t.TempDir(), dirName)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatalf("make directory: %v", err)
			}
			invoking := attachClient(t, client, name, "s1", 80, 24)
			other := attachClient(t, client, name, "s1", 200, 60)

			wantExit(t, runOrrery(t, "", nil, "-L", name, "shell", "--dir", dir, "--client", invoking), 0)

			sessionName := shell.Name(dir)
			if _, err := client.Run(t.Context(), "has-session", "-t", "="+sessionName); err != nil {
				t.Fatalf("shell session %s: %v", sessionName, err)
			}
			got, err := client.Run(t.Context(), "show-options", "-v", "-t", "="+sessionName+":", protocol.OptionDir)
			if err != nil {
				t.Fatalf("read %s: %v", protocol.OptionDir, err)
			}
			if strings.TrimSpace(got) != dir {
				t.Fatalf("%s = %q, want %q", protocol.OptionDir, strings.TrimSpace(got), dir)
			}
			waitUntil(t, func() bool {
				return popupError(t, client, sessionName, "s1", invoking, other) == nil
			})
		})
	}
}

func TestShellRefusesBadCommandLines(t *testing.T) {
	t.Parallel()
	// Every case exits before any tmux call that needs a server, so the server name below is never started.
	const name = "orrery-integration-unused"
	cases := []struct {
		name string
		args []string
	}{
		{name: "missing --dir", args: []string{"shell", "--client", "/dev/pts/example"}},
		{name: "missing --client", args: []string{"shell", "--dir", "/example/dir"}},
		{name: "stray argument", args: []string{
			"shell", "--dir", "/example/dir", "--client", "/dev/pts/example", "extra",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out := runOrrery(t, "", nil, append([]string{"-L", name}, tc.args...)...)
			wantExit(t, out, 2)
			if !strings.Contains(out.stderr, "usage: orrery") ||
				!strings.Contains(out.stderr, "shell --dir DIR --client TTY") {
				t.Fatalf("stderr %q, want usage text listing shell --dir DIR --client TTY", out.stderr)
			}
		})
	}
}

func TestShellRelativeDirExitsOneWithoutSession(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	startPane(t, client, "sleep 300")

	out := runOrrery(t, "", nil, "-L", name, "shell", "--dir", "example/relative", "--client", "/dev/pts/example")
	wantExit(t, out, 1)
	if !strings.HasPrefix(out.stderr, "orrery: ") {
		t.Fatalf("stderr %q, want orrery: prefix", out.stderr)
	}
	sessions, err := client.Run(t.Context(), "list-sessions", "-F", "#{session_name}")
	if err != nil {
		t.Fatalf("list-sessions: %v", err)
	}
	for session := range strings.SplitSeq(sessions, "\n") {
		if strings.HasPrefix(session, protocol.ShellSessionPrefix) {
			t.Fatalf("session %q created for a relative directory", session)
		}
	}
}

func TestTmuxConfPrintsPluginForBinaryPath(t *testing.T) {
	t.Parallel()
	// os.Executable resolves symlinks, so the expected path is the resolved path of the built binary.
	exe, err := filepath.EvalSymlinks(filepath.Join(os.Getenv(binDirEnv), "orrery"))
	if err != nil {
		t.Fatalf("resolve orrery binary: %v", err)
	}
	var want bytes.Buffer
	if err = tmuxconf.Print(&want, exe); err != nil {
		t.Fatalf("tmuxconf.Print(%s): %v", exe, err)
	}

	out := runOrrery(t, "", nil, "tmux-conf")
	wantExit(t, out, 0)
	if out.stdout != want.String() {
		t.Fatalf("stdout %q, want tmuxconf.Print output %q", out.stdout, want.String())
	}
	if !strings.Contains(out.stdout, exe+" tree --client") {
		t.Fatalf("stdout %q does not run %s tree --client", out.stdout, exe)
	}
}

func TestTmuxConfPluginSourcesOnPrivateServer(t *testing.T) {
	t.Parallel()
	// tmux binds prefix Space to next-layout by default, so only the plugin's binding names the binary.
	exe, err := filepath.EvalSymlinks(filepath.Join(os.Getenv(binDirEnv), "orrery"))
	if err != nil {
		t.Fatalf("resolve orrery binary: %v", err)
	}
	client, _ := newServer(t)
	startPane(t, client, "sleep 300")

	out := runOrrery(t, "", nil, "tmux-conf")
	wantExit(t, out, 0)
	plugin := filepath.Join(t.TempDir(), "orrery.tmux")
	writeFile(t, plugin, out.stdout, 0o600)
	if _, err = client.Run(t.Context(), "source-file", plugin); err != nil {
		t.Fatalf("source-file %s: %v", plugin, err)
	}

	keys, err := client.Run(t.Context(), "list-keys", "-T", "prefix")
	if err != nil {
		t.Fatalf("list-keys: %v", err)
	}
	for line := range strings.SplitSeq(keys, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == "bind-key" && slices.Contains(fields, "prefix") &&
			slices.Contains(fields, "Space") && strings.Contains(line, exe+" tree --client") {
			return
		}
	}
	t.Fatalf("no Space binding running %s tree --client in the prefix table; list-keys %q", exe, keys)
}

func TestTmuxConfRefusesStrayArgument(t *testing.T) {
	t.Parallel()
	// The exit happens before any tmux call, so no server is started.
	out := runOrrery(t, "", nil, "tmux-conf", "extra")
	wantExit(t, out, 2)
	if !strings.Contains(out.stderr, "usage: orrery") || !strings.Contains(out.stderr, "\n  tmux-conf ") {
		t.Fatalf("stderr %q, want usage text listing tmux-conf", out.stderr)
	}
}

// helpGolden returns one of internal/help's goldens, which are rendered with the C-a prefix.
func helpGolden(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "help", "testdata", name))
	if err != nil {
		t.Fatalf("read golden %s: %v", name, err)
	}
	return string(body)
}

// prefixServer starts a private server whose global prefix is C-a and returns its name.
func prefixServer(t *testing.T) string {
	t.Helper()
	client, name := newServer(t)
	if _, err := client.Run(t.Context(), "-f", noConfig, "new-session", "-d", "-s", "help"); err != nil {
		t.Fatalf("new-session: %v", err)
	}
	if _, err := client.Run(t.Context(), "set-option", "-g", "prefix", "C-a"); err != nil {
		t.Fatalf("set-option prefix: %v", err)
	}
	return name
}

func TestHelpPrintsCardWithServerPrefix(t *testing.T) {
	t.Parallel()
	name := prefixServer(t)

	out := runOrrery(t, "", nil, "-L", name, "help")
	wantExit(t, out, 0)
	if want := helpGolden(t, "card.golden"); out.stdout != want {
		t.Fatalf("stdout does not match card.golden:\n%s", out.stdout)
	}
	if out.stderr != "" {
		t.Fatalf("stderr %q, want empty", out.stderr)
	}
}

func TestHelpHTMLPrintsPageWithServerPrefix(t *testing.T) {
	t.Parallel()
	name := prefixServer(t)

	out := runOrrery(t, "", nil, "-L", name, "help", "--html")
	wantExit(t, out, 0)
	if want := helpGolden(t, "page.golden"); out.stdout != want {
		t.Fatalf("stdout does not match page.golden:\n%s", out.stdout)
	}
	if out.stderr != "" {
		t.Fatalf("stderr %q, want empty", out.stderr)
	}
}

func TestHelpWithoutServerPrintsCardWithoutPrefix(t *testing.T) {
	t.Parallel()
	// help reads the server and never starts one, so an unstarted server gives a card with no prefix.
	var want bytes.Buffer
	if err := help.Card(&want, ""); err != nil {
		t.Fatalf("help.Card: %v", err)
	}
	name := newServerName(t)
	client, err := tmuxctl.New(tmuxctl.Server{Name: name})
	if err != nil {
		t.Fatalf("New(Name=%q): %v", name, err)
	}
	t.Cleanup(func() {
		// The kill stops a server that a regression started. With no server it errors, which is the passing case.
		_ = tmuxtest.Stop(t, tmuxctl.Server{Name: name})
	})

	out := runOrrery(t, "", nil, "-L", name, "help")
	wantExit(t, out, 0)
	if out.stdout != want.String() {
		t.Fatalf("stdout %q, want help.Card with an empty prefix %q", out.stdout, want.String())
	}
	if out.stderr != "" {
		t.Fatalf("stderr %q, want empty", out.stderr)
	}
	if sessions, listErr := client.Run(t.Context(), "list-sessions"); listErr == nil {
		t.Fatalf("help started server %s; list-sessions %q", name, sessions)
	}
}

func TestHelpRefusesExtraArgument(t *testing.T) {
	t.Parallel()
	// The exit happens before any tmux call, so no server is started.
	out := runOrrery(t, "", nil, "help", "extra")
	wantExit(t, out, 2)
	if !strings.Contains(out.stderr, "usage: orrery") || !strings.Contains(out.stderr, "\n  help ") {
		t.Fatalf("stderr %q, want usage text listing help", out.stderr)
	}
}

// fakeTool is a scripted fake from internal/open/testdata installed on a test's PATH. Its hold file, in dir,
// blocks each run while it exists.
type fakeTool struct {
	bin string
	dir string
}

// installFake installs testdata/<src>.sh as name in a fresh directory, printing reply on each run.
func installFake(t *testing.T, src, name, reply string) fakeTool {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "open", "testdata", src+".sh"))
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, name)
	exectest.WriteFile(t, bin, body, 0o755)
	writeFile(t, filepath.Join(dir, "reply"), reply, 0o600)
	return fakeTool{bin: bin, dir: dir}
}

// runs counts the runs the fake has started.
func (f fakeTool) runs(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.dir, "calls"))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatalf("read calls of %s: %v", f.bin, err)
	}
	return len(entries)
}

// waitForStarted waits until the fake has started n runs and each has opened its stdin file, the last file a run
// writes before it blocks. A run that is still writing when a test ends would race the removal of the fake's
// directory.
func (f fakeTool) waitForStarted(t *testing.T, n int) {
	t.Helper()
	waitUntil(t, func() bool {
		entries, err := os.ReadDir(filepath.Join(f.dir, "calls"))
		if err != nil {
			return false
		}
		started := 0
		for _, entry := range entries {
			if _, statErr := os.Stat(filepath.Join(f.dir, "calls", entry.Name(), "stdin")); statErr == nil {
				started++
			}
		}
		return started == n
	})
}

// soleRun returns the directory of the one run the fake has started, and fails unless it started exactly one.
func (f fakeTool) soleRun(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.dir, "calls"))
	if err != nil {
		t.Fatalf("read calls of %s: %v", f.bin, err)
	}
	if len(entries) != 1 {
		t.Fatalf("%s ran %d times, want 1", f.bin, len(entries))
	}
	return filepath.Join(f.dir, "calls", entries[0].Name())
}

// setHold makes each run of the fake block while held is true.
func (f fakeTool) setHold(t *testing.T, held bool) {
	t.Helper()
	path := filepath.Join(f.dir, "hold")
	if held {
		writeFile(t, path, "", 0o600)
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("release %s: %v", f.bin, err)
	}
}

// setReply makes each run of the fake print reply from now on.
func (f fakeTool) setReply(t *testing.T, reply string) {
	t.Helper()
	writeFile(t, filepath.Join(f.dir, "reply"), reply, 0o600)
}

// newSession starts detached session name in dir running sleep, and returns the ID of its first pane.
func newSession(t *testing.T, client *tmuxctl.Client, name, dir string) string {
	t.Helper()
	if _, err := client.Run(t.Context(), "-f", noConfig, "new-session", "-d", "-s", name, "-c", dir,
		"sleep 300"); err != nil {
		t.Fatalf("new-session %s: %v", name, err)
	}
	out, err := client.Run(t.Context(), "list-panes", "-t", name, "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("list-panes %s: %v", name, err)
	}
	return strings.TrimSpace(out)
}

// sendKeys sends keys to pane, typing them literally when literal is set.
func sendKeys(t *testing.T, client *tmuxctl.Client, pane string, literal bool, keys ...string) {
	t.Helper()
	args := []string{"send-keys", "-t", pane}
	if literal {
		args = append(args, "-l")
	}
	if _, err := client.Run(t.Context(), append(args, keys...)...); err != nil {
		t.Fatalf("send-keys %v to %s: %v", keys, pane, err)
	}
}

// clientSession returns the session the client at tty shows.
func clientSession(t *testing.T, client *tmuxctl.Client, tty string) string {
	t.Helper()
	for _, row := range clientRows(t, client) {
		if row.tty == tty {
			return row.session
		}
	}
	t.Fatalf("client %s not listed", tty)
	return ""
}

// waitForCursor polls pane until the row under the cursor shows want. It has no deadline of its own.
func waitForCursor(t *testing.T, client *tmuxctl.Client, pane, want string) {
	t.Helper()
	waitUntil(t, func() bool {
		for line := range strings.SplitSeq(screen(t, client, pane), "\n") {
			if strings.HasPrefix(line, "> ") {
				return strings.Contains(line, want)
			}
		}
		return false
	})
}

// treeWorld is a private server for one tree test. Session s1 shows the tree on the invoking client. Session s2
// holds the waiting target pane, in targetDir. Session s3 is the session of the other client. The server runs in env.
type treeWorld struct {
	client    *tmuxctl.Client
	invoking  string
	other     string
	target    string
	targetDir string
	tree      string
	claude    fakeTool
	env       openEnv
}

// setupTree builds a treeWorld in a new openEnv and starts orrery tree in a pane of s1 for the invoking client.
func setupTree(t *testing.T) treeWorld {
	t.Helper()
	return setupTreeIn(t, newOpenEnv(t))
}

// setupTreeIn is setupTree in env, for a test that prepares env's directories before the tree starts.
func setupTreeIn(t *testing.T, env openEnv) treeWorld {
	t.Helper()
	client, name := env.startServer(t, "s1", t.TempDir())
	invoking := attachClient(t, client, name, "s1", 80, 24)

	targetDir := t.TempDir()
	target := newSession(t, client, "s2", targetDir)
	mustSetState(t, client, target)
	newSession(t, client, "s3", t.TempDir())
	other := attachClient(t, client, name, "s3", 100, 30)

	orrery := filepath.Join(os.Getenv(binDirEnv), "orrery")
	tree := env.splitPane(t, name, "s1", fmt.Sprintf("%s -L %s tree --client %s", orrery, name, invoking))
	waitForCursor(t, client, tree, "waiting")
	return treeWorld{
		client: client, invoking: invoking, other: other, target: target, targetDir: targetDir, tree: tree,
		claude: env.claude, env: env,
	}
}

// mustSetState marks pane waiting, so that the tree ranks it first.
func mustSetState(t *testing.T, client *tmuxctl.Client, pane string) {
	t.Helper()
	if _, err := client.Run(t.Context(), "set-option", "-p", "-t", pane, protocol.OptionState, "waiting"); err != nil {
		t.Fatalf("set %s on %s: %v", protocol.OptionState, pane, err)
	}
}

func TestTreeEnterSwitchesOnlyInvokingClient(t *testing.T) {
	t.Parallel()
	w := setupTree(t)
	sendKeys(t, w.client, w.tree, false, "Enter")

	waitUntil(t, func() bool {
		return clientSession(t, w.client, w.invoking) == "s2"
	})

	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
}

func TestTreeNOpensPaneInGroupDirectory(t *testing.T) {
	t.Parallel()
	w := setupTree(t)
	before := sessionNames(t, w.client)
	w.claude.setHold(t, true)

	sendKeys(t, w.client, w.tree, true, "N")
	waitForScreen(t, w.client, w.tree, "text:")
	sendKeys(t, w.client, w.tree, true, "example text")
	sendKeys(t, w.client, w.tree, false, "Enter")
	waitUntil(t, func() bool { return w.claude.runs(t) == 1 })
	w.claude.setHold(t, false)
	waitForScreen(t, w.client, w.tree, "> pane "+w.targetDir)
	w.claude.setHold(t, true)

	sendKeys(t, w.client, w.tree, false, "Enter")
	var opened string
	waitUntil(t, func() bool {
		opened = clientSession(t, w.client, w.invoking)
		return !slices.Contains(before, opened)
	})

	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
	if got := clientSession(t, w.client, w.invoking); got != opened {
		t.Fatalf("invoking client moved again to %s", got)
	}
	want := "=" + opened + ":"
	waitUntil(t, func() bool {
		return paneField(t, w.client, want, "#{pane_current_path}") == w.targetDir
	})

	if got := paneField(t, w.client, want, "#{pane_start_command}"); got != w.claude.bin {
		t.Fatalf("pane runs %q, want the fake claude at %s", got, w.claude.bin)
	}
	if got := paneField(t, w.client, "=s2:", "#{pane_id}"); got != w.target {
		t.Fatalf("target session s2 shows pane %s, want %s", got, w.target)
	}
}

func TestTreeEscInPickerChangesNothing(t *testing.T) {
	t.Parallel()
	w := setupTree(t)
	before := sessionNames(t, w.client)
	w.claude.setHold(t, true)

	sendKeys(t, w.client, w.tree, true, "N")
	waitForScreen(t, w.client, w.tree, "text:")
	sendKeys(t, w.client, w.tree, true, "example text")
	sendKeys(t, w.client, w.tree, false, "Enter")
	waitUntil(t, func() bool { return w.claude.runs(t) == 1 })
	w.claude.setHold(t, false)
	waitForScreen(t, w.client, w.tree, "> pane "+w.targetDir)

	sendKeys(t, w.client, w.tree, false, "Escape")
	waitUntil(t, func() bool { return !paneListed(t, w.client, w.tree) })
	if got := clientSession(t, w.client, w.invoking); got != "s1" {
		t.Fatalf("invoking client shows session %s, want s1", got)
	}
	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
	if got := sessionNames(t, w.client); !slices.Equal(got, before) {
		t.Fatalf("sessions %v after Esc, want %v", got, before)
	}
	if got := w.claude.runs(t); got != 1 {
		t.Fatalf("fake claude ran %d times, want only the intent run", got)
	}
}

func TestTreeRefusesMissingClient(t *testing.T) {
	t.Parallel()
	out := runOrrery(t, "", nil, "-L", "orrery-integration-unused", "tree")
	wantExit(t, out, 2)
	if !strings.Contains(out.stderr, "usage: orrery") || !strings.Contains(out.stderr, "tree --client TTY") {
		t.Fatalf("stderr %q, want usage text listing tree --client TTY", out.stderr)
	}
}

func TestTreeXArchivesClaudePaneBeforeClose(t *testing.T) {
	t.Parallel()
	w := setupTree(t)
	stateHome := w.env.stateHome
	transcript := filepath.Join(t.TempDir(), "example-transcript.jsonl")
	writeFile(t, transcript, "{}\n", 0o600)
	if _, err := w.client.Run(t.Context(), "set-option", "-p", "-t", w.target, protocol.OptionClaudeSession,
		"example-claude-session"); err != nil {
		t.Fatalf("set %s on %s: %v", protocol.OptionClaudeSession, w.target, err)
	}
	if _, err := w.client.Run(t.Context(), "set-option", "-p", "-t", w.target, protocol.OptionTranscript,
		transcript); err != nil {
		t.Fatalf("set %s on %s: %v", protocol.OptionTranscript, w.target, err)
	}

	sendKeys(t, w.client, w.tree, true, "X")
	waitForScreen(t, w.client, w.tree, "y/N")
	sendKeys(t, w.client, w.tree, true, "y")
	waitUntil(t, func() bool { return !paneListed(t, w.client, w.target) })

	records, err := archive.ForDir(filepath.Join(stateHome, "orrery", "archive.jsonl"), w.targetDir)
	if err != nil {
		t.Fatalf("archive.ForDir: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("archive holds %d records for %s, want 1", len(records), w.targetDir)
	}
	if got := records[0]; got.ClaudeSession != "example-claude-session" || got.Transcript != transcript ||
		got.Session != "s2" {
		t.Fatalf("archived record %+v, want claude session example-claude-session, transcript %s, session s2",
			got, transcript)
	}
}

// sessionNames returns the sorted names of the sessions on the server behind client.
func sessionNames(t *testing.T, client *tmuxctl.Client) []string {
	t.Helper()
	out, err := client.Run(t.Context(), "list-sessions", "-F", "#{session_name}")
	if err != nil {
		t.Fatalf("list-sessions: %v", err)
	}
	names := strings.Fields(out)
	slices.Sort(names)
	return names
}

// paneField returns one format value of the active pane of target.
func paneField(t *testing.T, client *tmuxctl.Client, target, format string) string {
	t.Helper()
	out, err := client.Run(t.Context(), "display-message", "-p", "-t", target, format)
	if err != nil {
		t.Fatalf("display-message %s on %s: %v", format, target, err)
	}
	return strings.TrimSpace(out)
}

// paneListed reports whether pane is still on the server.
func paneListed(t *testing.T, client *tmuxctl.Client, pane string) bool {
	t.Helper()
	out, err := client.Run(t.Context(), "list-panes", "-a", "-F", "#{pane_id}")
	if err != nil {
		t.Fatalf("list-panes: %v", err)
	}
	return slices.Contains(strings.Fields(out), pane)
}

// orreryPath returns the built orrery binary.
func orreryPath() string {
	return filepath.Join(os.Getenv(binDirEnv), "orrery")
}

// openEnv is the environment an open or tree test gives each process it starts: a fake claude leads PATH, and HOME,
// XDG_STATE_HOME, XDG_CONFIG_HOME and XDG_RUNTIME_DIR are the test's own temp directories. No orreryd listens under
// that XDG_RUNTIME_DIR, so orrery finds no daemon. The test starts its tmux server in it, so every pane inherits it,
// and passes it to each orrery it runs outside tmux. The test sets no process environment, so it runs in parallel.
type openEnv struct {
	claude     fakeTool
	path       string
	home       string
	stateHome  string
	configHome string
	runtimeDir string
}

// newOpenEnv installs a fake claude and returns the openEnv around it.
func newOpenEnv(t *testing.T) openEnv {
	t.Helper()
	claude := installFake(t, "fake-claude", "claude", "pane d1\ntask: no\n")
	return openEnv{
		claude:     claude,
		path:       claude.dir + string(os.PathListSeparator) + os.Getenv("PATH"),
		home:       t.TempDir(),
		stateHome:  t.TempDir(),
		configHome: t.TempDir(),
		runtimeDir: t.TempDir(),
	}
}

// vars returns env as NAME=value entries, which override the same names in an environment they are appended to.
func (e openEnv) vars() []string {
	return []string{
		"PATH=" + e.path, "HOME=" + e.home, "XDG_STATE_HOME=" + e.stateHome, "XDG_CONFIG_HOME=" + e.configHome,
		"XDG_RUNTIME_DIR=" + e.runtimeDir,
	}
}

// getenv looks key up in env, and in the process environment for any other name.
func (e openEnv) getenv(key string) string {
	switch key {
	case "PATH":
		return e.path
	case "HOME":
		return e.home
	case "XDG_STATE_HOME":
		return e.stateHome
	case "XDG_CONFIG_HOME":
		return e.configHome
	case "XDG_RUNTIME_DIR":
		return e.runtimeDir
	default:
		return os.Getenv(key)
	}
}

// startServer starts a private tmux server in env, whose first session is session with one pane in dir, and returns a
// client for it and its name. tmux copies the environment of the client that starts the server into the server's
// global environment, which every later pane inherits. The server is killed at cleanup.
func (e openEnv) startServer(t *testing.T, session, dir string) (*tmuxctl.Client, string) {
	t.Helper()
	client, name := newServer(t)
	cmd := exec.CommandContext(t.Context(), "tmux", "-L", name, "-f", noConfig,
		"new-session", "-d", "-s", session, "-c", dir, "sleep 300")
	cmd.Env = scrubbedEnv(e.vars()...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("start tmux server %s in session %s: %v: %s", name, session, err, out)
	}
	return client, name
}

// splitPane runs command in a new pane split from pane on the server named name, as splitPane does, from a tmux client
// that runs in env. tmux gives a new pane the PATH of the client command that creates it, even over split-window -e,
// and this test's own PATH lacks the fake claude.
func (e openEnv) splitPane(t *testing.T, name, pane, command string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "tmux", "-L", name,
		"split-window", "-d", "-P", "-F", "#{pane_id}", "-t", pane, command)
	cmd.Env = scrubbedEnv(e.vars()...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("split-window: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// writeRoots writes content to the orrery roots file under env's XDG_CONFIG_HOME and returns the file's path.
func (e openEnv) writeRoots(t *testing.T, content string) string {
	t.Helper()
	if err := os.Mkdir(filepath.Join(e.configHome, "orrery"), 0o700); err != nil {
		t.Fatalf("make orrery config directory: %v", err)
	}
	path := filepath.Join(e.configHome, "orrery", "roots")
	writeFile(t, path, content, 0o600)
	return path
}

// openWorld is a private server for the open tests. Session s1 is the invoking client's session and holds the pane
// that runs orrery. Session s2 is the existing session NAME. Session s3 is the other client's session.
type openWorld struct {
	client   *tmuxctl.Client
	name     string
	invoking string
	other    string
	claude   fakeTool
	env      openEnv
}

// setupOpen installs the open fakes, then attaches the invoking client to s1 and the other client to s3.
func setupOpen(t *testing.T) openWorld {
	t.Helper()
	return setupOpenAt(t, 80)
}

// setupOpenAt is setupOpen with the invoking client cols columns wide. The picker clips a row at the width of the pane
// it draws in, so a test whose rows hold long directory paths sets a wider client.
func setupOpenAt(t *testing.T, cols int) openWorld {
	t.Helper()
	return setupOpenIn(t, newOpenEnv(t), cols)
}

// setupOpenIn is setupOpenAt in env, for a test that prepares env's directories before the server starts.
func setupOpenIn(t *testing.T, env openEnv, cols int) openWorld {
	t.Helper()
	client, name := env.startServer(t, "s1", t.TempDir())
	invoking := attachClient(t, client, name, "s1", cols, 24)
	newSession(t, client, "s2", t.TempDir())
	newSession(t, client, "s3", t.TempDir())
	other := attachClient(t, client, name, "s3", 100, 30)
	return openWorld{client: client, name: name, invoking: invoking, other: other, claude: env.claude, env: env}
}

// runInPane starts orrery with args in a new pane of s1, so the command runs with TMUX set. The pane then prints
// "exit STATUS" and waits. It returns the pane's ID.
func (w openWorld) runInPane(t *testing.T, args string) string {
	t.Helper()
	command := fmt.Sprintf("%s -L %s %s; echo exit $?; sleep 300", orreryPath(), w.name, args)
	return w.env.splitPane(t, w.name, "s1", command)
}

// runBareInPane is runInPane with orrery's PATH set to bare for that one command, so the pane's shell keeps its PATH.
func (w openWorld) runBareInPane(t *testing.T, bare, args string) string {
	t.Helper()
	command := fmt.Sprintf("PATH='%s' %s -L %s %s; echo exit $?; sleep 300", bare, orreryPath(), w.name, args)
	return w.env.splitPane(t, w.name, "s1", command)
}

// barePath returns a directory holding only tmux, through a symlink, and claude, a script that runs the fake claude.
// orrery runs with this directory as its whole PATH in the bare-PATH tests, so it finds tmux and claude and no other
// tool. tmux gives each pane that orrery creates the PATH of the client that created it, so claude restores the test's
// PATH before it runs the fake, as a user's claude runs with the user's PATH.
func barePath(t *testing.T, env openEnv) string {
	t.Helper()
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatalf("find tmux: %v", err)
	}
	dir := t.TempDir()
	if err = os.Symlink(tmux, filepath.Join(dir, "tmux")); err != nil {
		t.Fatalf("link tmux: %v", err)
	}
	script := fmt.Sprintf("#!/bin/sh\nPATH='%s'\nexport PATH\nexec '%s' \"$@\"\n", env.path, env.claude.bin)
	writeFile(t, filepath.Join(dir, "claude"), script, 0o755)
	return dir
}

// exampleProjectDir creates example-project under home's Personal, the default root whose children open lists, and
// returns its path.
func exampleProjectDir(t *testing.T, home string) string {
	t.Helper()
	dir := filepath.Join(home, "Personal", "example-project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make directory: %v", err)
	}
	return dir
}

func TestOpenExistingSessionSwitchesOnlyInvokingClient(t *testing.T) {
	t.Parallel()
	w := setupOpen(t)
	pane := w.runInPane(t, "open s2")
	waitForScreen(t, w.client, pane, "exit 0")
	if got := clientSession(t, w.client, w.invoking); got != "s2" {
		t.Fatalf("invoking client shows session %s, want s2", got)
	}
	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
}

func TestOpenKnownDirCreatesSessionAndSwitchesInvokingClient(t *testing.T) {
	t.Parallel()
	w := setupOpen(t)
	dir := exampleProjectDir(t, w.env.home)
	pane := w.runInPane(t, "open example-project")
	waitForScreen(t, w.client, pane, "> continue latest in ")
	sendKeys(t, w.client, pane, false, "Enter")
	waitForScreen(t, w.client, pane, "exit 0")
	if got := clientSession(t, w.client, w.invoking); got != "example-project" {
		t.Fatalf("invoking client shows session %s, want example-project", got)
	}
	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
	got, err := w.client.Run(t.Context(), "show-options", "-v", "-t", "=example-project:", protocol.OptionDir)
	if err != nil {
		t.Fatalf("read %s: %v", protocol.OptionDir, err)
	}
	if strings.TrimSpace(got) != dir {
		t.Fatalf("%s = %q, want %q", protocol.OptionDir, strings.TrimSpace(got), dir)
	}
	w.claude.waitForStarted(t, 1)
	if args := readLines(t, filepath.Join(w.claude.soleRun(t), "args")); !slices.Equal(args, []string{"--continue"}) {
		t.Fatalf("claude argv %q, want --continue", args)
	}
}

func TestOpenKnownDirOffersArchivedResume(t *testing.T) {
	t.Parallel()
	w := setupOpen(t)
	dir := exampleProjectDir(t, w.env.home)
	archivePath, err := archive.Path(w.env.getenv)
	if err != nil {
		t.Fatalf("archive.Path: %v", err)
	}
	transcript := filepath.Join(t.TempDir(), "example-transcript.jsonl")
	writeFile(t, transcript, "{}\n", 0o600)
	gone := filepath.Join(t.TempDir(), "example-gone-transcript.jsonl")
	for _, record := range []archive.Record{
		{Dir: dir, Session: "s2", ClaudeSession: "example-claude-session-kept", Transcript: transcript,
			Summary: "example summary", Closed: 100},
		{Dir: dir, Session: "s2", ClaudeSession: "example-claude-session-gone", Transcript: gone,
			Summary: "example gone summary", Closed: 200},
	} {
		if err = archive.Append(archivePath, record); err != nil {
			t.Fatalf("archive.Append: %v", err)
		}
	}

	pane := w.runInPane(t, "open example-project")
	waitForScreen(t, w.client, pane, "> resume example-claude-session-kept: example summary")
	shown := screen(t, w.client, pane)
	for _, unwanted := range []string{"example-claude-session-gone", "example gone summary", "continue latest in"} {
		if strings.Contains(shown, unwanted) {
			t.Fatalf("picker shows %q, want no row for it:\n%s", unwanted, shown)
		}
	}
	if !strings.Contains(shown, "start fresh in ") {
		t.Fatalf("picker lacks the start fresh row:\n%s", shown)
	}
	if got := w.claude.runs(t); got != 0 {
		t.Fatalf("fake claude ran %d times before Enter, want 0", got)
	}

	sendKeys(t, w.client, pane, false, "Enter")
	waitForScreen(t, w.client, pane, "exit 0")
	if got := clientSession(t, w.client, w.invoking); got != "example-project" {
		t.Fatalf("invoking client shows session %s, want example-project", got)
	}
	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
	w.claude.waitForStarted(t, 1)
	if args := readLines(t, filepath.Join(w.claude.soleRun(t), "args")); !slices.Equal(args,
		[]string{"--resume", "example-claude-session-kept"}) {
		t.Fatalf("claude argv %q, want --resume example-claude-session-kept", args)
	}
}

func TestOpenOutsideTmuxAttachesNamedSession(t *testing.T) {
	t.Parallel()
	env := newOpenEnv(t)
	client, name := env.startServer(t, "s2", t.TempDir())
	known := knownClients(t, client)
	sc := startScript(t, fmt.Sprintf("stty cols 80 rows 24; %s -L %s open s2", orreryPath(), name), env.vars()...)
	waitForNewClient(t, client, "s2", known, sc)
}

func TestOpenNewSessionOutsideTmuxCreatesDirectoryAndAttaches(t *testing.T) {
	t.Parallel()
	env := newOpenEnv(t)
	claude := env.claude
	root := t.TempDir()
	client, name := env.startServer(t, "s1", t.TempDir())
	known := knownClients(t, client)
	sc := startScript(t, fmt.Sprintf("stty cols 80 rows 24; %s -L %s open new example-new --root %s",
		orreryPath(), name, root), env.vars()...)
	waitForNewClient(t, client, "example-new", known, sc)

	dir := filepath.Join(root, "example-new")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("directory %s: %v", dir, err)
	}
	got, err := client.Run(t.Context(), "show-options", "-v", "-t", "=example-new:", protocol.OptionDir)
	if err != nil {
		t.Fatalf("read %s: %v", protocol.OptionDir, err)
	}
	if strings.TrimSpace(got) != dir {
		t.Fatalf("%s = %q, want %q", protocol.OptionDir, strings.TrimSpace(got), dir)
	}
	claude.waitForStarted(t, 1)
}

func TestOpenNewSessionDefaultsToPersonalUnderHome(t *testing.T) {
	t.Parallel()
	env := newOpenEnv(t)
	claude := env.claude
	home := env.home
	personal := filepath.Join(home, "Personal")
	if err := os.Mkdir(personal, 0o700); err != nil {
		t.Fatalf("make directory: %v", err)
	}
	client, name := env.startServer(t, "s1", t.TempDir())
	known := knownClients(t, client)
	sc := startScript(t, fmt.Sprintf("stty cols 80 rows 24; %s -L %s open new example-new", orreryPath(), name),
		env.vars()...)
	waitForNewClient(t, client, "example-new", known, sc)

	dir := filepath.Join(personal, "example-new")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		t.Fatalf("directory %s: %v", dir, err)
	}
	if _, err := os.Stat(filepath.Join(home, "example-new")); !os.IsNotExist(err) {
		t.Fatalf("directory %s exists or cannot be checked: %v", filepath.Join(home, "example-new"), err)
	}
	got, err := client.Run(t.Context(), "show-options", "-v", "-t", "=example-new:", protocol.OptionDir)
	if err != nil {
		t.Fatalf("read %s: %v", protocol.OptionDir, err)
	}
	if strings.TrimSpace(got) != dir {
		t.Fatalf("%s = %q, want %q", protocol.OptionDir, strings.TrimSpace(got), dir)
	}
	claude.waitForStarted(t, 1)
}

func TestOpenPickerEnterRunsFirstActionAndSwitchesInvokingClient(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args string
	}{
		{name: "words", args: "open two words"},
		{name: "intent", args: "open --intent 'two words'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := setupOpen(t)
			exampleProjectDir(t, w.env.home)
			pane := w.runInPane(t, tc.args)
			waitForScreen(t, w.client, pane, "> pane ")
			sendKeys(t, w.client, pane, false, "Enter")
			waitForScreen(t, w.client, pane, "exit 0")
			if got := clientSession(t, w.client, w.invoking); got != "example-project" {
				t.Fatalf("invoking client shows session %s, want example-project", got)
			}
			if got := clientSession(t, w.client, w.other); got != "s3" {
				t.Fatalf("other client shows session %s, want s3", got)
			}
			w.claude.waitForStarted(t, 2)
		})
	}
}

func TestOpenPickerEscCreatesNothing(t *testing.T) {
	t.Parallel()
	w := setupOpen(t)
	exampleProjectDir(t, w.env.home)
	before := sessionNames(t, w.client)
	pane := w.runInPane(t, "open two words")
	waitForScreen(t, w.client, pane, "> pane ")
	sendKeys(t, w.client, pane, false, "Escape")
	waitForScreen(t, w.client, pane, "exit 0")
	if got := clientSession(t, w.client, w.invoking); got != "s1" {
		t.Fatalf("invoking client shows session %s, want s1", got)
	}
	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
	if got := sessionNames(t, w.client); !slices.Equal(got, before) {
		t.Fatalf("sessions %v after Esc, want %v", got, before)
	}
	if got := w.claude.runs(t); got != 1 {
		t.Fatalf("fake claude ran %d times, want only the intent run", got)
	}
}

func TestBarePathOpenAbsoluteDirOpensIt(t *testing.T) {
	t.Parallel()
	w := setupOpen(t)
	dir := filepath.Join(t.TempDir(), "example-path")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("make directory: %v", err)
	}
	pane := w.runBareInPane(t, barePath(t, w.env), "open '"+dir+"'")
	waitForScreen(t, w.client, pane, "> continue latest in ")
	if got := w.claude.runs(t); got != 0 {
		t.Fatalf("fake claude ran %d times before Enter, want 0", got)
	}

	sendKeys(t, w.client, pane, false, "Enter")
	waitForScreen(t, w.client, pane, "exit 0")
	if got := clientSession(t, w.client, w.invoking); got != "example-path" {
		t.Fatalf("invoking client shows session %s, want example-path", got)
	}
	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
	got, err := w.client.Run(t.Context(), "show-options", "-v", "-t", "=example-path:", protocol.OptionDir)
	if err != nil {
		t.Fatalf("read %s: %v", protocol.OptionDir, err)
	}
	if strings.TrimSpace(got) != dir {
		t.Fatalf("%s = %q, want %q", protocol.OptionDir, strings.TrimSpace(got), dir)
	}
	w.claude.waitForStarted(t, 1)
	if args := readLines(t, filepath.Join(w.claude.soleRun(t), "args")); !slices.Equal(args, []string{"--continue"}) {
		t.Fatalf("claude argv %q, want --continue", args)
	}
}

func TestBarePathOpenMissingPathExitsOne(t *testing.T) {
	t.Parallel()
	w := setupOpen(t)
	before := sessionNames(t, w.client)
	missing := filepath.Join(t.TempDir(), "example-missing")
	out := runOrrery(t, "", append(w.env.vars(), "PATH="+barePath(t, w.env)), "-L", w.name, "open", missing)
	wantExit(t, out, 1)
	if !strings.Contains(out.stderr, missing) {
		t.Fatalf("stderr %q, want the path %s", out.stderr, missing)
	}
	if got := sessionNames(t, w.client); !slices.Equal(got, before) {
		t.Fatalf("sessions %v after refusal, want %v", got, before)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("directory %s exists or cannot be checked: %v", missing, err)
	}
	if got := w.claude.runs(t); got != 0 {
		t.Fatalf("fake claude ran %d times, want 0", got)
	}
}

func TestBarePathOpenSameNamedDirsOffersBoth(t *testing.T) {
	t.Parallel()
	w := setupOpenAt(t, 120)
	archived := filepath.Join(t.TempDir(), "example-same")
	if err := os.Mkdir(archived, 0o700); err != nil {
		t.Fatalf("make directory: %v", err)
	}
	archivePath, err := archive.Path(w.env.getenv)
	if err != nil {
		t.Fatalf("archive.Path: %v", err)
	}
	if err = archive.Append(archivePath, archive.Record{Dir: archived, Session: "s2", Closed: 100}); err != nil {
		t.Fatalf("archive.Append: %v", err)
	}
	dir := filepath.Join(w.env.home, "Personal", "example-same")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make directory: %v", err)
	}

	pane := w.runBareInPane(t, barePath(t, w.env), "open example-same")
	waitForScreen(t, w.client, pane, "> pane "+archived)
	waitForScreen(t, w.client, pane, "pane "+dir)
	sendKeys(t, w.client, pane, false, "Down")
	waitForCursor(t, w.client, pane, "> pane "+dir)
	sendKeys(t, w.client, pane, false, "Enter")
	waitForScreen(t, w.client, pane, "exit 0")
	if got := clientSession(t, w.client, w.invoking); got != "example-same" {
		t.Fatalf("invoking client shows session %s, want example-same", got)
	}
	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
	got, err := w.client.Run(t.Context(), "show-options", "-v", "-t", "=example-same:", protocol.OptionDir)
	if err != nil {
		t.Fatalf("read %s: %v", protocol.OptionDir, err)
	}
	if strings.TrimSpace(got) != dir {
		t.Fatalf("%s = %q, want %q", protocol.OptionDir, strings.TrimSpace(got), dir)
	}
	w.claude.waitForStarted(t, 1)
}

// makeWorkTree creates the made-up tree Work/example-client/example-project under home and returns the project
// directory.
func makeWorkTree(t *testing.T, home string) string {
	t.Helper()
	dir := filepath.Join(home, "Work", "example-client", "example-project")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("make %s: %v", dir, err)
	}
	return dir
}

// assertRootLines waits for an intent run of claude whose stdin lists the made-up tree's directories, and checks that
// stdin names the client directory as d1 and the project directory as d2.
func assertRootLines(t *testing.T, claude fakeTool) {
	t.Helper()
	run := waitForRunWithStdin(t, claude.dir, "\nd2 Work/example-client/example-project\n")
	stdin, err := os.ReadFile(filepath.Join(run, "stdin"))
	if err != nil {
		t.Fatalf("read run stdin: %v", err)
	}
	for _, line := range []string{"\nd1 Work/example-client\n", "\nd2 Work/example-client/example-project\n"} {
		if !strings.Contains(string(stdin), line) {
			t.Fatalf("intent stdin lacks %q; stdin:\n%s", strings.TrimPrefix(line, "\n"), stdin)
		}
	}
}

func TestOpenIntentListsRootDirectoriesAndOpensProject(t *testing.T) {
	t.Parallel()
	env := newOpenEnv(t)
	env.writeRoots(t, "2 Work\n")
	w := setupOpenIn(t, env, 80)
	project := makeWorkTree(t, env.home)
	w.claude.setReply(t, "pane d2\ntask: no\n")

	pane := w.runInPane(t, "open --intent 'two words'")
	assertRootLines(t, w.claude)
	waitForScreen(t, w.client, pane, "> pane ")
	w.claude.setHold(t, true)
	sendKeys(t, w.client, pane, false, "Enter")
	waitForScreen(t, w.client, pane, "exit 0")
	waitUntil(t, func() bool {
		return paneField(t, w.client, "=example-project:", "#{pane_current_path}") == project
	})
}

func TestTreeNIntentListsRootDirectories(t *testing.T) {
	t.Parallel()
	env := newOpenEnv(t)
	env.writeRoots(t, "2 Work\n")
	w := setupTreeIn(t, env)
	makeWorkTree(t, env.home)

	sendKeys(t, w.client, w.tree, true, "N")
	waitForScreen(t, w.client, w.tree, "text:")
	sendKeys(t, w.client, w.tree, true, "example text")
	sendKeys(t, w.client, w.tree, false, "Enter")
	assertRootLines(t, w.claude)
}

func TestOpenIntentMalformedRootsFileRefuses(t *testing.T) {
	t.Parallel()
	env := newOpenEnv(t)
	roots := env.writeRoots(t, "x Work\n")
	claude := env.claude
	_, name := env.startServer(t, "s1", t.TempDir())

	out := runOrrery(t, "", env.vars(), "-L", name, "open", "--intent", "two words")
	wantExit(t, out, 1)
	if !strings.Contains(out.stderr, roots) || !strings.Contains(out.stderr, "line 1") {
		t.Fatalf("stderr %q, want the roots file %s and line 1", out.stderr, roots)
	}
	if got := claude.runs(t); got != 0 {
		t.Fatalf("fake claude ran %d times, want 0", got)
	}
}

func TestOpenRemoteDotRefusesWithoutCreating(t *testing.T) {
	t.Parallel()
	env := newOpenEnv(t)
	client, name := env.startServer(t, "s1", t.TempDir())
	before := sessionNames(t, client)
	out := runOrrery(t, "", env.vars(), "-L", name, "open", "--remote", ".")
	wantExit(t, out, 1)
	if !strings.Contains(out.stderr, "open .: the current directory is on the remote host") {
		t.Fatalf("stderr %q, want the open . remote refusal", out.stderr)
	}
	if got := sessionNames(t, client); !slices.Equal(got, before) {
		t.Fatalf("sessions %v after refusal, want %v", got, before)
	}
}

func TestOpenRefusesIntentWithArgs(t *testing.T) {
	t.Parallel()
	out := runOrrery(t, "", nil, "-L", "orrery-integration-unused", "open", "--intent", "two words", "NAME")
	wantExit(t, out, 2)
	if !strings.Contains(out.stderr, "--intent takes no ARGS") || !strings.Contains(out.stderr, "usage: orrery") {
		t.Fatalf("stderr %q, want the --intent refusal with usage text", out.stderr)
	}
}

// newRecentSession starts session name in a temporary directory once the wall clock has passed the activity of every
// session the server lists, so that name is the most recently active session. Session activity has one-second
// resolution.
func newRecentSession(t *testing.T, client *tmuxctl.Client, name string) {
	t.Helper()
	out, err := client.Run(t.Context(), "list-sessions", "-F", "#{session_activity}")
	if err != nil {
		t.Fatalf("list-sessions: %v", err)
	}
	var latest int64
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		n, parseErr := strconv.ParseInt(line, 10, 64)
		if parseErr != nil {
			t.Fatalf("session_activity %q: %v", line, parseErr)
		}
		latest = max(latest, n)
	}
	waitUntil(t, func() bool {
		return time.Now().Unix() > latest
	})

	newSession(t, client, name, t.TempDir())
}

// setupRecentOpen is setupOpen with session s2 created last, so that s2 is the most recent session. The invoking
// client shows s1, and the other client shows s3.
func setupRecentOpen(t *testing.T) openWorld {
	t.Helper()
	env := newOpenEnv(t)
	client, name := env.startServer(t, "s1", t.TempDir())
	invoking := attachClient(t, client, name, "s1", 80, 24)
	newSession(t, client, "s3", t.TempDir())
	other := attachClient(t, client, name, "s3", 200, 60)
	newRecentSession(t, client, "s2")
	return openWorld{client: client, name: name, invoking: invoking, other: other, claude: env.claude, env: env}
}

// serverSocket returns the socket path of client's tmux server. A popup's command runs with TMUX naming that socket.
func serverSocket(t *testing.T, client *tmuxctl.Client) string {
	t.Helper()
	out, err := client.Run(t.Context(), "display-message", "-p", "#{socket_path}")
	if err != nil {
		t.Fatalf("read the tmux server's socket path: %v", err)
	}
	return strings.TrimSpace(out)
}

// treePIDs returns the IDs of the tree processes orrery starts for tty on the tmux server at socket: each process whose
// command line ends in tree --client TTY and whose TMUX names socket. A pts number is reused, by the next test and by
// other test binaries on the machine, so a tree is matched on its server as well as its client: matched on tty alone, a
// test would find, and its cleanup kill, the tree another test's popup runs on the same pts.
func treePIDs(socket, tty string) ([]int, error) {
	paths, err := filepath.Glob("/proc/[0-9]*/cmdline")
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	var pids []int
	for _, path := range paths {
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			continue
		}
		args := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
		n := len(args)
		if n < 3 || args[n-3] != "tree" || args[n-2] != "--client" || args[n-1] != tty {
			continue
		}
		if !onServer(filepath.Dir(path), socket) {
			continue
		}
		pid, convErr := strconv.Atoi(filepath.Base(filepath.Dir(path)))
		if convErr != nil {
			return nil, fmt.Errorf("process ID of %s: %w", path, convErr)
		}
		pids = append(pids, pid)
	}
	return pids, nil
}

// onServer reports whether the process whose /proc directory is dir runs with TMUX naming the server socket. A process
// whose environment cannot be read is not on it.
func onServer(dir, socket string) bool {
	environ, err := os.ReadFile(filepath.Join(dir, "environ"))
	if err != nil {
		return false
	}
	for entry := range strings.SplitSeq(string(environ), "\x00") {
		if value, ok := strings.CutPrefix(entry, "TMUX="); ok {
			return strings.HasPrefix(value, socket+",")
		}
	}
	return false
}

// killTreesAtCleanup kills the tree processes for tty on client's server when the test ends, so that no tree outlives
// its test. The server's socket is read now, while the server runs.
func killTreesAtCleanup(t *testing.T, client *tmuxctl.Client, tty string) {
	t.Helper()
	socket := serverSocket(t, client)
	t.Cleanup(func() {
		pids, err := treePIDs(socket, tty)
		if err != nil {
			t.Errorf("find tree processes for %s: %v", tty, err)
		}
		for _, pid := range pids {
			if killErr := syscall.Kill(pid, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
				t.Errorf("kill tree process %d: %v", pid, killErr)
			}
		}
	})
}

// terminalSize returns the columns and rows of the terminal process pid reads from. For a tree popup that terminal is
// the popup.
func terminalSize(t *testing.T, pid int) (int, int, error) {
	t.Helper()
	pty, err := os.Readlink(fmt.Sprintf("/proc/%d/fd/0", pid))
	if err != nil {
		return 0, 0, fmt.Errorf("terminal of process %d: %w", pid, err)
	}
	out, err := exec.CommandContext(t.Context(), "stty", "-F", pty, "size").Output()
	if err != nil {
		return 0, 0, fmt.Errorf("stty size of %s: %w", pty, err)
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return 0, 0, fmt.Errorf("stty size of %s printed %q", pty, out)
	}
	rows, rowsErr := strconv.Atoi(fields[0])
	cols, colsErr := strconv.Atoi(fields[1])
	if rowsErr != nil || colsErr != nil {
		return 0, 0, fmt.Errorf("stty size of %s printed %q", pty, out)
	}
	return cols, rows, nil
}

// treePopupError returns an error unless a tree for tty runs on a terminal smaller than the client at tty. A popup
// drawn on another client takes that client's size, so a popup on the wrong client fails the size check.
func treePopupError(t *testing.T, client *tmuxctl.Client, tty string) error {
	t.Helper()
	var listed *clientRow
	rows := clientRows(t, client)
	for i := range rows {
		if rows[i].tty == tty {
			listed = &rows[i]
		}
	}
	if listed == nil {
		return fmt.Errorf("client %s not listed in %v", tty, rows)
	}
	pids, err := treePIDs(serverSocket(t, client), tty)
	if err != nil {
		return err
	}
	if len(pids) == 0 {
		return fmt.Errorf("no tree for client %s", tty)
	}
	cols, lines, err := terminalSize(t, pids[0])
	if err != nil {
		return err
	}
	if cols >= listed.width || lines >= listed.height {
		return fmt.Errorf("tree terminal is %dx%d, not smaller than client %dx%d",
			cols, lines, listed.width, listed.height)
	}
	return nil
}

// waitForTreePopup waits until the tree shows in a popup on the client at tty, in a terminal smaller than the client's
// (see treePopupError). sc is the run the client is, or nil when the test did not start it. It has no deadline of its
// own, and fails at once when the tree it saw start has exited, when sc exits first, or when sc's open wrote that the
// tree's popup command failed.
func waitForTreePopup(t *testing.T, client *tmuxctl.Client, tty string, sc *scriptClient) {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	socket := serverSocket(t, client)
	started := false
	for {
		err := treePopupError(t, client, tty)
		if err == nil {
			return
		}
		if sc != nil && strings.Contains(sc.output.String(), openTreeErrorLog) {
			t.Fatalf("the tree's popup for client %s failed; output %q", tty, sc.output.String())
		}
		pids, pidErr := treePIDs(socket, tty)
		if pidErr != nil {
			t.Fatalf("find tree processes for %s: %v", tty, pidErr)
		}
		switch {
		case len(pids) > 0:
			started = true
		case started:
			t.Fatalf("the tree for client %s exited before it showed: %v", tty, err)
		}
		var exited <-chan struct{}
		if sc != nil {
			exited = sc.done
		}
		select {
		case <-exited:
			t.Fatalf("client %s exited before its tree showed: %v; output %q", tty, err, sc.output.String())
		case <-ticker.C:
			stopIfFailed(t)
		}
	}
}

func TestOpenNoArgumentShowsTreeOnInvokingClient(t *testing.T) {
	t.Parallel()
	w := setupRecentOpen(t)
	killTreesAtCleanup(t, w.client, w.invoking)
	killTreesAtCleanup(t, w.client, w.other)
	pane := w.runInPane(t, "open")
	waitForScreen(t, w.client, pane, "exit 0")
	if got := clientSession(t, w.client, w.invoking); got != "s2" {
		t.Fatalf("invoking client shows session %s, want s2", got)
	}
	if got := clientSession(t, w.client, w.other); got != "s3" {
		t.Fatalf("other client shows session %s, want s3", got)
	}
	waitForTreePopup(t, w.client, w.invoking, nil)
	pids, err := treePIDs(serverSocket(t, w.client), w.other)
	if err != nil {
		t.Fatalf("find tree processes for other client: %v", err)
	}
	if len(pids) != 0 {
		t.Fatalf("tree processes %v started for other client %s", pids, w.other)
	}
}

func TestOpenNoArgumentOutsideTmuxAttachesRecentAndShowsTree(t *testing.T) {
	t.Parallel()
	env := newOpenEnv(t)
	client, name := env.startServer(t, "s1", t.TempDir())
	newRecentSession(t, client, "s2")
	known := knownClients(t, client)
	sc := startScript(t, fmt.Sprintf("stty cols 80 rows 24; %s -L %s open", orreryPath(), name), env.vars()...)
	tty := waitForNewClient(t, client, "s2", known, sc)
	killTreesAtCleanup(t, client, tty)
	waitForTreePopup(t, client, tty, sc)
}

func TestOpenNamedSessionStartsNoTree(t *testing.T) {
	t.Parallel()
	w := setupOpen(t)
	killTreesAtCleanup(t, w.client, w.invoking)
	killTreesAtCleanup(t, w.client, w.other)
	pane := w.runInPane(t, "open s2")
	waitForScreen(t, w.client, pane, "exit 0")
	for _, tty := range []string{w.invoking, w.other} {
		pids, err := treePIDs(serverSocket(t, w.client), tty)
		if err != nil {
			t.Fatalf("find tree processes for %s: %v", tty, err)
		}
		if len(pids) != 0 {
			t.Fatalf("tree processes %v started for %s by open s2", pids, tty)
		}
	}
}

// pushEndpoint is a fake Web Push service: a TLS server that records each request it receives, and the user agent
// key and auth secret that a subscription to it carries.
type pushEndpoint struct {
	server   *httptest.Server
	key      *ecdh.PrivateKey
	auth     []byte
	requests chan pushRequest
	// drop makes the endpoint close each push's connection without a reply, as an endpoint that is gone fails a post.
	drop atomic.Bool
}

// pushRequest is one POST a fake endpoint received.
type pushRequest struct {
	encoding string
	body     []byte
}

// newPushEndpoint starts a fake endpoint on 127.0.0.1 with fresh subscription keys. Its server closes at cleanup.
func newPushEndpoint(t *testing.T) *pushEndpoint {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate user agent key: %v", err)
	}
	auth := make([]byte, 16)
	if _, err = rand.Read(auth); err != nil {
		t.Fatalf("generate auth secret: %v", err)
	}
	ep := &pushEndpoint{key: key, auth: auth, requests: make(chan pushRequest, 8)}
	ep.server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if ep.drop.Load() {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Errorf("hijack push: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			t.Errorf("read push body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		ep.requests <- pushRequest{encoding: req.Header.Get("Content-Encoding"), body: body}
		w.WriteHeader(http.StatusCreated)
	}))
	t.Cleanup(ep.server.Close)
	return ep
}

// subscription returns the subscription a client registers for the endpoint.
func (ep *pushEndpoint) subscription() push.Subscription {
	return push.Subscription{
		Endpoint: ep.server.URL + "/push/example",
		P256dh:   base64.RawURLEncoding.EncodeToString(ep.key.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(ep.auth),
	}
}

// registerPush stores the subscriptions for endpoints in the push store under stateHome, where orreryd reads them.
func registerPush(t *testing.T, stateHome string, endpoints ...*pushEndpoint) {
	t.Helper()
	store, err := push.NewStore(filepath.Join(stateHome, "orrery", "push.json"), []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("open push store: %v", err)
	}
	for _, ep := range endpoints {
		if err = store.Add(ep.subscription()); err != nil {
			t.Fatalf("register push endpoint: %v", err)
		}
	}
}

// startPushDaemon starts orreryd for server with the fake claude script, the push store under stateHome, and
// SSL_CERT_FILE trusting the certificate of ep's server, with the session service on (sessionFlags), since the pushes
// it tests are sent for the panes the controller's node reports. extra is passed as more flags. It waits for the
// listener and returns the daemon and socket.
func startPushDaemon(
	t *testing.T,
	server, dir, stateHome string,
	ep *pushEndpoint,
	extra ...string,
) (*orreryProcess, string) {
	t.Helper()
	fakeClaude := filepath.Join(dir, "fake-claude.sh")
	writeFile(t, fakeClaude, fakeClaudeScript, 0o700)
	roots := filepath.Join(dir, "push-roots.pem")
	writeFile(t, roots, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ep.server.Certificate().Raw})),
		0o600)
	socket := filepath.Join(dir, "orreryd.sock")
	args := slices.Concat([]string{
		"-L", server, "--socket", socket, "--judge-delay", judgeDelay, "--judge-timeout", judgeTimeout,
		"--claude", fakeClaude, "--summary-model", exampleContextName + "=" + exampleModel, "--push-host", "127.0.0.1",
	}, sessionFlags(t), extra)
	// HOME is dir, so the daemon's session registry is the test's own and not the developer's, whose live sessions would
	// otherwise bind this server's panes.
	daemon := startBinary(t, "orreryd",
		scrubbedEnv("XDG_STATE_HOME="+stateHome, "SSL_CERT_FILE="+roots, "HOME="+dir), args...)
	daemon.waitForListener(t, socket)
	return daemon, socket
}

// nextPush returns the next request ep received. It has no deadline of its own.
func nextPush(t *testing.T, ep *pushEndpoint) pushRequest {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		select {
		case got := <-ep.requests:
			return got
		case <-ticker.C:
			stopIfFailed(t)
		}
	}
}

// nextNote reads the next request ep received, failing the test unless it is one aes128gcm body, and returns the
// notification that body decrypts to. It has no deadline of its own.
func nextNote(t *testing.T, ep *pushEndpoint) map[string]string {
	t.Helper()
	got := nextPush(t, ep)
	if got.encoding != "aes128gcm" {
		t.Fatalf("Content-Encoding %q, want aes128gcm", got.encoding)
	}
	var note map[string]string
	if err := json.Unmarshal(decryptPush(t, got.body, ep.key, ep.auth), &note); err != nil {
		t.Fatalf("decode notification: %v", err)
	}
	return note
}

// assertPushed reads the next request ep received and fails unless its notification is for pane in state. It returns
// the notification. It has no deadline of its own.
func assertPushed(
	t *testing.T,
	ep *pushEndpoint,
	pane string,
	state protocol.State,
) map[string]string {
	t.Helper()
	note := nextNote(t, ep)
	if note["pane"] != pane || note["state"] != string(state) {
		t.Fatalf("notification pane %q state %q, want pane %q state %q", note["pane"], note["state"], pane, state)
	}
	return note
}

// decryptPush is the user agent side of RFC 8291 for an aes128gcm body with one record. It returns the plaintext
// without its padding delimiter.
func decryptPush(t *testing.T, body []byte, uaPrivate *ecdh.PrivateKey, authSecret []byte) []byte {
	t.Helper()
	const (
		saltLen   = 16
		keyIDLen  = 65
		headerLen = saltLen + 4 + 1 + keyIDLen
		recordLen = 4096
		delimiter = 0x02
	)
	if len(body) <= headerLen {
		t.Fatalf("push body is %d bytes, shorter than its header", len(body))
	}
	salt := body[:saltLen]
	if rs := binary.BigEndian.Uint32(body[saltLen : saltLen+4]); rs != recordLen {
		t.Fatalf("record size %d, want %d", rs, recordLen)
	}
	if idlen := int(body[saltLen+4]); idlen != keyIDLen {
		t.Fatalf("key id length %d, want %d", idlen, keyIDLen)
	}
	keyID := body[saltLen+5 : headerLen]
	asPublic, err := ecdh.P256().NewPublicKey(keyID)
	if err != nil {
		t.Fatalf("key id is not a P-256 point: %v", err)
	}
	secret, err := uaPrivate.ECDH(asPublic)
	if err != nil {
		t.Fatalf("ecdh: %v", err)
	}
	ikm, err := hkdf.Key(sha256.New, secret, authSecret,
		"WebPush: info\x00"+string(uaPrivate.PublicKey().Bytes())+string(keyID), 32)
	if err != nil {
		t.Fatalf("derive ikm: %v", err)
	}
	cek, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		t.Fatalf("derive cek: %v", err)
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		t.Fatalf("derive nonce: %v", err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatalf("aes: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	padded, err := gcm.Open(nil, nonce, body[headerLen:], nil)
	if err != nil {
		t.Fatalf("open record: %v", err)
	}
	if len(padded) == 0 || padded[len(padded)-1] != delimiter {
		t.Fatalf("record lacks its last-record delimiter")
	}
	return padded[:len(padded)-1]
}

func TestOrrerydPushesEncryptedNotifications(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	endpoint := newPushEndpoint(t)
	registerPush(t, stateHome, endpoint)
	daemon, _ := startPushDaemon(t, name, dir, stateHome, endpoint)
	session := startClaudeSession(t, client, dir, pane, dir)
	session.appendTranscript(t, exampleTranscript)
	session.appendTranscript(t, toolUseLine(t, "toolu_example", "example-tool", map[string]any{"command": "example"}))
	session.setStatus(t, paneregistry.StatusWaiting, paneregistry.WaitingPermission)
	assertPushed(t, endpoint, pane, protocol.StateWaiting)

	session.appendTranscript(t, assistantTextLine(t, exampleLastMessage))
	session.setStatus(t, paneregistry.StatusIdle, "")
	// The done alert supersedes the waiting alert of the same pane, so the phone first gets that alert's clear, sent
	// before the done push.
	if cleared := nextNote(t, endpoint); cleared["kind"] != "clear" || cleared["pane"] != pane {
		t.Fatalf("notification %v, want the clear of the superseded waiting alert for pane %s", cleared, pane)
	}
	assertPushed(t, endpoint, pane, protocol.StateDone)

	// orreryd awaits every notification before it exits, so a request still queued after the stop is an extra one.
	wantExit(t, daemon.stop(t), 0)
	if extra := len(endpoint.requests); extra != 0 {
		t.Fatalf("%d push requests beyond one per transition", extra)
	}
}

func TestOrrerydPushFailureHidesEndpointURL(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "sleep 300")
	dir := t.TempDir()
	stateHome := filepath.Join(dir, "state")
	live := newPushEndpoint(t)
	// The gone endpoint stays held and drops each push, so no other test's endpoint can answer at its address.
	closed := newPushEndpoint(t)
	closed.drop.Store(true)
	registerPush(t, stateHome, live, closed)
	daemon, _ := startPushDaemon(t, name, dir, stateHome, live)

	session := startClaudeSession(t, client, dir, pane, dir)
	session.appendTranscript(t, toolUseLine(t, "toolu_example", "example-tool", map[string]any{"command": "example"}))
	session.setStatus(t, paneregistry.StatusWaiting, paneregistry.WaitingPermission)
	assertPushed(t, live, pane, protocol.StateWaiting)

	out := daemon.stop(t)
	wantExit(t, out, 0)
	if !strings.Contains(out.stderr, "post push notification") {
		t.Fatalf("stderr %q lacks the logged push failure", out.stderr)
	}
	if endpoint := closed.subscription().Endpoint; strings.Contains(out.stderr, endpoint) {
		t.Fatalf("stderr %q contains the endpoint URL %s", out.stderr, endpoint)
	}
}

func TestOrrerydWithoutPushStoreExitsOne(t *testing.T) {
	t.Parallel()
	// Without XDG_STATE_HOME or HOME the push store has no path, so orreryd exits before it listens.
	var env []string
	for _, entry := range scrubbedEnv() {
		if !strings.HasPrefix(entry, "XDG_STATE_HOME=") && !strings.HasPrefix(entry, "HOME=") {
			env = append(env, entry)
		}
	}
	socket := filepath.Join(t.TempDir(), "orreryd.sock")
	daemon := startExitingOrreryd(t, env, "--socket", socket)
	out := daemon.exitOutcome(t)
	wantExit(t, out, 1)
	if !strings.Contains(out.stderr, "push store") {
		t.Fatalf("stderr %q, want a push store error", out.stderr)
	}
}

// Synthetic values for the serve tests. The logins are invented, and the push host is a store allow-list entry
// only: no test sends to it.
const (
	exampleLogin  = "example-user@example.test"
	otherLogin    = "second-user@example.test"
	strangerLogin = "stranger@example.test"
	exampleDevice = "synthetic-device-example"
	otherDevice   = "synthetic-device-second"
	servePushHost = "push.example.test"
	serveEndpoint = "https://" + servePushHost + "/synthetic-topic"
	serveClient   = "example-client"
	unusedServer  = "orrery-integration-unused"
)

// loopbackListen returns a --listen address on a random loopback IP with port 0, for serve to bind a port of its own
// choosing. A test that picks a free port and passes it on races any other process that binds that port meanwhile:
// one on the wildcard address takes connections to every loopback IP, serve's bind then fails, and the test's calls
// reach the other process.
func loopbackListen(t *testing.T) string {
	t.Helper()
	var octets [3]byte
	if _, err := rand.Read(octets[:]); err != nil {
		t.Fatalf("pick a loopback IP: %v", err)
	}
	ip := net.IPv4(127, 1+octets[0]%254, 1+octets[1]%254, 1+octets[2]%254)
	return net.JoinHostPort(ip.String(), "0")
}

// serveAddr waits until serve has written the address it bound to stderr, and returns it. It has no deadline of its
// own, and fails at once when serve exits first.
func (p *orreryProcess) serveAddr(t *testing.T) string {
	t.Helper()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		for line := range strings.SplitSeq(p.stderr.String(), "\n") {
			if addr, ok := strings.CutPrefix(line, serveListeningLog); ok {
				return addr
			}
		}
		select {
		case <-p.done:
			t.Fatalf("%s exited before it wrote %q; stderr %q", p.name, serveListeningLog, p.stderr.String())
		case <-ticker.C:
			stopIfFailed(t)
		}
	}
}

// startServe starts the built orrery serving the API for tmux server name, with one --allow-login per login and
// XDG_STATE_HOME under stateHome, on a port of its own choosing (see serveAddr). It returns the process and the
// address serve bound.
// startServe starts orrery serve for tmux server name, with the store under stateHome, the hosts file under configHome,
// and the controller's orreryd on socket, which serve's panes reach through its session socket.
func startServe(t *testing.T, stateHome, configHome, socket, name string, logins ...string) (*orreryProcess, string) {
	t.Helper()
	loginFlags := make([]string, 0, 2*len(logins))
	for _, login := range logins {
		loginFlags = append(loginFlags, "--allow-login", login)
	}
	args := slices.Concat([]string{"-L", name, "--socket", socket, "serve", "--listen", loopbackListen(t),
		"--control-timeout", controlTimeout, "--push-host", servePushHost}, loginFlags)
	p := startBinary(t, "orrery", scrubbedEnv("XDG_STATE_HOME="+stateHome, "XDG_CONFIG_HOME="+configHome), args...)
	addr := p.serveAddr(t)
	return p, addr
}

// apiResponse is the status and body of one answer from the serve API.
type apiResponse struct {
	status int
	body   string
}

// apiDo sends one request with headers to target and returns the answer.
func apiDo(t *testing.T, method, target, body string, headers map[string]string) apiResponse {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build %s %s: %v", method, target, err)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	httpClient := &http.Client{}
	resp, err := httpClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s: %v", method, target, err)
	}
	return apiResponse{status: resp.StatusCode, body: string(raw)}
}

// deviceOf returns the device the serve tests register for login and send its calls from, or "" for a login that
// registers none.
func deviceOf(login string) string {
	switch login {
	case exampleLogin:
		return exampleDevice
	case otherLogin:
		return otherDevice
	}
	return ""
}

// guardHeaders returns the headers of a Connect request from login that carries the client header the guard needs,
// and the device the login registered, when it has one.
func guardHeaders(login string) map[string]string {
	headers := map[string]string{server.HeaderLogin: login, server.HeaderClient: serveClient}
	if device := deviceOf(login); device != "" {
		headers[clientinbox.HeaderDevice] = device
	}
	return headers
}

// registerServeDevices registers the device of each login through Devices.Register at base, as each login's app does,
// so the calls that follow pass the device check. It fails the test when a registration is refused.
func registerServeDevices(t *testing.T, base string, logins ...string) {
	t.Helper()
	devices := orreryv1connect.NewDevicesClient(&http.Client{}, base)
	for _, login := range logins {
		req := withHeaders(&orreryv1.DevicesRegisterRequest{
			Id: deviceOf(login), Kind: orreryv1.DeviceKind_DEVICE_KIND_ANDROID, Name: "synthetic phone",
		}, guardHeaders(login))
		if _, err := devices.Register(t.Context(), req); err != nil {
			t.Fatalf("Devices.Register for %s: %v", login, err)
		}
	}
}

// withHeaders returns a Connect request for msg that carries headers.
func withHeaders[T any](msg *T, headers map[string]string) *connect.Request[T] {
	req := connect.NewRequest(msg)
	for key, value := range headers {
		req.Header().Set(key, value)
	}
	return req
}

// wantStatus fails the test unless got has the status want, showing the body.
func wantStatus(t *testing.T, got apiResponse, want int) {
	t.Helper()
	if got.status != want {
		t.Fatalf("status %d, want %d; body %q", got.status, want, got.body)
	}
}

// freshSubscription returns a subscription for endpoint with fresh P-256 and auth keys, as a browser would send.
func freshSubscription(t *testing.T, endpoint string) push.Subscription {
	t.Helper()
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate subscription key: %v", err)
	}
	auth := make([]byte, 16)
	if _, err = rand.Read(auth); err != nil {
		t.Fatalf("generate subscription auth: %v", err)
	}
	return push.Subscription{
		Endpoint: endpoint,
		P256dh:   base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(auth),
	}
}

// registerBody returns the binary Push.Register request that stores sub.
func registerBody(t *testing.T, sub push.Subscription) string {
	t.Helper()
	raw, err := proto.Marshal(&orreryv1.RegisterRequest{Endpoint: sub.Endpoint, P256Dh: sub.P256dh, Auth: sub.Auth})
	if err != nil {
		t.Fatalf("encode subscription: %v", err)
	}
	return string(raw)
}

// assertServeAPI proves the Panes calls admit each allowed login, refuse a call without one or with a stranger's, and
// serve the pane's screen as text.
func assertServeAPI(t *testing.T, base, pane string) {
	t.Helper()
	ctx := t.Context()
	panes := orreryv1connect.NewPanesClient(&http.Client{}, base)
	for _, login := range []string{exampleLogin, otherLogin} {
		listed, err := panes.List(ctx, withHeaders(&orreryv1.PanesListRequest{}, guardHeaders(login)))
		if err != nil {
			t.Fatalf("Panes.List for %s: %v", login, err)
		}
		if got := listed.Msg.GetPanes(); len(got) != 1 || got[0].GetId() != pane {
			t.Fatalf("panes %v for %s, want exactly pane %s", got, login, pane)
		}
	}
	listPath := base + orreryv1connect.PanesListProcedure
	noLogin := map[string]string{server.HeaderClient: serveClient}
	wantStatus(t, apiDo(t, http.MethodGet, listPath, "", noLogin), http.StatusForbidden)
	wantStatus(t, apiDo(t, http.MethodGet, listPath, "", guardHeaders(strangerLogin)), http.StatusForbidden)

	// A pane call names the host the listing gave the pane, which for the controller's own pane is testHost.
	screen, err := panes.Screen(ctx, withHeaders(&orreryv1.ScreenRequest{Pane: pane, Host: testHost},
		guardHeaders(exampleLogin)))
	if err != nil {
		t.Fatalf("Panes.Screen: %v", err)
	}
	if !strings.Contains(string(screen.Msg.GetScreen()), "example-screen") {
		t.Fatalf("screen %q does not show the pane's text", screen.Msg.GetScreen())
	}
}

// assertServeWrites proves a Push.Register call stores a subscription from an allowed login that sends the client
// header and its device, and that the guard refuses the same call without the header and stores nothing.
func assertServeWrites(t *testing.T, base, stateHome string) {
	t.Helper()
	target := base + orreryv1connect.PushRegisterProcedure
	writeHeaders := map[string]string{
		server.HeaderLogin:       exampleLogin,
		server.HeaderClient:      serveClient,
		clientinbox.HeaderDevice: exampleDevice,
		"Content-Type":           "application/proto",
	}
	register := apiDo(t, http.MethodPost, target, registerBody(t, freshSubscription(t, serveEndpoint)), writeHeaders)
	wantStatus(t, register, http.StatusOK)

	forged := registerBody(t, freshSubscription(t, "https://"+servePushHost+"/synthetic-forged"))
	withoutClient := map[string]string{server.HeaderLogin: exampleLogin, "Content-Type": "application/proto"}
	wantStatus(t, apiDo(t, http.MethodPost, target, forged, withoutClient), http.StatusForbidden)

	stored, err := push.NewStore(filepath.Join(stateHome, "orrery", "push.json"), []string{servePushHost})
	if err != nil {
		t.Fatalf("open push store: %v", err)
	}
	subs, err := stored.List()
	if err != nil {
		t.Fatalf("list push store: %v", err)
	}
	if len(subs) != 1 || subs[0].Endpoint != serveEndpoint {
		t.Fatalf("store holds %+v, want only %s", subs, serveEndpoint)
	}
}

// startControllerDaemon starts orreryd on a socket in dir, for tmux server server with its store under stateHome, and
// returns it with its socket. startProcess starts the controller's node beside it, so the controller's panes reach the
// store and its calls reach the node, as they do on the controller's machine.
func startControllerDaemon(t *testing.T, server, dir, stateHome string) (*orreryProcess, string) {
	t.Helper()
	fakeClaude := filepath.Join(dir, "fake-claude.sh")
	writeFile(t, fakeClaude, fakeClaudeScript, 0o700)
	socket := filepath.Join(dir, "orreryd.sock")
	args := slices.Concat([]string{"-L", server, "--socket", socket, "--claude", fakeClaude}, sessionFlags(t))
	daemon := startBinary(t, "orreryd", scrubbedEnv("XDG_STATE_HOME="+stateHome, "HOME="+dir), args...)
	daemon.waitForListener(t, socket)
	return daemon, socket
}

// waitForServePane waits until serve lists pane for exampleLogin, which it does once the controller's node has reported
// the pane to the store.
func waitForServePane(t *testing.T, base, pane string) {
	t.Helper()
	panes := orreryv1connect.NewPanesClient(&http.Client{}, base)
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	for {
		stopIfFailed(t)
		listed, err := panes.List(t.Context(), withHeaders(&orreryv1.PanesListRequest{}, guardHeaders(exampleLogin)))
		if err != nil {
			t.Fatalf("Panes.List for %s: %v", exampleLogin, err)
		}
		for _, got := range listed.Msg.GetPanes() {
			if got.GetId() == pane {
				return
			}
		}
		<-ticker.C
	}
}

func TestServeServesAPIOnLoopback(t *testing.T) {
	t.Parallel()
	client, name := newServer(t)
	pane := startPane(t, client, "echo example-screen; sleep 300")
	waitForScreen(t, client, pane, "example-screen")
	stateHome := t.TempDir()
	// serve names its controller by the hosts file's name, which is the name the controller's orreryd and node carry.
	configHome := t.TempDir()
	hostsDir := filepath.Join(configHome, "orrery")
	if err := os.Mkdir(hostsDir, 0o700); err != nil {
		t.Fatalf("make hosts directory: %v", err)
	}
	writeFile(t, filepath.Join(hostsDir, "hosts.toml"), "name = \""+testHost+"\"\n", 0o600)
	_, socket := startControllerDaemon(t, name, t.TempDir(), stateHome)
	daemon, addr := startServe(t, stateHome, configHome, socket, name, exampleLogin, otherLogin)
	registerServeDevices(t, "http://"+addr, exampleLogin, otherLogin)

	waitForServePane(t, "http://"+addr, pane)
	assertServeAPI(t, "http://"+addr, pane)
	assertServeWrites(t, "http://"+addr, stateHome)
	out := daemon.stop(t)
	wantExit(t, out, 0)
	if want := serveListeningLog + addr + "\n"; out.stderr != want {
		t.Fatalf("serve wrote stderr %q, want only its listening line %q", out.stderr, want)
	}
}

func TestServeRefusesNonLoopbackListen(t *testing.T) {
	t.Parallel()
	// Listen refuses each address before it binds, so the refusal names the address and no port is opened.
	for _, listen := range []string{"0.0.0.0:0", "192.0.2.1:0", "localhost:0", ":0"} {
		t.Run(listen, func(t *testing.T) {
			t.Parallel()
			// The config is the test's own, so a hosts.toml on the machine cannot refuse serve before Listen does.
			env := scrubbedEnv("XDG_STATE_HOME="+t.TempDir(), "XDG_CONFIG_HOME="+t.TempDir())
			out := runCommand(t, "orrery", "", env, "-L", unusedServer, "serve",
				"--listen", listen, "--allow-login", exampleLogin)
			wantExit(t, out, 1)
			if !strings.Contains(out.stderr, "is not a loopback IP literal") {
				t.Fatalf("stderr %q, want the loopback refusal", out.stderr)
			}
		})
	}
}

func TestServeUsageExitCodes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
	}{
		{name: "no --listen", args: []string{"--allow-login", exampleLogin}},
		{name: "no --allow-login", args: []string{"--listen", "127.0.0.1:0"}},
		{name: "unexpected argument", args: []string{
			"--listen", "127.0.0.1:0", "--allow-login", exampleLogin, "extra",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"-L", unusedServer, "serve"}, tc.args...)
			out := runCommand(t, "orrery", "", scrubbedEnv("XDG_STATE_HOME="+t.TempDir()), args...)
			wantExit(t, out, 2)
			if !strings.HasPrefix(out.stderr, "orrery: ") || !strings.Contains(out.stderr, "  serve --listen ADDR") {
				t.Fatalf("stderr %q, want an orrery: message and usage text that lists serve", out.stderr)
			}
		})
	}
}

// fakeClaudeEnv names the environment variable TestMain sets to the path of the wrapper that runs the fake claude with
// git on its PATH. An environment variable rather than a package variable carries it, as GIT_CONFIG_GLOBAL is carried.
const fakeClaudeEnv = "ORRERY_TEST_FAKE_CLAUDE"

// writeFakeClaudeWrapper writes, in dir, a script that puts the directory of the git on the test's PATH first on PATH
// and then runs the fake claude at script, and returns the script's path. A session's login shell rebuilds PATH from
// its HOME, which holds no git on a host where git is not in a system profile, and the fake's STEPDONE commits with git,
// so the wrapper makes a committing fake commit on every host, as it does on CI.
func writeFakeClaudeWrapper(dir, script string) (string, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return "", fmt.Errorf("find git for the fake claude: %w", err)
	}
	git, err = filepath.Abs(git)
	if err != nil {
		return "", fmt.Errorf("absolute git path: %w", err)
	}
	script, err = filepath.Abs(script)
	if err != nil {
		return "", fmt.Errorf("absolute fake claude path: %w", err)
	}
	body := "#!/bin/sh\nPATH=" + shellQuote(filepath.Dir(git)) + ":\"$PATH\"\nexport PATH\nexec " + shellQuote(script) +
		" \"$@\"\n"
	wrapper := filepath.Join(dir, "fakeclaude")
	if err = exectest.Write(wrapper, []byte(body), 0o700); err != nil {
		return "", fmt.Errorf("write fake claude wrapper: %w", err)
	}
	return wrapper, nil
}

// shellQuote quotes s as one single-quoted shell word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
