package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/planner"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic names and values only. The turns rig is one controller host, which runs one epic on its own repository, so
// the host work of a turn reaches the controller's node (controllerNodeFleet) through the Hosts the components are given.
const (
	passTurnsHost  = "synthetic-turns-host"
	passTurnsAgent = "synthetic-planner-agent"
	passTurnsEpic  = "orrery-9a8b7c6/pass-turns"
)

// passTurnsStore is the planner store the park subtest gives the pass. A park turn's own work makes no host call: it
// claims the turn and frees it through the store. So FreeTurn makes the host call that the park turn's work needs, a
// Stat of the repository through the Hosts the pass's components are given, on the turn's context, before the turn is
// freed as the store frees it.
type passTurnsStore struct {
	planner.Store
	hosts hostexec.Hosts
	repo  string
}

// FreeTurn stats the repository on ctx through the controller's host, then frees the turn with the store.
func (s passTurnsStore) FreeTurn(
	ctx context.Context, epic string, turn int64, free store.TurnFree, at time.Time,
) error {
	host, err := s.hosts.Host(passTurnsHost)
	if err != nil {
		return fmt.Errorf("resolve host %s: %w", passTurnsHost, err)
	}
	if _, err := host.Stat(ctx, s.repo); err != nil {
		return fmt.Errorf("stat %s on %s: %w", s.repo, passTurnsHost, err)
	}
	return s.Store.FreeTurn(ctx, epic, turn, free, at)
}

// passTurnsRig is orreryd as orreryd runs it over one controller host, with the one epic a pass gives a turn. Its waits
// are those of a passRig over that epic.
type passTurnsRig struct {
	*passRig
}

// startPassTurnsRig stores the epic on the controller host and starts the controller. role, when set, names the planner
// agent in the role file, so the pass claims a planner turn for the epic. Without it the pass parks the epic, and park
// wraps the planner's store (passTurnsStore), so the park turn makes its host call.
func startPassTurnsRig(t *testing.T, role, park bool) *passTurnsRig {
	t.Helper()
	state, config := t.TempDir(), t.TempDir()
	env := map[string]string{"XDG_STATE_HOME": state, "XDG_CONFIG_HOME": config}
	getenv := func(key string) string { return env[key] }
	writeRoutingFile(t, filepath.Join(config, "orrery", "hosts.toml"), fmt.Sprintf("name = %q\n", passTurnsHost))
	if role {
		roles := fmt.Sprintf("planner = %q\n", passTurnsAgent)
		writeRoutingFile(t, filepath.Join(config, "orrery", "roles.toml"), roles)
	}
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	st := openPaneStore(t, path)
	repo, base := buildWiringRepo(t)
	createPassEpic(t, st, passTurnsEpic, passTurnsHost, repo, base, time.Unix(passWiringStamp, 0))
	rig := &passTurnsRig{&passRig{
		st: st, logs: &logBuffer{}, recorder: &passCallRecorder{}, controllers: []string{passTurnsEpic},
	}}
	opts := options{
		socket:   filepath.Join(t.TempDir(), "orreryd.sock"),
		hostWrap: rig.recorder.wrap,
	}
	rig.wake = passWake(t, st, &opts)
	if park {
		opts.plannerWrap = func(inner planner.Store, hosts hostexec.Hosts) planner.Store {
			return passTurnsStore{Store: inner, hosts: hosts, repo: repo}
		}
	}
	opts.fleet = controllerNodeFleet(t, st, passTurnsHost, opts, getenv)
	logger := slog.New(slog.NewTextHandler(rig.logs, nil))
	host, err := startSessions(t.Context(), opts, passTurnsHost, st, &recordingRouter{}, logger, getenv)
	if err != nil {
		t.Fatalf("startSessions: %v", err)
	}
	t.Cleanup(func() {
		if err := host.stop(); err != nil {
			t.Errorf("stop sessions: %v", err)
		}
	})
	return rig
}

// epic reads the epic under test as the store holds it.
func (rig *passTurnsRig) epic(t *testing.T) store.EpicRow {
	t.Helper()
	row, err := rig.st.Epic(t.Context(), passTurnsEpic)
	if err != nil {
		t.Fatalf("read epic %s: %v", passTurnsEpic, err)
	}
	return row
}

// turnSettled reports whether the epic has a turn and none of its turns is running.
func (rig *passTurnsRig) turnSettled(t *testing.T) bool {
	t.Helper()
	turns := rig.epic(t).Turns
	if len(turns) == 0 {
		return false
	}
	for _, turn := range turns {
		if turn.State == "running" {
			return false
		}
	}
	return true
}

// passTurnsCalls returns the log lines of the host calls the pass made, which guardPassHosts logs.
func (rig *passTurnsRig) passTurnsCalls() []string {
	var calls []string
	for _, line := range strings.Split(rig.logs.String(), "\n") {
		if strings.Contains(line, passWiringGuardLine) {
			calls = append(calls, line)
		}
	}
	return calls
}

// assertNoTurnCall fails the test for each host call the turn made on the pass, as the guard logged it and as the
// recorder saw it.
func (rig *passTurnsRig) assertNoTurnCall(t *testing.T, turn string) {
	t.Helper()
	if calls := rig.passTurnsCalls(); len(calls) != 0 {
		t.Errorf("the %s made host calls on the pass, the guard logged %q", turn, calls)
	}
	if calls := rig.recorder.seen(); len(calls) != 0 {
		t.Errorf("the %s made host calls on the pass, the recorder saw %q", turn, calls)
	}
}

// TestPassNoHostCallPlannerAndParkTurns checks that the planner turn and the park turn a pass starts make no host call
// on the pass. Each subtest gives its epic a turn from the pass, waits until the turn settles, and checks that orreryd
// logged no guard line and the recorder saw no call on the pass.
func TestPassNoHostCallPlannerAndParkTurns(t *testing.T) {
	t.Parallel()
	t.Run("planner_turn", func(t *testing.T) {
		t.Parallel()
		rig := startPassTurnsRig(t, true, false)
		awaitPassWiring(t, rig.passRig, "the planner turn to settle", func() bool { return rig.turnSettled(t) })
		rig.assertNoTurnCall(t, "planner turn")
	})

	t.Run("park_turn", func(t *testing.T) {
		t.Parallel()
		rig := startPassTurnsRig(t, false, true)
		awaitPassWiring(t, rig.passRig, "the park turn to settle", func() bool { return rig.turnSettled(t) })
		if row := rig.epic(t); row.Parked == "" {
			t.Fatalf("the pass did not park epic %s, so it gave no park turn", passTurnsEpic)
		}
		rig.assertNoTurnCall(t, "park turn")
	})
}
