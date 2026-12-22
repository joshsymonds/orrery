package ledger_test

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/session"
	fleet "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestSubscriptionInventory(t *testing.T) {
	l := observations(t)
	write := func(p string, at int64, windows ...*fleet.ProviderQuota_Window) {
		t.Helper()
		if err := l.RecordSubscription(
			t.Context(),
			"studio",
			&fleet.ProviderQuota{Provider: p, SampledAt: at, Windows: windows, Unavailable: windows == nil},
		); err != nil {
			t.Fatal(err)
		}
	}
	write(
		"antigravity",
		50,
		&fleet.ProviderQuota_Window{Group: "Gemini", Claim: "weekly", Used: new(.4)},
		&fleet.ProviderQuota_Window{Group: "Claude", Claim: "weekly", Used: new(.0)},
	)
	write("muse", 52, &fleet.ProviderQuota_Window{Claim: "current"})
	write("antigravity", 60)
	write("antigravity", 55, &fleet.ProviderQuota_Window{Group: "Gemini", Claim: "weekly", Used: new(.8)})
	l.reopen(t)
	inv := l.inventory(t).Active()
	if len(inv.Sources) != 3 || len(inv.Windows) != 3 {
		t.Fatal(inv)
	}
	for _, w := range inv.Windows {
		if w.Provider == "muse" {
			if w.ObservedAt != nil || w.Utilization != nil {
				t.Fatal("invented reading")
			}
		} else if *w.ObservedAt != 50 || *w.StaleAt != 60 || *w.Utilization > .4 || *w.Status != "unavailable" {
			t.Fatalf("bad retention: %+v", w)
		}
	}
	write("antigravity", 61, &fleet.ProviderQuota_Window{Group: "Gemini", Claim: "weekly", Used: new(.1)})
	if got := len(l.inventory(t).Active().Windows); got != 2 {
		t.Fatal(got)
	}
}
func TestProviderCompletionReplay(t *testing.T) {
	l := observations(t)
	s := ledger.Start{Context: "s", StartedAt: 100, AgentType: "worker"}
	for _, h := range []string{"muse", "antigravity"} {
		u := session.TurnUsage{ID: "one", Thread: h, Model: "test", Input: 7, CacheRead: 3, Output: 4, Reasoning: 2}
		for range 2 {
			if err := l.RecordCompletion(t.Context(), h, "studio", s, u); err != nil {
				t.Fatal(err)
			}
		}
		totals, err := l.Reader.SessionTotals(t.Context(), h)
		if err != nil || len(totals) != 1 || totals[0].Requests != 1 || totals[0].InputTokens != 7 ||
			totals[0].CacheReadTokens != 3 ||
			totals[0].ListInputNanoUSD != nil {
			t.Fatalf("%+v %v", totals, err)
		}
	}
}
