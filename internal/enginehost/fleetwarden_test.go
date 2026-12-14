package enginehost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/hosts"
	"github.com/joshsymonds/orrery/internal/roles"
	"github.com/joshsymonds/orrery/internal/store"
)

// The fleet warden tests' controller, the warden's home there, the state directory a launch's holder is kept in, and the
// launcher their class runs on. They are invented.
const (
	fleetTestController = "fleet-test-controller"
	fleetTestHome       = "/state/orrery/warden"
	fleetTestLaunchDir  = "/state/orrery/fleet-launches"
	fleetTestLauncher   = "fleet-test-launcher"
)

// fleetTestClass returns the launched class of the fleet warden tests: gates, with most 2, launched by launch-gate with
// --fleet, retired by retire-gate with --now, and listed by list-gates. Its launches are limited to 900 seconds.
func fleetTestClass() hosts.Class {
	return hosts.Class{
		Name:     "gates",
		Address:  "{name}.example.ts.net:7443",
		Reach:    []string{fleetTestLauncher},
		Launcher: fleetTestLauncher,
		Launch:   []string{"launch-gate", "--fleet"},
		Retire:   []string{"retire-gate", "--now"},
		List:     []string{"list-gates"},
		Limit:    900 * time.Second,
		Most:     2,
	}
}

// fleetLauncher is the launcher host of the fleet warden tests. Its list prints listing, a retire argv fails with the
// error the test sets, and a launch fails to start with the error the test sets. Each launch that starts runs a holder
// until the test ends it (see end). Every call is recorded, in order, as an event: "list", "launch <session>",
// "command <argv>", "reattach <dir>" and "clear <dir>". The local host the launcher embeds gives the holders' directories.
type fleetLauncher struct {
	hostexec.Host

	mu        sync.Mutex
	listing   string
	retireErr error
	launchErr error
	list      []string
	events    []string
	launches  []hostexec.Launch
	runs      []*fleetRun
	launched  chan string
}

// fleetRun is one holder of a fleet launcher: the session it runs, its directory, its exit record once it has ended, and
// release, which closes when it ends.
type fleetRun struct {
	session string
	dir     string
	exit    hostexec.Exit
	ended   bool
	release chan struct{}
}

// newFleetLauncher returns a launcher whose class list prints listing.
func newFleetLauncher(class hosts.Class, listing string) *fleetLauncher {
	return &fleetLauncher{
		Host: hostexec.NewLocal(), list: class.List, listing: listing, launched: make(chan string, 16),
	}
}

// Command answers the class's list with the listing, or fails it. Any other argv is recorded, and fails with the retire
// error the test set.
func (l *fleetLauncher) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if slices.Equal(call.Argv, l.list) {
		l.events = append(l.events, "list")
		return []byte(l.listing), nil
	}
	l.events = append(l.events, "command "+strings.Join(call.Argv, " "))
	return nil, l.retireErr
}

// Launch records the launch and starts a holder for it, which ends when the test ends it. A launch the test makes fail
// starts no holder.
func (l *fleetLauncher) Launch(_ context.Context, cfg hostexec.Launch) (hostexec.Held, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, "launch "+cfg.Session)
	l.launches = append(l.launches, cfg)
	if l.launchErr != nil {
		return nil, l.launchErr
	}
	dir, err := l.Host.SessionDir(filepath.Join(cfg.StateDir, "holders"), cfg.Session)
	if err != nil {
		return nil, err
	}
	run := &fleetRun{session: cfg.Session, dir: dir, release: make(chan struct{})}
	l.runs = append(l.runs, run)
	l.launched <- cfg.Session
	return &fleetHeld{run: run}, nil
}

// Reattach takes over the holder of dir when one runs there, and fails with an error matching hostexec.ErrGone when none
// does.
func (l *fleetLauncher) Reattach(_ context.Context, dir, _ string) (hostexec.Held, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, "reattach "+dir)
	if run := l.runAtLocked(dir); run != nil {
		return &fleetHeld{run: run}, nil
	}
	return nil, fmt.Errorf("reattach %s: %w", dir, hostexec.ErrGone)
}

// ExitRecord returns the exit record of the holder of dir, once that holder has ended.
func (l *fleetLauncher) ExitRecord(dir string) (hostexec.Exit, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	run := l.runAtLocked(dir)
	if run == nil || !run.ended {
		return hostexec.Exit{}, false
	}
	return run.exit, true
}

// Clear records the clearing of dir.
func (l *fleetLauncher) Clear(_ context.Context, dir string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, "clear "+dir)
	return nil
}

// runAtLocked returns the holder of dir, or nil. The caller holds l.mu.
func (l *fleetLauncher) runAtLocked(dir string) *fleetRun {
	for _, run := range l.runs {
		if run.dir == dir {
			return run
		}
	}
	return nil
}

// end ends the holder of session with exit as its record, so its launch ends.
func (l *fleetLauncher) end(t *testing.T, session string, exit hostexec.Exit) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, run := range l.runs {
		if run.session == session {
			run.exit, run.ended = exit, true
			close(run.release)
			return
		}
	}
	t.Fatalf("no holder of session %s to end", session)
}

// adopt makes a holder of session that has already ended with exit, as a previous orreryd's launch left it.
func (l *fleetLauncher) adopt(t *testing.T, session string, exit hostexec.Exit) {
	t.Helper()
	dir, err := l.Host.SessionDir(filepath.Join(fleetTestLaunchDir, "holders"), session)
	if err != nil {
		t.Fatalf("SessionDir: %v", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	release := make(chan struct{})
	close(release)
	l.runs = append(l.runs, &fleetRun{session: session, dir: dir, exit: exit, ended: true, release: release})
}

// failRetire makes every retire argv fail with err.
func (l *fleetLauncher) failRetire(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.retireErr = err
}

// failLaunch makes every launch fail to start with err.
func (l *fleetLauncher) failLaunch(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.launchErr = err
}

// eventLog returns the events of the launcher so far, in order.
func (l *fleetLauncher) eventLog() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.events)
}

// launchCfgs returns the launches the launcher was asked for, in order.
func (l *fleetLauncher) launchCfgs() []hostexec.Launch {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.launches)
}

// fleetHeld is a holder's child as the launcher hands it over: it has ended once the run's release closes.
type fleetHeld struct {
	run *fleetRun
}

// Compile-time check that fleetHeld is a hostexec.Held.
var _ hostexec.Held = (*fleetHeld)(nil)

// Wait returns once the run ends.
func (h *fleetHeld) Wait() error {
	<-h.run.release
	return nil
}

// Detach changes nothing: the run keeps running under its holder.
func (h *fleetHeld) Detach() error {
	return nil
}

// Exit returns the run's exit record once it has ended.
func (h *fleetHeld) Exit() (hostexec.Exit, bool) {
	select {
	case <-h.run.release:
		return h.run.exit, true
	default:
		return hostexec.Exit{}, false
	}
}

// fleetTimers are the looks of the fleet warden under test. Each wait's After is recorded with its delay, and returns the
// channel the test fires it on, so no look waits on a clock.
type fleetTimers struct {
	delays chan time.Duration
	fires  chan chan time.Time
}

// after records d and returns the channel the test fires.
func (t *fleetTimers) after(d time.Duration) <-chan time.Time {
	fire := make(chan time.Time, 1)
	t.delays <- d
	t.fires <- fire
	return fire
}

// fleetWardenTest is a fleet warden over a store, a broker that has the class gates, the launcher the class runs on, and
// the steps and owner the warden is given. The broker's wakes go to the warden.
type fleetWardenTest struct {
	t        *testing.T
	warden   *FleetWarden
	broker   *grants.Broker
	store    *store.Store
	steps    *wardenFakeSteps
	launcher *fleetLauncher
	hosts    hostexec.Hosts
	owner    *wardenFakeOwner
	timers   *fleetTimers
	class    hosts.Class
}

// newFleetWardenTest returns a fleet warden test whose store holds stored, and whose launcher's list prints listing.
func newFleetWardenTest(t *testing.T, listing string, stored ...store.FleetHost) *fleetWardenTest {
	t.Helper()
	class := fleetTestClass()
	st := epicTestStore(t)
	for _, host := range stored {
		if err := st.PutFleetHost(t.Context(), host); err != nil {
			t.Fatalf("PutFleetHost %s: %v", host.Name, err)
		}
	}
	broker := grants.NewBroker(grants.Config{
		Host: fleetTestController, Store: st, Logger: slog.New(slog.DiscardHandler),
	})
	t.Cleanup(broker.Close)
	broker.SetClasses([]hosts.Class{class}, "")
	launcher := newFleetLauncher(class, listing)
	launchers := hostexec.Map{fleetTestLauncher: launcher}
	f := &fleetWardenTest{
		t: t, broker: broker, store: st, steps: newWardenFakeSteps(), launcher: launcher, hosts: launchers,
		owner:  &wardenFakeOwner{at: wardenTestTime()},
		timers: &fleetTimers{delays: make(chan time.Duration, 16), fires: make(chan chan time.Time, 16)},
		class:  class,
	}
	f.warden = NewFleetWarden(FleetWardenConfig{
		Broker: broker, Steps: f.steps, Store: st, Hosts: launchers,
		Loss:  &MachineLoss{Lister: LauncherLister{Hosts: launchers}, Store: st, Broker: broker},
		Owner: f.owner, Home: func(context.Context) (string, error) { return fleetTestHome, nil },
		Controller: fleetTestController, LaunchDir: fleetTestLaunchDir, Getenv: wardenTestGetenv(t),
		Now: wardenTestTime, After: f.timers.after, Logger: slog.New(slog.DiscardHandler),
	})
	t.Cleanup(f.warden.Close)
	broker.OnFleetWake(func(wake grants.FleetWake) { f.warden.Wake(t.Context(), wake) })
	return f
}

// wake makes a wake of reasons, as the broker's fleet wake would.
func (f *fleetWardenTest) wake(reasons ...grants.FleetWakeReason) {
	f.warden.Wake(f.t.Context(), grants.FleetWake{Reasons: reasons, Why: "test wake", At: wardenTestTime()})
}

// prompt returns the prompt of the step started i-th, in order.
func (f *fleetWardenTest) prompt(i int) string {
	f.t.Helper()
	starts := f.steps.stepStarts()
	if i >= len(starts) {
		f.t.Fatalf("%d steps started, want step %d", len(starts), i+1)
	}
	return starts[i].Prompt
}

// reconcileNow lists the class and records what the list read, as the broker's list does, so the board lists the
// instances the list names.
func (f *fleetWardenTest) reconcileNow() {
	f.t.Helper()
	reconcile := Reconciler{
		Lister: LauncherLister{Hosts: f.hosts},
		Store:  f.store,
		Broker: f.broker,
		Now:    wardenTestTime,
	}
	if err := reconcile.Reconcile(f.t.Context(), f.class); err != nil {
		f.t.Fatalf("Reconcile: %v", err)
	}
}

// rowOf returns the fleet host the store holds named name, failing the test when it holds none.
func (f *fleetWardenTest) rowOf(name string) store.FleetHost {
	f.t.Helper()
	rows, err := f.store.FleetHosts(f.t.Context())
	if err != nil {
		f.t.Fatalf("FleetHosts: %v", err)
	}
	i := slices.IndexFunc(rows, func(row store.FleetHost) bool { return row.Name == name })
	if i < 0 {
		f.t.Fatalf("store holds no fleet host %s", name)
	}
	return rows[i]
}

// fleetRetireRow is the row of a step that ends done retiring the instance gate-1.
func fleetRetireRow() store.StepRow {
	return wardenDoneRow(`{"choice":"retire","instance":"gate-1","reason":"gate-1 has run nothing","nextLook":600}`)
}

// fleetLaunchRow is the row of a step that ends done launching a machine of the class gates.
func fleetLaunchRow() store.StepRow {
	return wardenDoneRow(`{"choice":"launch","class":"gates","reason":"no room for r1","nextLook":600}`)
}

// TestFleetWardenRunsUnderItsOwnRole checks the fleet, host and planner fallback order.
func TestFleetWardenRunsUnderItsOwnRole(t *testing.T) {
	cases := []struct {
		name  string
		roles []roles.Role
		want  string
	}{
		{
			"its own role",
			[]roles.Role{wardenTestRole("fleet_warden"), wardenTestRole("warden"), wardenTestRole("planner")},
			"fleet_warden",
		},
		{"the host warden", []roles.Role{wardenTestRole("warden"), wardenTestRole("planner")}, "warden"},
		{"the planner", []roles.Role{wardenTestRole("planner")}, "planner"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFleetWardenTest(t, "")
			f.warden.cfg.Getenv = wardenTestRoleGetenv(t, tc.roles...)
			f.wake(grants.FleetWakeNoRoom)
			<-f.steps.starts
			start := f.steps.stepStarts()[0]
			if start.Role != fleetWardenStepRole {
				t.Errorf("fleet warden telemetry role = %q, want %q", start.Role, fleetWardenStepRole)
			}
			if got := start.Agent; got != tc.want {
				t.Errorf("fleet warden step agent = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestFleetWardenStepStartsOnWakeOneAtATime checks that one step runs at a time for the whole fleet: the wakes that
// arrive while a step runs wait, and the next step starts once the running one ends, for all of them, merged into one
// wake of each reason.
func TestFleetWardenStepStartsOnWakeOneAtATime(t *testing.T) {
	f := newFleetWardenTest(t, "")
	f.wake(grants.FleetWakeNoRoom)
	first := <-f.steps.starts
	f.wake(grants.FleetWakeIdle)
	f.wake(grants.FleetWakeLost)
	f.steps.end(first, wardenDoneRow(`{"choice":"wait","reason":"the queue is moving","nextLook":600}`))
	second := <-f.steps.starts
	if second == first {
		t.Fatalf("second step = first step %s", first)
	}
	if got := len(f.steps.stepStarts()); got != 2 {
		t.Fatalf("%d steps started, want 2", got)
	}
	if !strings.Contains(f.prompt(1), "by idle, machine lost.") {
		t.Fatalf("second prompt does not say the merged wakes woke it:\n%s", f.prompt(1))
	}
}

// TestLaunchCarriedOutOnLauncherWithClassArgv checks that a launch lists the class first, then runs the class's launch
// argv on its launcher under a holder with the class's limit, and records the machine as launching until it ends.
func TestLaunchCarriedOutOnLauncherWithClassArgv(t *testing.T) {
	f := newFleetWardenTest(t, "")
	f.steps.queue(fleetLaunchRow())
	f.wake(grants.FleetWakeNoRoom)
	session := <-f.launcher.launched

	cfgs := f.launcher.launchCfgs()
	if len(cfgs) != 1 {
		t.Fatalf("%d launches, want 1", len(cfgs))
	}
	got := cfgs[0]
	if got.Path != "launch-gate" || !slices.Equal(got.Args, []string{"--fleet"}) || got.Limit != f.class.Limit ||
		got.StateDir != fleetTestLaunchDir || got.Session != session {
		t.Fatalf(
			"launch = %+v, want launch-gate --fleet under %s with limit %s",
			got,
			fleetTestLaunchDir,
			f.class.Limit,
		)
	}
	want := []string{"list", "launch " + session}
	if events := f.launcher.eventLog(); !slices.Equal(events, want) {
		t.Fatalf("launcher events = %v, want %v: the list first, then the launch", events, want)
	}
	if row := f.rowOf(session); row.State != store.FleetHostLaunching || row.Class != "gates" {
		t.Fatalf("placeholder = %+v, want a launching gates machine", row)
	}
	if board := f.broker.FleetBoard(); len(board.Classes) != 1 || board.Classes[0].Launching != 1 {
		t.Fatalf("board classes = %+v, want one launching machine of gates", board.Classes)
	}
}

// TestLaunchThatFailsToStartWakesWithItsError checks that a launch the launcher cannot start is recorded as launching and
// then gone, and wakes the Warden with the launch's end and the error that stopped it.
func TestLaunchThatFailsToStartWakesWithItsError(t *testing.T) {
	f := newFleetWardenTest(t, "")
	f.launcher.failLaunch(errors.New("launcher has no room for gates"))
	f.steps.queue(fleetLaunchRow())
	f.wake(grants.FleetWakeNoRoom)
	<-f.steps.starts
	<-f.steps.starts
	for _, want := range []string{"launch of class gates ended, ok false", "launcher has no room for gates"} {
		if !strings.Contains(f.prompt(1), want) {
			t.Errorf("woken prompt lacks %q:\n%s", want, f.prompt(1))
		}
	}
	if launches := f.launcher.launchCfgs(); len(launches) != 1 {
		t.Fatalf("%d launches, want 1", len(launches))
	}
	session := f.launcher.launchCfgs()[0].Session
	if row := f.rowOf(session); row.State != store.FleetHostGone {
		t.Errorf("launch that did not start is %s, want gone", row.State)
	}
}

// TestLaunchEndedUnlistedMachineIsNotOk checks that a launch that exits 0 is not ok when the list does not name the machine
// its last stdout line names: the machine the list names is recorded, and the Warden is told the launch did not give one.
func TestLaunchEndedUnlistedMachineIsNotOk(t *testing.T) {
	f := newFleetWardenTest(t, "gate-1\n")
	f.steps.queue(fleetLaunchRow())
	f.wake(grants.FleetWakeNoRoom)
	<-f.steps.starts
	session := <-f.launcher.launched
	f.launcher.end(t, session, hostexec.Exit{
		Reason: hostexec.ReasonExited, Code: 0, Stdout: "gate-9\n",
	})
	<-f.steps.starts
	if !strings.Contains(f.prompt(1), "launch of class gates ended, ok false") {
		t.Errorf("woken prompt does not say the launch was not ok:\n%s", f.prompt(1))
	}
	if row := f.rowOf("gate-1"); row.State != store.FleetHostLive {
		t.Errorf("machine the list names is %s, want live", row.State)
	}
}

// TestFleetWardenFailedLaunchWakesWithLastLines checks that a launch that exits non-zero wakes the Warden with the
// launch's end and the last lines its launcher printed, redacted of nothing they do not hold.
func TestFleetWardenFailedLaunchWakesWithLastLines(t *testing.T) {
	f := newFleetWardenTest(t, "")
	f.steps.queue(fleetLaunchRow())
	f.wake(grants.FleetWakeNoRoom)
	<-f.steps.starts
	session := <-f.launcher.launched
	f.launcher.end(t, session, hostexec.Exit{
		Reason: hostexec.ReasonExited, Code: 1, Stdout: "booting gate\nquota exceeded for gates\n",
	})
	<-f.steps.starts
	for _, want := range []string{"launch of class gates ended, ok false", "quota exceeded for gates"} {
		if !strings.Contains(f.prompt(1), want) {
			t.Errorf("woken prompt lacks %q:\n%s", want, f.prompt(1))
		}
	}
	if row := f.rowOf(session); row.State != store.FleetHostGone {
		t.Errorf("failed launch's placeholder is %s, want gone", row.State)
	}
}

// TestLaunchPastMostRefusedNamesClassInstancesAndMost checks that a launch whose class already has its most machines,
// counting a launch in flight and an instance only the list knew, is refused, and that the Warden's next prompt names the
// class, its instances and its most.
func TestLaunchPastMostRefusedNamesClassInstancesAndMost(t *testing.T) {
	inFlight := store.FleetHost{
		Name: "gates-launch-in-flight", Class: "gates", State: store.FleetHostLaunching, Listed: wardenTestTime(),
	}
	f := newFleetWardenTest(t, "gate-1\n", inFlight)
	f.wake(grants.FleetWakeNoRoom)
	first := <-f.steps.starts
	f.wake(grants.FleetWakeIdle)
	f.steps.end(first, fleetLaunchRow())
	<-f.steps.starts

	prompt := f.prompt(1)
	for _, want := range []string{
		"The engine refused it: launch refused: class gates has 2 machines up or launching, and its most is 2.",
		"Class gates has 2 instances (gate-1, gates-launch-in-flight): 1 live, 1 launching; its most is 2.",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("next prompt lacks %q:\n%s", want, prompt)
		}
	}
	if launches := f.launcher.launchCfgs(); len(launches) != 0 {
		t.Errorf("%d launches on a class at its most, want none", len(launches))
	}
}

// TestRetireCarriedOutOnLauncherThenGonePath checks that a retire runs the class's retire argv on the launcher with the
// instance's name last, and then sends the instance through the lost-machine path, so the store marks it gone and the
// board no longer lists it.
func TestRetireCarriedOutOnLauncherThenGonePath(t *testing.T) {
	f := newFleetWardenTest(t, "gate-1\n")
	f.reconcileNow()
	f.wake(grants.FleetWakeIdle)
	first := <-f.steps.starts
	f.wake(grants.FleetWakeLost)
	f.steps.end(first, fleetRetireRow())
	<-f.steps.starts

	want := "command retire-gate --now gate-1"
	if events := f.launcher.eventLog(); !slices.Contains(events, want) {
		t.Errorf("launcher events = %v, want %q", events, want)
	}
	if row := f.rowOf("gate-1"); row.State != store.FleetHostGone {
		t.Errorf("retired instance is %s, want gone", row.State)
	}
	for _, machine := range f.broker.FleetBoard().Machines {
		if machine.Name == "gate-1" {
			t.Errorf("board still lists retired instance gate-1: %+v", machine)
		}
	}
}

// TestRetireRefusedWhenItsCommandFails checks that a retire whose argv fails is refused: the instance stays as it was,
// and the Warden's next prompt says why.
func TestRetireRefusedWhenItsCommandFails(t *testing.T) {
	f := newFleetWardenTest(t, "gate-1\n")
	f.reconcileNow()
	f.launcher.failRetire(errors.New("retire-gate: exit status 3"))
	f.wake(grants.FleetWakeIdle)
	first := <-f.steps.starts
	f.wake(grants.FleetWakeLost)
	f.steps.end(first, fleetRetireRow())
	<-f.steps.starts

	if !strings.Contains(f.prompt(1), "The engine refused it: retire refused: ") ||
		!strings.Contains(f.prompt(1), "retire-gate: exit status 3") {
		t.Errorf("next prompt does not say the retire was refused:\n%s", f.prompt(1))
	}
	if row := f.rowOf("gate-1"); row.State != store.FleetHostLive {
		t.Errorf("instance whose retire was refused is %s, want live", row.State)
	}
}

// TestFleetWardenWaitLooksAgainAfterNextLook checks that a wait asks for its next look after the delay its return names,
// and that the look wakes the Warden with the next look.
func TestFleetWardenWaitLooksAgainAfterNextLook(t *testing.T) {
	f := newFleetWardenTest(t, "")
	f.steps.queue(wardenDoneRow(`{"choice":"wait","reason":"nothing waits","nextLook":300}`))
	f.wake(grants.FleetWakeNoRoom)
	<-f.steps.starts
	if d := <-f.timers.delays; d != 300*time.Second {
		t.Fatalf("look after %s, want 300s", d)
	}
	fire := <-f.timers.fires
	fire <- wardenTestTime()
	<-f.steps.starts
	if !strings.Contains(f.prompt(1), "by next look.") {
		t.Errorf("look's prompt does not say the next look woke it:\n%s", f.prompt(1))
	}
}

// TestFleetWardenTellRaisesOwnerAlert checks that a tell sends the owner its words under its cause, with the board the
// warden read, as the fleet warden on its controller.
func TestFleetWardenTellRaisesOwnerAlert(t *testing.T) {
	f := newFleetWardenTest(t, "")
	f.steps.queue(wardenDoneRow(
		`{"choice":"tell","cause":"quota","tell":"gates are out of quota","reason":"owner call","nextLook":900}`,
	))
	f.wake(grants.FleetWakeNoRoom)
	<-f.steps.starts
	<-f.timers.delays
	told := f.owner.told()
	if len(told) != 1 {
		t.Fatalf("owner was given %d words, want the one tell", len(told))
	}
	got := told[0]
	if got.warden != "fleet warden on "+fleetTestController || got.cause != "quota" || !got.alerted ||
		wardenToldWords(got.text, fleetBoardHead) != "gates are out of quota" ||
		!strings.Contains(got.text, "Fleet board, read at") {
		t.Fatalf("tell = %+v, want its words with the fleet board, under cause quota, alerting the owner", got)
	}
}

// TestFleetWardenResumeReadoptsLaunch checks that a restart takes up a launch a previous orreryd left running: its holder
// is re-attached, and its end is judged as a launch's end is, so the list names the machine it launched and the Warden is
// woken with the launch's end.
func TestFleetWardenResumeReadoptsLaunch(t *testing.T) {
	placeholder := store.FleetHost{
		Name:   "gates-launch-old",
		Class:  "gates",
		State:  store.FleetHostLaunching,
		Listed: wardenTestTime(),
	}
	f := newFleetWardenTest(t, "gate-7\n", placeholder)
	f.launcher.adopt(t, "gates-launch-old", hostexec.Exit{
		Reason: hostexec.ReasonExited, Code: 0, Stdout: "booting gate\ngate-7\n",
	})
	if err := f.warden.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	<-f.steps.starts
	for _, want := range []string{"launch of class gates ended, ok true", "gate-7"} {
		if !strings.Contains(f.prompt(0), want) {
			t.Errorf("woken prompt lacks %q:\n%s", want, f.prompt(0))
		}
	}
	if row := f.rowOf("gates-launch-old"); row.State != store.FleetHostGone {
		t.Errorf("re-adopted placeholder is %s, want gone", row.State)
	}
	if row := f.rowOf("gate-7"); row.State != store.FleetHostLive {
		t.Errorf("machine the list named is %s, want live", row.State)
	}
	want := "reattach " + filepath.Join(fleetTestLaunchDir, "holders", "gates-launch-old")
	if events := f.launcher.eventLog(); !slices.Contains(events, want) {
		t.Errorf("launcher events = %v, want %q", events, want)
	}
}

// TestFleetWardenResumeEndsLaunchWhoseHolderIsGone checks that a launch a previous orreryd left whose holder is gone
// ends at once, with no exit record, and wakes the Warden with that.
func TestFleetWardenResumeEndsLaunchWhoseHolderIsGone(t *testing.T) {
	placeholder := store.FleetHost{
		Name:   "gates-launch-gone",
		Class:  "gates",
		State:  store.FleetHostLaunching,
		Listed: wardenTestTime(),
	}
	f := newFleetWardenTest(t, "", placeholder)
	if err := f.warden.Resume(t.Context()); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	<-f.steps.starts
	for _, want := range []string{"launch of class gates ended, ok false", "left no exit record"} {
		if !strings.Contains(f.prompt(0), want) {
			t.Errorf("woken prompt lacks %q:\n%s", want, f.prompt(0))
		}
	}
}

func TestFleetR9_NoLegacyOperationDowngrade(t *testing.T) {
	f := newFleetWardenTest(t, "")
	class := f.class
	class.Launch = []string{"adapter", "launch", class.Name}
	class.Retire = []string{"adapter", "retire"}
	class.List = []string{"adapter", "list", class.Name}
	f.broker.SetClasses([]hosts.Class{class}, "")
	f.broker.SetInstances(class.Name, []grants.FleetInstance{{Name: "gate-1", State: string(store.FleetHostLive)}}, "")
	launch := f.warden.launch(t.Context(), class.Name)
	retire := f.warden.retire(t.Context(), "gate-1")
	if !strings.Contains(launch, "private capacity ruling") || !strings.Contains(retire, "private capacity ruling") ||
		len(f.launcher.eventLog()) != 0 {
		t.Fatalf("legacy dispatch reached protected adapter: %q %q %v", launch, retire, f.launcher.eventLog())
	}
}
