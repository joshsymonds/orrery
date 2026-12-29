package delivery

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/clock"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
	"github.com/joshsymonds/orrery/internal/storetest"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// checkFixture is a Design whose submitted Candidate owes one mandatory check.
type checkFixture struct {
	*Controller
	writes *storetest.Counter
	runs   string
}

// newCheckFixture makes the check append a line to runs, then run script. Its test runs beside others.
func newCheckFixture(t *testing.T, script string) *checkFixture {
	t.Helper()
	t.Parallel()
	return newSerialCheckFixture(t, script, nil)
}

// newSerialCheckFixture is for a test that sets the environment of its workers.
func newSerialCheckFixture(t *testing.T, script string, intervals clock.Clock) *checkFixture {
	t.Helper()
	dir := t.TempDir()
	repo := filepath.Join(dir, "repo")
	git := func(args ...string) string {
		t.Helper()
		args = append([]string{"-C", repo, "-c", "user.name=Example", "-c", "user.email=author@example.test"}, args...)
		out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	git("init", "-q", "-b", "main")
	git("config", "--local", "orrery.environment", "host")
	git("commit", "-q", "--allow-empty", "-m", "Example")
	return seedCheckFixture(t, dir, git("rev-parse", "HEAD"), script, intervals)
}

func seedCheckFixture(t *testing.T, dir, revision, script string, intervals clock.Clock) *checkFixture {
	t.Helper()
	file := filepath.Join(dir, "private")
	storetest.Seed(t, file)
	option, counter := storetest.Counting()
	db, err := store.Open(t.Context(), file, option)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	f := &checkFixture{
		Controller: New(db, nil, dir, "local", slog.New(slog.DiscardHandler), intervals),
		writes:     counter,
		runs:       filepath.Join(dir, "runs"),
	}
	s := f.state(t)
	s.Generation = 1
	s.Execution = active
	s.Agreements = []*v1.AgreeRequest{
		{
			DesignId:            s.id,
			Repository:          filepath.Join(dir, "repo"),
			Base:                revision,
			CheckTimeoutSeconds: 120,
			Checks:              []string{"echo run >>'" + f.runs + "'\n" + script},
		},
	}
	// The Engineer's own generation is behind, so a notice is recorded for it and
	// no session is asked to take it.
	s.Invocations = []*v1.Invocation{{
		Id: "engineer", Role: engineer, State: running, Subject: subject(changeKind, "render"),
	}}
	s.Changes = []*v1.Change{{
		Commission: &v1.Commission{Id: "render"}, Generation: 1, Candidate: "fixed", Engineer: "engineer",
	}}
	s.Candidates = []*v1.Candidate{{
		Assembler:  "render",
		Submission: &v1.Submission{Id: "fixed", Changes: []string{"render"}}, Revision: revision, Generation: 1,
	}}
	s.Reviews = []*v1.Review{{Candidate: "fixed", Generation: 1}}
	if err = f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *checkFixture) state(t *testing.T) *state {
	t.Helper()
	s, err := f.load(t.Context(), "example")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// settle does one recovery pass and waits for the checks it started.
func (f *checkFixture) settle(t *testing.T) {
	t.Helper()
	if err := f.reconcile(t.Context(), "example"); err != nil {
		t.Fatal(err)
	}
	f.Wait()
}

func (f *checkFixture) wantRuns(t *testing.T, want int) {
	t.Helper()
	runs, err := os.ReadFile(f.runs)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if got := len(strings.Fields(string(runs))); got != want {
		t.Errorf("command ran %d times, want %d", got, want)
	}
}

func (f *checkFixture) wantRecovery(t *testing.T, want bool) {
	t.Helper()
	select {
	case <-f.retryScan:
		if !want {
			t.Error("recovery requested for a recorded outcome")
		}
	default:
		if want {
			t.Error("no recovery requested after a failed write")
		}
	}
}

// outcome requires one recorded start and one outcome of the check.
func (f *checkFixture) outcome(t *testing.T) *v1.Observation {
	t.Helper()
	s := f.state(t)
	causes := make([]string, 0, len(s.History))
	for _, h := range s.History {
		if h.Cause == "Candidate commands retired" {
			continue
		}
		causes = append(causes, h.Cause)
	}
	if want := []string{"mandatory check started", "mandatory check"}; !slices.Equal(causes, want) {
		t.Errorf("history %q, want %q", causes, want)
	}
	if len(s.Observations) != 1 || !slices.Equal(s.Candidates[0].Checks, []string{s.Observations[0].Id}) {
		t.Fatalf("checks %v, observations %v", s.Candidates[0].Checks, s.Observations)
	}
	return s.Observations[0]
}

// Exercise worker recovery with a voluntary base capture. Retired commands
// may never reach this path.
func (f *checkFixture) startCapture(t *testing.T) {
	t.Helper()
	s := f.state(t)
	now := f.now().UnixMilli()
	a := &v1.CommandAttempt{
		Id:        "base-probe",
		Actor:     "engineer",
		Origin:    baseCapture,
		Agreement: s.Generation,
		Host:      f.host,
		Subject:   s.Invocations[0].Subject,
		Execution: "probe",
		Submitted: now,
		Started:   now,
		Manifest: &v1.InputManifest{
			Revision:       s.agreement().Base,
			Directory:      ".",
			TimeoutSeconds: 120,
			Argv:           []string{"sh", shellFlags, s.agreement().Checks[0]},
		},
		Status: status(running, "dispatch committed", "probe", now),
	}
	a.Deadline = now + a.Manifest.TimeoutSeconds*1000
	s.Attempts = append(s.Attempts, a)
	f.history(s, a.Actor, a.Id, "capture started", a.Id, a.Subject)
	if err := f.stage(s, a); err != nil {
		t.Fatal(err)
	}
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
}

func (f *checkFixture) captureOutcome(t *testing.T) *v1.Observation {
	t.Helper()
	s := f.state(t)
	if len(s.Observations) != 1 || len(s.Candidates[0].Checks) != 0 || s.Observations[0].Origin != baseCapture {
		t.Fatal(s.Observations)
	}
	return s.Observations[0]
}

func TestFailedCaptureIsNotRepeated(t *testing.T) {
	f := newCheckFixture(t, "echo reason\nexit 9")
	f.startCapture(t)
	for range 2 {
		f.settle(t)
	}
	f.wantRuns(t, 1)
	f.wantRecovery(t, false)
	o := f.captureOutcome(t)
	if o.GetExitCode() != 9 || o.Evidence.Text != "reason\n" {
		t.Errorf("recorded %v", o)
	}
	if notices := f.state(t).Notices; len(notices) != 0 {
		t.Errorf("notices %v", notices)
	}
}

func TestNoCandidateCommandOnUpgrade(t *testing.T) {
	f := newCheckFixture(t, "true")
	s := f.state(t)
	a := f.newCheck(s, s.Candidates[0], "check/fixed/0", "")
	if err := f.save(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	f.settle(t)
	f.settle(t)
	f.wantRuns(t, 0)
	s = f.state(t)
	if s.attempt(a.Id).Status.Phase != superseded || len(s.Observations) != 0 || s.Reviews[0].Conclusion != 0 {
		t.Fatal(s.Attempts)
	}
}

// The command's result is known, so a failed write of it never runs the
// command again, however often the write fails.
func TestCaptureResultOutlivesFailedWrites(t *testing.T) {
	f := newCheckFixture(t, "echo seen\nexit 3")
	f.startCapture(t)
	ran := func(store.Call) bool { _, err := os.Stat(f.runs); return err == nil }
	for range 2 {
		f.writes.Fail(ran, errors.New("outcome rolled back"))
	}
	for range 2 {
		f.settle(t)
		f.wantRuns(t, 1)
		f.wantRecovery(t, true)
		if s := f.state(t); len(s.Observations) != 0 || len(s.Notices) != 0 {
			t.Fatalf("rolled back outcome visible: %v", s)
		}
	}
	f.settle(t)
	f.wantRuns(t, 1)
	f.wantRecovery(t, false)
	if o := f.captureOutcome(t); o.GetExitCode() != 3 || o.Evidence.Text != "seen\n" {
		t.Errorf("recorded %v", o)
	}
}

func TestCaptureDeadline(t *testing.T) {
	driver, err := clock.NewDriver(t.TempDir(), time.Date(2026, time.December, 23, 9, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(clock.Env, driver.Path())
	driven, err := clock.OpenDriven(driver.Path())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := driven.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	socket := filepath.Join(t.TempDir(), "held")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	held := make(chan net.Conn, 1)
	go func() {
		if conn, acceptErr := listener.Accept(); acceptErr == nil {
			held <- conn
		}
	}()
	f := newSerialCheckFixture(t, "echo partial\npython3 -c 'import socket,sys; s=socket.socket(socket.AF_UNIX); "+
		"s.connect(sys.argv[1]); s.recv(1)' '"+socket+"'", driven)
	f.startCapture(t)
	if err = f.reconcile(t.Context(), "example"); err != nil {
		t.Fatal(err)
	}
	guard, stopGuard := waittest.Guard(t)
	defer stopGuard()
	var conn net.Conn
	select {
	case conn = <-held:
		defer conn.Close()
	case <-guard:
		t.Fatal("command never started")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		select {
		case <-guard:
			cancel()
		case <-ctx.Done():
		}
	}()
	limit, err := driver.AwaitWait(ctx, time.Minute)
	if err != nil {
		conn.Close()
		f.Wait()
		t.Fatalf("running check has no limit: %v", err)
	}
	if limit != 2*time.Minute {
		t.Errorf("project asked for two minutes, got %v", limit)
	}
	if err = driver.Advance(limit); err != nil {
		t.Fatal(err)
	}
	f.Wait()
	if n, readErr := conn.Read(make([]byte, 1)); n != 0 || readErr == nil {
		t.Error("command outlived its limit")
	}
	f.settle(t)
	f.wantRuns(t, 1)
	f.wantRecovery(t, false)
	o := f.captureOutcome(t)
	if o.ExitCode == nil || *o.ExitCode == 0 || !strings.HasPrefix(o.Evidence.Text, "partial\n") ||
		!strings.Contains(o.Evidence.Limitations, limit.String()) {
		t.Errorf("recorded %v", o)
	}
	if notices := f.state(t).Notices; len(notices) != 0 {
		t.Errorf("notices %v", notices)
	}
}

func TestLegacySetupCannotRun(t *testing.T) {
	f := newCheckFixture(t, "true")
	repo := f.state(t).agreement().Repository
	if err := exec.CommandContext(t.Context(), "git", "-C", repo, "config", "--local", "orrery.checkSetup", "exit 17").
		Run(); err != nil {
		t.Fatal(err)
	}
	f.startCapture(t)
	f.settle(t)
	f.wantRuns(t, 1)
	if f.captureOutcome(t).GetExitCode() != 0 {
		t.Fatal("ran implicit setup")
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == WorkerFlag {
		if Worker() != nil {
			os.Exit(1)
		}
		return
	}
	for name, value := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "Example", "GIT_AUTHOR_EMAIL": "author@example.test",
		"GIT_COMMITTER_NAME": "Example", "GIT_COMMITTER_EMAIL": "author@example.test",
		// Every capture runs this binary again as its worker, and the race detector's one-second sleep at exit would be most
		// of the package's time.
		"GORACE": strings.TrimSpace(os.Getenv("GORACE") + " atexit_sleep_ms=0"),
	} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}
