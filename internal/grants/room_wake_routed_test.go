package grants

import (
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hosts"
)

// routedRoomMachine is the fixed host the routed room-unused test's requests may also run on.
const routedRoomMachine = "gnomon"

// drainWakes returns the wakes on wakes once the broker is quiet and every wake it dispatched so far has been sent.
func drainWakes(b *Broker, ends <-chan struct{}, wakes <-chan WardenWake) []WardenWake {
	awaitQuiet(b, ends)
	b.commands.Wait()
	var got []WardenWake
	for {
		select {
		case w := <-wakes:
			got = append(got, w)
		default:
			return got
		}
	}
}

// roomUnusedLines returns the Why lines of the room-unused facts among wakes.
func roomUnusedLines(wakes []WardenWake) []string {
	var lines []string
	for _, w := range wakes {
		for i, reason := range w.Reasons {
			if reason == WakeRoomUnused {
				lines = append(lines, w.Why[i])
			}
		}
	}
	return lines
}

// TestRoomUnusedReadsTheMachineTheWaitIsJudgedOn checks that the room-unused fact of a request with routes reads the
// machine its wait reason was judged on, and no other place it may run. testHost has 32 CPUs, 26 of them busy, and
// gnomon, a fixed host its route reaches, has 16 CPUs and none busy. A holder of 12 cores is placed on gnomon, where it
// is counted at its size while gnomon's reading shows it using none. A request of 8 cores then fits neither machine by
// the count: testHost has 6 cores free and gnomon 4, so it waits for cores on testHost, the candidate with the most free
// cores, and its board says so. Gnomon's reading shows 16 cores free, which would hold the request, but the wait is not
// gnomon's, and an admit would place the request on testHost, whose reading has no room for it: the warden is not woken
// for room unused. Then testHost gets busier, so gnomon has the most free cores and the request waits for cores there:
// the wait is now gnomon's, its reading holds the request, and the warden is woken once for room unused on gnomon, and
// the board names gnomon as the machine of the reason.
func TestRoomUnusedReadsTheMachineTheWaitIsJudgedOn(t *testing.T) {
	s := openStore(t)
	states := newAdmitHosts()
	states.set(testHost, placeState(32, 26))
	states.set(routedRoomMachine, placeState(16, 0))
	sizes := newFitSizes()
	sizes.set("holder", placeCores(12))
	sizes.set("wide", placeCores(8))
	timers := &retryTimers{}
	wakes := make(chan WardenWake, 64)
	b := NewBroker(Config{
		Host: testHost, Hosts: map[string]HostProcesses{routedRoomMachine: nil}, Store: s, Environ: commandEnv(),
		Now: fixedNow, Logger: slog.New(slog.DiscardHandler), AfterFunc: timers.arm, Sample: states.sample,
		Expect: sizes.expect, Wake: func(w WardenWake) { wakes <- w },
	})
	t.Cleanup(b.Close)
	if err := b.Restore(t.Context()); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	ends := endSignals(b)
	b.SetClasses([]hosts.Class{placeFixedClass(routedRoomMachine)}, "")
	def := awakePool(t, "fleet", 4, "m1", "m2")
	route := Route{Runner: "ssh", Classes: []string{"fixed"}}

	holder, _ := grantOf(t, b, placeRun(def, testHost, "holder", "holder", route))
	if holder.Placed.Machine != routedRoomMachine {
		t.Fatalf("holder placed on %+v, want %s", holder.Placed, routedRoomMachine)
	}
	drainWakes(b, ends, wakes)

	start(t.Context(), b, placeRun(def, testHost, "wide", "wide", route)).next(t)
	if lines := roomUnusedLines(drainWakes(b, ends, wakes)); len(lines) != 0 {
		t.Fatalf("room-unused wakes = %q, want none: the request waits on %s, whose reading has no room for it",
			lines, testHost)
	}
	wait := soleBoardWait(t, b)
	if wait.Reason != WaitCores || wait.ReasonOn != testHost {
		t.Fatalf("request waits for %q on %q, want cores on %s", wait.Reason, wait.ReasonOn, testHost)
	}

	states.update(func(state *HostState) { state.BusyCPUs = 30 })
	timers.fireAfter(t, sampleInterval)
	lines := roomUnusedLines(drainWakes(b, ends, wakes))
	want := "and the reading of " + routedRoomMachine + " shows cores 16,"
	named := "request " + wait.Request + " ("
	if len(lines) != 1 || !strings.Contains(lines[0], want) || !strings.Contains(lines[0], named) {
		t.Fatalf("room-unused wakes = %q, want one naming request %s and holding %q", lines, wait.Request, want)
	}
	wait = soleBoardWait(t, b)
	if wait.Reason != WaitCores || wait.ReasonOn != routedRoomMachine {
		t.Fatalf("request waits for %q on %q, want cores on %s", wait.Reason, wait.ReasonOn, routedRoomMachine)
	}
	if !slices.ContainsFunc(b.FleetBoard().First, func(first BoardWait) bool {
		return first.Request == wait.Request && first.ReasonOn == routedRoomMachine
	}) {
		t.Fatalf("fleet board's waits = %+v, want request %s with its reason on %s", b.FleetBoard().First, wait.Request,
			routedRoomMachine)
	}
}

// soleBoardWait returns the one request waiting on testHost's board, failing the test when another number waits.
func soleBoardWait(t *testing.T, b *Broker) BoardWait {
	t.Helper()
	waiting := b.Board(testHost).Waiting
	if len(waiting) != 1 {
		t.Fatalf("board's waits = %+v, want exactly one", waiting)
	}
	return waiting[0]
}
