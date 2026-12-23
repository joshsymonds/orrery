package enginehost

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/engine/session"
	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/holderhost"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
)

// holderPlaceholder stands for the holder binary in an argv line. Each test run builds that binary at a path of its own,
// so the recorded argv names it so too (see sessionArgvBase).
const holderPlaceholder = "{holder}"

// sessionArgvBase is the argv of a session's start, with and without a model, with the holder binary named
// holderPlaceholder. It lacks the activity instruction. testdata/session-argv.json holds it.
type sessionArgvBase struct {
	Start      string `json:"start"`
	StartModel string `json:"start_model"`
}

// loadSessionArgvBase reads the recorded argv.
func loadSessionArgvBase(t *testing.T) sessionArgvBase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "session-argv.json"))
	if err != nil {
		t.Fatalf("read the base argv: %v", err)
	}
	var base sessionArgvBase
	if err = json.Unmarshal(data, &base); err != nil {
		t.Fatalf("decode the base argv: %v", err)
	}
	return base
}

// normalizeArgv returns the argv line with the holder binary of this run named holderPlaceholder.
func normalizeArgv(t *testing.T, line string) string {
	t.Helper()
	bin, err := holder.Binary("")
	if err != nil {
		t.Fatalf("find the holder binary: %v", err)
	}
	// Compare the historical launch apart from the separately asserted edit hook.
	line = strings.Replace(line, ","+postEdit(bin), "", 1)
	return strings.ReplaceAll(line, bin, holderPlaceholder)
}

// launchEnviron returns the environment of a launch test's manager: the PATH, a HOME of its own, and the config home
// its role file is read from.
func launchEnviron(t *testing.T, configHome string) []string {
	t.Helper()
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "XDG_CONFIG_HOME=" + configHome}
}

// replySink is the NoticeSink of the launch tests. It keeps every notice it is given, and it sends the body of each
// done notice to replies, so a test waits for a session's reply by receiving from replies, not by polling.
type replySink struct {
	mu      sync.Mutex
	notices []Notice
	replies chan string
}

// newReplySink returns an empty replySink.
func newReplySink() *replySink {
	return &replySink{replies: make(chan string, 16)}
}

// Notify records n, and sends the body of a done notice to replies.
func (s *replySink) Notify(_ context.Context, n Notice) {
	s.mu.Lock()
	s.notices = append(s.notices, n)
	s.mu.Unlock()
	if n.State == string(protocol.StateDone) {
		s.replies <- n.Body
	}
}

// Changed is a no-op: the launch tests read no change.
func (s *replySink) Changed(context.Context, string) {}

// Seen is a no-op: the launch tests read no seen report.
func (s *replySink) Seen(context.Context, string, time.Time) {}

// got returns a copy of the notices received so far.
func (s *replySink) got() []Notice {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Notice(nil), s.notices...)
}

// awaitReply waits until a session's turn ends with a reply whose text is text.
func (s *replySink) awaitReply(text string) {
	for body := range s.replies {
		if body == text {
			return
		}
	}
}

// newLaunchManager returns a manager that runs the fake claude under environ, sends its notices to sink and runs its
// sessions on hosts, with the controller named hostName (see Config).
func newLaunchManager(
	t *testing.T, environ []string, sink NoticeSink, hostName string, hosts map[string]holderhost.Host,
) *Manager {
	t.Helper()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	s, _ := openStore(t)
	writer := NewWriter(WriterConfig{Applier: s})
	startRun(t, writer)
	m := newHostedManager(t, Config{
		Shell:    sh,
		Claude:   fakeClaudePath(t),
		Environ:  environ,
		Writer:   writer,
		Now:      fixedClock,
		Notifier: sink,
		Store:    s,
		HostName: hostName,
		Hosts:    hosts,
	})
	t.Cleanup(m.Close)
	return m
}

// startLaunchSession starts a session on host, which is "" for the controller, with model in a directory of its own. It
// waits for the session's first reply, which claude has been started by, and returns the id, the directory and the argv line
// claude recorded for the start.
func startLaunchSession(t *testing.T, m *Manager, sink *replySink, host, model string) (id, dir, argv string) {
	t.Helper()
	dir = t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi", Model: model, Host: host})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	sink.awaitReply("fake reply 1")
	return id, dir, normalizeArgv(t, fakeArgs(t, dir)[0])
}

// respawnLaunchSession stops session id, resumes it with a Say, and waits for its second reply. It returns the argv line
// claude recorded for the respawn.
func respawnLaunchSession(t *testing.T, m *Manager, sink *replySink, id, dir string) string {
	t.Helper()
	if err := m.Stop(t.Context(), id); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := m.Say(t.Context(), SayRequest{ID: id, Text: "again"}); err != nil {
		t.Fatalf("Say of a stopped session: %v", err)
	}
	sink.awaitReply("fake reply 2")
	return normalizeArgv(t, fakeArgs(t, dir)[1])
}

// launchSignal is the StepObserver of the step test. Claude writes its arguments when it starts, before its first event,
// so the arguments are on disk once the observer has received an event, and started is closed then.
type launchSignal struct {
	once    sync.Once
	started chan struct{}
}

// newLaunchSignal returns a launchSignal that has received no event.
func newLaunchSignal() *launchSignal {
	return &launchSignal{started: make(chan struct{})}
}

// Event closes started on the first event.
func (o *launchSignal) Event(session.Event) {
	o.once.Do(func() { close(o.started) })
}

// Done reports false: the test's step never awaits a background task, so no turn end asks it.
func (o *launchSignal) Done(session.TurnEnded) bool { return false }

// Return is a no-op: the test does not read the step's return.
func (o *launchSignal) Return(session.TurnEnded) {}

// Exited is a no-op: the test does not read the step's exit.
func (o *launchSignal) Exited(string) {}

// TestSessionLaunchAddsOnlyActivityHint starts a session with and without a model. The start takes the recorded argv plus
// the activity instruction, and its respawn resumes the Claude session with the model the session last ran and the same
// instruction.
func TestSessionLaunchAddsOnlyActivityHint(t *testing.T) {
	t.Parallel()
	base := loadSessionArgvBase(t)
	for _, tc := range []struct {
		name, model, start string
	}{
		{name: "no start model", model: "", start: base.Start},
		{name: "start model", model: "haiku", start: base.StartModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := newReplySink()
			m := newLaunchManager(t, launchEnviron(t, t.TempDir()), sink, "", nil)
			id, dir, start := startLaunchSession(t, m, sink, "", tc.model)
			const hint = " --append-system-prompt " + activityHint
			if start != tc.start+hint {
				t.Fatalf("start argv = %q, want %q", start, tc.start+hint)
			}
			respawn := respawnLaunchSession(t, m, sink, id, dir)
			if !hasFlagValue(respawn, "--resume", "session_1") || !strings.Contains(respawn, hint) ||
				!hasFlagValue(respawn, "--model", "claude-haiku-5-5") {
				t.Fatalf("respawn argv = %q, want session_1 resumed on claude-haiku-5-5 with the activity instruction", respawn)
			}
		})
	}
}

// TestSessionLaunchRemoteHostArgvMatchesController starts a session with a model on host b. Host b's claude runs with the
// same argv as a session the controller runs itself.
func TestSessionLaunchRemoteHostArgvMatchesController(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	environ := launchEnviron(t, t.TempDir())
	// The controller's own host runs without the cron hook, as host b does, since the hook is the controller's alone.
	plain := holderhost.NewLocal(holderhost.LocalConfig{Shell: sh, Claude: fakeClaudePath(t), Environ: environ})
	localSink := newReplySink()
	local := newLaunchManager(t, environ, localSink, "", map[string]holderhost.Host{testHostName: plain})
	remoteSink := newReplySink()
	remote := newLaunchManager(t, environ, remoteSink, "a", map[string]holderhost.Host{"b": fleet.Holders["b"]})
	_, _, controllerArgv := startLaunchSession(t, local, localSink, "", "sonnet")
	_, _, nodeArgv := startLaunchSession(t, remote, remoteSink, "b", "sonnet")
	if !hasFlagValue(nodeArgv, "--model", "sonnet") || !strings.Contains(nodeArgv, activityHint) {
		t.Fatalf("argv on b = %q, want --model sonnet and the activity instruction", nodeArgv)
	}
	if nodeArgv != controllerArgv {
		t.Fatalf("argv on b = %q, want the controller's %q", nodeArgv, controllerArgv)
	}
}

// TestStepLaunchTakesOnlyItsOwnFlags starts a step. It runs its agent with its own flags only: none of the flags of a
// conversation reach it.
func TestStepLaunchTakesOnlyItsOwnFlags(t *testing.T) {
	t.Parallel()
	configHome := t.TempDir()
	rolestest.Write(t, configHome, stepRoles()...)
	m := newLaunchManager(t, launchEnviron(t, configHome), newReplySink(), "", nil)
	dir := t.TempDir()
	signal := newLaunchSignal()
	err := m.StartStep(t.Context(), StepSession{
		Files:    hostexec.NewLocal(),
		ID:       stepA,
		Dir:      dir,
		Prompt:   "hi",
		Agent:    "reviewer",
		Schema:   stepSchema,
		Observer: signal,
	})
	if err != nil {
		t.Fatalf("StartStep: %v", err)
	}
	<-signal.started
	args := normalizeArgv(t, fakeArgs(t, dir)[0])
	if !hasFlagValue(args, "--agent", "reviewer") || !hasArg(args, "--strict-mcp-config") {
		t.Fatalf("step args = %q, want --agent reviewer and --strict-mcp-config", args)
	}
	for _, flag := range []string{"--model", "--effort", "--append-system-prompt", "--tools", "--disallowedTools"} {
		if hasArg(args, flag) {
			t.Fatalf("step args = %q, want no %s", args, flag)
		}
	}
}
