package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/enginehost"
	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// Synthetic values for the fleet warden wiring test. The controller, the role, the home and the words are invented.
const (
	fleetWiringController = "fleet-wiring-controller"
	fleetWiringRole       = "fleet-wiring-agent"
	fleetWiringHome       = "/state/orrery/fleet-wiring/warden"
	fleetWiringWords      = "gates are out of quota"
	fleetWiringCause      = "quota"
)

// fleetWiringSteps is the Steps the fleet warden starts its steps on in the test. Start gives each step its id, records its
// prompt on starts, and holds a subscription its end is offered to, so the test ends each step with the return it gives.
type fleetWiringSteps struct {
	mu      sync.Mutex
	prompts []string
	starts  chan string
	subs    map[string]*enginehost.StepSubscription
}

// Start records the step's prompt, gives the step its id, and sends the id on starts.
func (s *fleetWiringSteps) Start(_ context.Context, start enginehost.StepStart) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := fmt.Sprintf("fleet-wiring-step-%d", len(s.prompts)+1)
	s.prompts = append(s.prompts, start.Prompt)
	s.subs[id] = enginehost.NewStepSubscription([]string{id})
	s.starts <- id
	return id, nil
}

// Subscribe returns the subscription Start made for the step.
func (s *fleetWiringSteps) Subscribe(_ context.Context, ids []string) (*enginehost.StepSubscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subs[ids[0]]
	if !ok {
		return nil, fmt.Errorf("no step %s", ids[0])
	}
	return sub, nil
}

// end ends the step id with result as its return, a done step.
func (s *fleetWiringSteps) end(id, result string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.subs[id].Offer(store.StepRow{ID: id, End: "done", Result: result})
}

// promptOf returns the prompt of the i-th step started, in order.
func (s *fleetWiringSteps) promptOf(i int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.prompts[i]
}

// fleetWiringWake returns a fleet wake of reasons, the wake the broker makes for them.
func fleetWiringWake(reasons ...grants.FleetWakeReason) grants.FleetWake {
	return grants.FleetWake{
		Reasons: reasons,
		Why:     "fleet wiring test",
		At:      time.Date(2026, time.December, 11, 10, 0, 0, 0, time.UTC),
	}
}

// TestFleetWardenWiringRunsOneStepAtATime checks that the broker's fleet wakes reach the fleet warden once it is built, and
// that one step runs at a time: a wake that arrives while a step runs waits, and the next step starts once the running one
// ends, for every wake that waited, merged into one step.
func TestFleetWardenWiringRunsOneStepAtATime(t *testing.T) {
	env := map[string]string{
		"XDG_STATE_HOME":  t.TempDir(),
		"XDG_CONFIG_HOME": t.TempDir(),
	}
	getenv := func(key string) string { return env[key] }
	path, err := store.Path(getenv)
	if err != nil {
		t.Fatalf("store path: %v", err)
	}
	st := openPaneStore(t, path)
	writeRoutingFile(t, filepath.Join(env["XDG_CONFIG_HOME"], "orrery", "roles.toml"),
		"warden = \""+fleetWiringRole+"\"\n")

	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	logger := slog.New(slog.DiscardHandler)
	h := &sessionHost{broker: grants.NewBroker(grants.Config{Host: fleetWiringController, Store: st, Logger: logger})}
	t.Cleanup(h.broker.Close)

	// A wake that arrives before the warden is built waits for it.
	h.fleetWake.Wake(ctx, fleetWiringWake(grants.FleetWakeNoRoom))
	steps := &fleetWiringSteps{starts: make(chan string, 8), subs: map[string]*enginehost.StepSubscription{}}
	home := func(context.Context) (string, error) { return fleetWiringHome, nil }
	never := func(time.Duration) <-chan time.Time { return make(chan time.Time) }
	owner := wardenOwner{logger: logger}
	h.startFleetWarden(ctx, st, steps, owner, fleetWiringController, env["XDG_STATE_HOME"], home, getenv, never, logger)
	t.Cleanup(h.fleetWarden.Close)

	first := <-steps.starts
	h.fleetWake.Wake(ctx, fleetWiringWake(grants.FleetWakeIdle))
	h.fleetWake.Wake(ctx, fleetWiringWake(grants.FleetWakeLost))
	steps.end(first, `{"choice":"wait","reason":"the queue is moving","nextLook":600}`)
	second := <-steps.starts
	if second == first {
		t.Fatalf("second step = first step %s", first)
	}
	if got := steps.promptOf(1); !strings.Contains(got, "by idle, machine lost.") {
		t.Errorf("second step's prompt does not say the wakes that waited woke it:\n%s", got)
	}
	steps.mu.Lock()
	started := len(steps.prompts)
	steps.mu.Unlock()
	if started != 2 {
		t.Errorf(
			"%d steps started, want 2: one for the wake that came first, and one for the wakes that waited",
			started,
		)
	}
}

// TestFleetWardenWiringTellIsOneNotice checks that a fleet warden's tell reaches the notice router as one notice, keyed by
// the controller the fleet's warden runs on and titled with its cause, holding the warden's words and the board it read.
func TestFleetWardenWiringTellIsOneNotice(t *testing.T) {
	router := &wardenWiringRouter{told: make(chan struct{}, 1)}
	owner := wardenOwner{router: router, logger: slog.New(slog.DiscardHandler)}
	name := enginehost.FleetWardenName(fleetWiringController)
	text := fleetWiringWords + "\nFleet board, read at 2026-12-11T10:00:00Z."
	if !owner.Tell(t.Context(), name, fleetWiringCause, text) {
		t.Errorf("the tell did not alert the owner, with no notice standing")
	}
	<-router.told
	notices := router.snapshot()
	if len(notices) != 1 {
		t.Fatalf("routed %d notices for the one tell, want exactly one", len(notices))
	}
	if want := "fleet warden on " + fleetWiringController; notices[0].Key.Alert != want {
		t.Errorf("notice alert = %q, want %q", notices[0].Key.Alert, want)
	}
	desk, err := notices[0].Desk(t.Context())
	if err != nil {
		t.Fatalf("desk notice: %v", err)
	}
	if want := "fleet warden on " + fleetWiringController + ": " + fleetWiringCause; desk.Title != want {
		t.Errorf("notice title = %q, want %q", desk.Title, want)
	}
	for _, want := range []string{fleetWiringWords, "Fleet board, read at"} {
		if !strings.Contains(desk.Body, want) {
			t.Errorf("notice body %q lacks %q", desk.Body, want)
		}
	}
}
