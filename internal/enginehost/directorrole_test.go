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
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/roles/rolestest"
)

// holderPlaceholder stands for the holder binary in an argv line. Each test run builds that binary at a path of its own,
// so the argv the base commit recorded names it so too (see directorArgvBase).
const holderPlaceholder = "{holder}"

// directorArgvBase is the argv the base commit dfc1b37e0 builds for the requests these tests make, with the holder binary
// named holderPlaceholder. The base commit's code generated testdata/director-argv-dfc1b37e0.json.
type directorArgvBase struct {
	Start                  string `json:"start"`
	Respawn                string `json:"respawn"`
	StartModel             string `json:"start_model"`
	RespawnAfterStartModel string `json:"respawn_after_start_model"`
}

// loadDirectorArgvBase reads the argv the base commit recorded.
func loadDirectorArgvBase(t *testing.T) directorArgvBase {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "director-argv-dfc1b37e0.json"))
	if err != nil {
		t.Fatalf("read the base argv: %v", err)
	}
	var base directorArgvBase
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

// fullDirectorRole returns the director role with every field set.
func fullDirectorRole() roles.Role {
	return roles.Role{
		Name:    directorRole,
		Harness: roles.HarnessClaude,
		Model:   "sonnet",
		Effort:  "high",
		Prompt:  "Review",
		Allow:   []string{"Read", "Grep"},
		Deny:    []string{"Bash"},
	}
}

// directorEnviron returns the environment of a director test's manager: the PATH, a HOME of its own, and the config home
// its role file is read from.
func directorEnviron(t *testing.T, configHome string) []string {
	t.Helper()
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "XDG_CONFIG_HOME=" + configHome}
}

// directorSink is the NoticeSink of the director tests. It keeps every notice it is given, and it sends the body of each
// done notice to replies, so a test waits for a session's reply by receiving from replies, not by polling.
type directorSink struct {
	mu      sync.Mutex
	notices []Notice
	replies chan string
}

// newDirectorSink returns an empty directorSink.
func newDirectorSink() *directorSink {
	return &directorSink{replies: make(chan string, 16)}
}

// Notify records n, and sends the body of a done notice to replies.
func (s *directorSink) Notify(_ context.Context, n Notice) {
	s.mu.Lock()
	s.notices = append(s.notices, n)
	s.mu.Unlock()
	if n.State == string(protocol.StateDone) {
		s.replies <- n.Body
	}
}

// Changed is a no-op: the director tests read no change.
func (s *directorSink) Changed(context.Context, string) {}

// Seen is a no-op: the director tests read no seen report.
func (s *directorSink) Seen(context.Context, string, time.Time) {}

// got returns a copy of the notices received so far.
func (s *directorSink) got() []Notice {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Notice(nil), s.notices...)
}

// awaitReply waits until a session's turn ends with a reply whose text is text.
func (s *directorSink) awaitReply(text string) {
	for body := range s.replies {
		if body == text {
			return
		}
	}
}

// newDirectorManager returns a manager that runs the fake claude under environ, sends its notices to sink and runs its
// sessions on hosts, with the controller named hostName (see Config).
func newDirectorManager(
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

// startDirectorSession starts a session on host, which is "" for the controller, with model in a directory of its own. It
// waits for the session's first reply, which claude has been started by, and returns the id, the directory and the argv line
// claude recorded for the start.
func startDirectorSession(t *testing.T, m *Manager, sink *directorSink, host, model string) (id, dir, argv string) {
	t.Helper()
	dir = t.TempDir()
	id, err := m.Start(t.Context(), StartRequest{Dir: dir, Prompt: "hi", Model: model, Host: host})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	sink.awaitReply("fake reply 1")
	return id, dir, normalizeArgv(t, fakeArgs(t, dir)[0])
}

// respawnDirectorSession stops session id, resumes it with a Say, and waits for its second reply. It returns the argv line
// claude recorded for the respawn.
func respawnDirectorSession(t *testing.T, m *Manager, sink *directorSink, id, dir string) string {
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

// requireFullDirectorFlags checks that args holds the flags of fullDirectorRole, and none of the flags that would make
// claude run an agent or drop its own MCP servers.
func requireFullDirectorFlags(t *testing.T, args string) {
	t.Helper()
	for _, flag := range []struct{ name, value string }{
		{"--model", "sonnet"},
		{"--effort", "high"},
		{"--append-system-prompt", "Review"},
		{"--tools", "Read,Grep"},
		{"--disallowedTools", "Bash"},
	} {
		if !hasFlagValue(args, flag.name, flag.value) {
			t.Fatalf("args %q lack %s %s", args, flag.name, flag.value)
		}
	}
	for _, flag := range []string{"--agent", "--agents", "--strict-mcp-config"} {
		if hasArg(args, flag) {
			t.Fatalf("args %q carry %s, want none", args, flag)
		}
	}
}

// directorRoleNotices returns the notices the sink received that tell the owner the director role does not apply.
func directorRoleNotices(sink *directorSink) []Notice {
	var out []Notice
	for _, n := range sink.got() {
		if strings.Contains(n.Body, "director role does not apply") {
			out = append(out, n)
		}
	}
	return out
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

// TestDirectorRoleEmptyRoleAddsOnlyActivityHint runs a director role that sets nothing. A start and its respawn take the
// base argv plus the shared activity instruction, with and without a start model.
func TestDirectorRoleEmptyRoleAddsOnlyActivityHint(t *testing.T) {
	t.Parallel()
	base := loadDirectorArgvBase(t)
	configHome := t.TempDir()
	rolestest.Write(t, configHome, roles.Role{Name: directorRole, Harness: roles.HarnessClaude})
	for _, tc := range []struct {
		name, model, start, respawn string
	}{
		{name: "no start model", model: "", start: base.Start, respawn: base.Respawn},
		{name: "start model", model: "haiku", start: base.StartModel, respawn: base.RespawnAfterStartModel},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sink := newDirectorSink()
			m := newDirectorManager(t, directorEnviron(t, configHome), sink, "", nil)
			id, dir, start := startDirectorSession(t, m, sink, "", tc.model)
			const hint = " --append-system-prompt " + activityHint + " " + commandHint
			if start != tc.start+hint {
				t.Fatalf("start argv = %q, want %q", start, tc.start+hint)
			}
			if respawn := respawnDirectorSession(t, m, sink, id, dir); respawn != tc.respawn+hint {
				t.Fatalf("respawn argv = %q, want %q", respawn, tc.respawn+hint)
			}
		})
	}
}

// TestDirectorRoleFullRoleGivesFlagsOnStartAndRespawn runs a director role with every field set. Its start and its respawn
// both run claude with the role's model, effort, prompt and tools as flags, and with no agent and no strict MCP config.
func TestDirectorRoleFullRoleGivesFlagsOnStartAndRespawn(t *testing.T) {
	t.Parallel()
	configHome := t.TempDir()
	rolestest.Write(t, configHome, fullDirectorRole())
	sink := newDirectorSink()
	m := newDirectorManager(t, directorEnviron(t, configHome), sink, "", nil)
	id, dir, start := startDirectorSession(t, m, sink, "", "")
	requireFullDirectorFlags(t, start)
	requireFullDirectorFlags(t, respawnDirectorSession(t, m, sink, id, dir))
}

// TestDirectorRoleStartModelWinsOverRoleModel runs a director role that names a model, and starts a session with another.
// The claude of the start runs the start's model, and not the role's.
func TestDirectorRoleStartModelWinsOverRoleModel(t *testing.T) {
	t.Parallel()
	configHome := t.TempDir()
	rolestest.Write(t, configHome, roles.Role{Name: directorRole, Harness: roles.HarnessClaude, Model: "sonnet"})
	sink := newDirectorSink()
	m := newDirectorManager(t, directorEnviron(t, configHome), sink, "", nil)
	_, _, start := startDirectorSession(t, m, sink, "", "haiku")
	if !hasFlagValue(start, "--model", "haiku") || strings.Contains(start, "sonnet") {
		t.Fatalf("start args = %q, want --model haiku and no role model", start)
	}
}

// TestDirectorRoleProfileSelector checks a gateway selector and its configured effort. A start override
// changes the model alone, and a later resume reads the current profile.
func TestDirectorRoleProfileSelector(t *testing.T) {
	t.Parallel()
	configHome := t.TempDir()
	role := fullDirectorRole()
	role.Model, role.Effort = "chatgpt/astra", "medium"
	rolestest.Write(t, configHome, role)
	sink := newDirectorSink()
	m := newDirectorManager(t, directorEnviron(t, configHome), sink, "", nil)
	id, dir, start := startDirectorSession(t, m, sink, "", "haiku")
	if !hasFlagValue(start, "--model", "haiku") || !hasFlagValue(start, "--effort", "medium") ||
		strings.Contains(start, role.Model) {
		t.Fatalf("override args = %q, want haiku with medium effort", start)
	}
	role.Effort = "high"
	rolestest.Write(t, configHome, role)
	resume := respawnDirectorSession(t, m, sink, id, dir)
	if !hasFlagValue(resume, "--model", "chatgpt/astra") || !hasFlagValue(resume, "--effort", "high") {
		t.Fatalf("resume args = %q, want chatgpt/astra with high effort", resume)
	}
}

// TestDirectorRoleRemoteHostArgvMatchesController runs a director role with every field set on a session of host b. The
// controller sends the role's fields to b through the launch, so b's claude runs with the same argv as a session the
// controller runs itself.
func TestDirectorRoleRemoteHostArgvMatchesController(t *testing.T) {
	t.Parallel()
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatalf("find sh: %v", err)
	}
	fleet := startNodeFleet(t, sh)
	configHome := t.TempDir()
	rolestest.Write(t, configHome, fullDirectorRole())
	environ := directorEnviron(t, configHome)
	// The controller's own host runs without the cron hook, as host b does, since the hook is the controller's alone.
	plain := holderhost.NewLocal(holderhost.LocalConfig{Shell: sh, Claude: fakeClaudePath(t), Environ: environ})
	localSink := newDirectorSink()
	local := newDirectorManager(t, environ, localSink, "", map[string]holderhost.Host{testHostName: plain})
	remoteSink := newDirectorSink()
	remote := newDirectorManager(t, environ, remoteSink, "a", map[string]holderhost.Host{"b": fleet.Holders["b"]})
	_, _, controllerArgv := startDirectorSession(t, local, localSink, "", "")
	_, _, nodeArgv := startDirectorSession(t, remote, remoteSink, "b", "")
	requireFullDirectorFlags(t, nodeArgv)
	if nodeArgv != controllerArgv {
		t.Fatalf("argv on b = %q, want the controller's %q", nodeArgv, controllerArgv)
	}
}

// TestDirectorRoleStepNeverGetsRole starts a step whose role file defines the director role with every field set. The step
// runs its agent with its own flags only: none of the director's flags reach it.
func TestDirectorRoleStepNeverGetsRole(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	configHome := t.TempDir()
	rolestest.Write(t, configHome, append(stepRoles(), fullDirectorRole())...)
	environ := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "XDG_CONFIG_HOME=" + configHome}
	m := newDirectorManager(t, environ, newDirectorSink(), "", nil)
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
	if !strings.Contains(args, "--append-system-prompt "+commandHint+" --agents") {
		t.Fatalf("expected only shared command guidance: %q", args)
	}
	for _, flag := range []string{"--model", "--effort", "--tools", "--disallowedTools"} {
		if hasArg(args, flag) {
			t.Fatalf("step args = %q, want no %s", args, flag)
		}
	}
}

// TestDirectorRoleMissingRoleStartsAsTodayAndNoticesOnce runs sessions with a role file that has no director table, and with
// no role file at all. Each start takes today's argv, a start model included, and the owner is told once, by a notice that
// names the file and the director role.
func TestDirectorRoleMissingRoleStartsAsTodayAndNoticesOnce(t *testing.T) {
	t.Parallel()
	base := loadDirectorArgvBase(t)
	for _, tc := range []struct {
		name  string
		roles []roles.Role
	}{
		{name: "file without director", roles: []roles.Role{{Name: "reviewer", Harness: roles.HarnessClaude}}},
		{name: "absent file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			configHome := t.TempDir()
			if tc.roles != nil {
				rolestest.Write(t, configHome, tc.roles...)
			}
			sink := newDirectorSink()
			m := newDirectorManager(t, directorEnviron(t, configHome), sink, "", nil)
			_, _, start := startDirectorSession(t, m, sink, "", "")
			if start != base.Start+" --append-system-prompt "+commandHint {
				t.Fatalf("start argv = %q, want the base commit's %q", start, base.Start)
			}
			_, _, startModel := startDirectorSession(t, m, sink, "", "haiku")
			if startModel != base.StartModel+" --append-system-prompt "+commandHint {
				t.Fatalf("start argv with a model = %q, want the base commit's %q", startModel, base.StartModel)
			}
			notices := directorRoleNotices(sink)
			if len(notices) != 1 {
				t.Fatalf("director notices = %+v, want one", notices)
			}
			file := filepath.Join(configHome, "orrery", "role-definitions.toml")
			if !strings.Contains(notices[0].Body, file) {
				t.Fatalf("notice %q does not name %s", notices[0].Body, file)
			}
		})
	}
}

// TestDirectorRoleNoticeRepeatsWhenItsCauseChanges runs sessions while the director role's cause changes: first no role
// file, then a role file with no director table, then that same file again. The owner is told once for each cause.
func TestDirectorRoleNoticeRepeatsWhenItsCauseChanges(t *testing.T) {
	t.Parallel()
	configHome := t.TempDir()
	sink := newDirectorSink()
	m := newDirectorManager(t, directorEnviron(t, configHome), sink, "", nil)
	startDirectorSession(t, m, sink, "", "")
	rolestest.Write(t, configHome, roles.Role{Name: "reviewer", Harness: roles.HarnessClaude})
	startDirectorSession(t, m, sink, "", "")
	startDirectorSession(t, m, sink, "", "")
	if n := len(directorRoleNotices(sink)); n != 2 {
		t.Fatalf("director notices = %+v, want two: one for each cause", directorRoleNotices(sink))
	}
}
