package rollout_test

import (
	"os"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/delivery/rollout"
)

// TestExposures: what a shared pin offers stays at risk while the pin may name this version, whether the write was
// confirmed or its result is unknown, and ends where the version arrived or once the pin was verifiably restored.
func TestExposures(t *testing.T) {
	b := newBench(t)
	pin, canary, fleet := b.command(t, "pin"), b.command(t, "canary"), b.command(t, "fleet")
	exposes := []rollout.Exposure{
		{
			Resource: "canary",
			How:      "a switch",
		},
		{Resource: "fleet", How: "a switch"},
		{Resource: "laptop", How: "a switch"},
	}
	pin.Exposes = exposes
	at := func(state rollout.State) []string {
		exposed := state.Exposures()["pin"]
		out := make([]string, 0, len(exposed))
		for _, e := range exposed {
			out = append(out, e.Resource)
		}
		return out
	}
	want := func(state rollout.State, resources ...string) {
		t.Helper()
		if got := at(state); !slices.Equal(got, resources) {
			t.Fatalf("exposed %v, want %v", got, resources)
		}
	}
	// A write whose result is unknown may have happened.
	state, err := b.engine().Start(t.Context(), plan(pin, canary, fleet), nil)
	if err != nil {
		t.Fatal(err)
	}
	state.Effects = slices.Clone(state.Effects)
	state.Effects[0].Attempts = []rollout.Attempt{{Outcome: rollout.Unknown}}
	want(state, "canary", "fleet", "laptop")
	if got := state.Untouched(); !slices.Equal(got, []string{"canary", "fleet"}) {
		t.Fatalf("untouched %v", got)
	}
	state.Effects[0].Attempts[0].Outcome = rollout.NotApplied
	want(state)

	broken := b.path("broken")
	write(t, broken, "", 0o600)
	b = newBench(t)
	pin, canary, fleet = b.command(t, "pin"), b.command(t, "canary"), b.command(t, "fleet")
	pin.Exposes = exposes
	canary.Verify.Checks = []rollout.Check{{Name: "smoke", Argv: []string{"/bin/sh", "-c", `[ ! -e "$0" ]`, broken}}}
	b.allow(t, policy{Approvals: []string{"publish", "rollback"}, LocalCheck: "passed"})
	want(b.start(t, plan(pin, canary, fleet)))
	state = b.advance(t)
	wantStop(t, state, "canary", rollout.Failed, "smoke")
	want(state, "fleet", "laptop")
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	b.rollback(t, "canary-back", "canary")
	want(b.advance(t), "canary", "fleet", "laptop")
	b.rollback(t, "pin-back", "pin")
	want(b.advance(t))
}
