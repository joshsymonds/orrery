package enginehost

import (
	"slices"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/protocol"
	"github.com/joshsymonds/orrery/internal/store"
)

// The invented billed account and seat of the billed-probe tests. A billed account holds no token, so no probe pins it.
const (
	limitsSkipBilledSubscription = "synthetic-acct-subscription"
	limitsSkipBilledAccount      = "synthetic-acct-billed"
	limitsSkipBilledSeat         = "synthetic-seat"
)

// TestLimitsSkipBilledAccount checks that one pass over a subscription account and a billed account probes the
// subscription account alone, once on Haiku, pinned to its own account, and that the billed account gets no probe.
func TestLimitsSkipBilledAccount(t *testing.T) {
	t.Parallel()
	now := idleProbeStart()
	accounts := idleProbeAccounts{accounts: []store.Account{
		{ID: limitsSkipBilledSubscription, Kind: store.KindSubscription},
		{ID: limitsSkipBilledAccount, Kind: store.KindBilled, Seat: limitsSkipBilledSeat},
	}}
	rec := &idleProbeRecorder{}
	prober := NewLimitProber(idleProbeConfig(t, accounts, idleProbeReadings{}, func() time.Time { return now }, rec))
	prober.Pass(t.Context())

	if len(rec.cmds) != 1 {
		t.Fatalf("pass ran %d probes, want one: the subscription account's", len(rec.cmds))
	}
	cmd := rec.cmds[0]
	if model, ok := idleProbeFlag(cmd.Args, "--model"); !ok || model != protocol.DefaultSummaryModel {
		t.Fatalf("probe model = %q, present %t, want %q", model, ok, protocol.DefaultSummaryModel)
	}
	pins := idleProbeEnvEntries(cmd.Env, idleProbeHeaderEnv)
	if want := []string{idleProbeHeaderText + limitsSkipBilledSubscription}; !slices.Equal(pins, want) {
		t.Fatalf("probe pin entries = %v, want %v", pins, want)
	}
}

// TestLimitsSkipBilledOnly checks that a pass over billed accounts alone runs no probe, and answers the next pass the
// same way an empty account list does: a Haiku window from now.
func TestLimitsSkipBilledOnly(t *testing.T) {
	t.Parallel()
	now := idleProbeStart()
	accounts := idleProbeAccounts{accounts: []store.Account{
		{ID: limitsSkipBilledAccount, Kind: store.KindBilled, Seat: limitsSkipBilledSeat},
	}}
	rec := &idleProbeRecorder{}
	prober := NewLimitProber(idleProbeConfig(t, accounts, idleProbeReadings{}, func() time.Time { return now }, rec))
	next := prober.Pass(t.Context())

	if len(rec.cmds) != 0 {
		t.Fatalf("pass over only a billed account ran %d probes, want none", len(rec.cmds))
	}
	if want := now.Add(LimitProbeHaikuEvery); !next.Equal(want) {
		t.Fatalf("next pass at %v, want %v", next, want)
	}
}
