package rollout_test

import (
	"context"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/publication"
	"github.com/joshsymonds/orrery/internal/delivery/rollout"
)

// betweenStages is the controller's Hooks, with one change made once, after the first stage is recorded as healthy and
// before the next stage writes. It is how the tests let time pass and the earlier destination change between two stages
// of one pass.
type betweenStages struct {
	*bench
	change func()
	done   bool
}

func (h *betweenStages) Save(ctx context.Context, state rollout.State) error {
	if err := h.bench.Save(ctx, state); err != nil {
		return err
	}
	if !h.done && publishedHealthy(state, "canary") && publishedUnwritten(state, "fleet") {
		h.done = true
		h.change()
	}
	return nil
}

func publishedHealthy(state rollout.State, destination string) bool {
	for i := range state.Effects {
		e := &state.Effects[i]
		if e.Action == rollout.Publish && e.Destination == destination && e.Receipt != nil &&
			len(e.Verifications) > 0 && e.Verifications[len(e.Verifications)-1].Outcome == rollout.Healthy {
			return true
		}
	}
	return false
}

func publishedUnwritten(state rollout.State, destination string) bool {
	for i := range state.Effects {
		e := &state.Effects[i]
		if e.Action == rollout.Publish && e.Destination == destination {
			return e.Receipt == nil
		}
	}
	return false
}

// TestStageRereadsEarlierHealthBeforeWriting: a later stage writes only after the earlier stage is verified again, when
// time has passed since it was last verified. A contradiction stops at the earlier destination; an unknown result holds
// the write back. Without time passing, nothing is looked at twice.
func TestStageRereadsEarlierHealthBeforeWriting(t *testing.T) {
	for name, tc := range map[string]struct {
		flag     string
		advance  time.Duration
		stop     rollout.Outcome
		rechecks int
	}{
		"contradiction stops at the earlier destination": {flag: "broken", advance: time.Minute, stop: rollout.Failed, rechecks: 2},
		"unknown holds the write back":                   {flag: "", advance: time.Minute, stop: rollout.Unknown, rechecks: 2},
		"still healthy writes the later stage":           {flag: "accepted", advance: time.Minute, rechecks: 2},
		"no time passed means no second look":            {flag: "broken", rechecks: 1},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			canary, fleet := b.command(t, "canary"), b.command(t, "fleet")
			flag := b.path("canary-flag")
			write(t, flag, "accepted", 0o600)
			canary.Verify.Checks = []rollout.Check{{
				Name: "flag", Argv: []string{"/bin/sh", "-c", `cat "$0"`, flag}, Expect: "accepted",
			}}
			held := b.start(t, plan(canary, fleet))
			hooks := &betweenStages{bench: b, change: func() {
				write(t, flag, tc.flag, 0o600)
				if tc.advance > 0 {
					b.advanceClock(t, tc.advance)
				}
			}}
			engine := rollout.Engine{Store: publication.Store{Dir: b.path("store")}, Clock: b.clock, Hooks: hooks}
			state, err := engine.Advance(t.Context(), held)
			if err != nil {
				t.Fatalf("Advance: %v", err)
			}
			if !hooks.done {
				t.Fatal("the canary was never recorded healthy before the fleet was written")
			}
			if got := len(state.Effects[0].Verifications); got != tc.rechecks {
				t.Fatalf(
					"canary was verified %d times, want %d: %s",
					got,
					tc.rechecks,
					show(state.Effects[0].Verifications),
				)
			}
			if tc.stop == "" {
				wantHolds(t, fleet.Path, accepted)
				return
			}
			wantStop(t, state, "canary", tc.stop, "")
			wantHolds(t, fleet.Path, earlier)
		})
	}
}
