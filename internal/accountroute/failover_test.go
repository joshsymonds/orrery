package accountroute

import (
	"testing"

	"github.com/joshsymonds/orrery/internal/ledger"
)

// failoverNow is the instant the failover tests judge at, in unix seconds. Resets after it are ahead; resets at or
// before it have passed.
const failoverNow = 1_700_000_000

// failoverAccounts returns the accounts the failover tests choose among: a grouped subscription account to fail over
// from, grouped subscription candidates, a billed account and an account of another group in the same group, and an
// ungrouped account.
func failoverAccounts() map[string]Account {
	return map[string]Account{
		"work-1":  {Subscription: true, Group: "g-work"},
		"work-2":  {Subscription: true, Group: "g-work"},
		"work-3":  {Subscription: true, Group: "g-work"},
		"billed":  {Subscription: false, Group: "g-work"},
		"other":   {Subscription: true, Group: "g-other"},
		"ungroup": {Subscription: true, Group: ""},
	}
}

// failoverReading returns a reading of claim that account holds with status, utilization and reset.
func failoverReading(account, claim, status string, utilization *float64, reset *int64) ledger.Reading {
	return ledger.Reading{Account: account, Claim: claim, Status: status, Utilization: utilization, Reset: reset}
}

// ahead returns a reset that is still ahead of failoverNow.
func ahead(seconds int64) *int64 {
	return new(failoverNow + seconds)
}

func TestGatewayFailoverLimited(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		readings []ledger.Reading
		want     Limit
		ok       bool
	}{
		{
			name:     "rejected 5h with its reset ahead limits the account on 5h",
			readings: []ledger.Reading{failoverReading("work-1", "5h", "rejected", nil, ahead(60))},
			want:     Limit{Claim: "5h", Until: failoverNow + 60},
			ok:       true,
		},
		{
			name:     "rejected 7d with its reset ahead limits the account on 7d",
			readings: []ledger.Reading{failoverReading("work-1", "7d", "rejected", nil, ahead(600))},
			want:     Limit{Claim: "7d", Until: failoverNow + 600},
			ok:       true,
		},
		{
			name:     "rejected 7d_oi with its reset ahead limits the account on 7d_oi",
			readings: []ledger.Reading{failoverReading("work-1", "7d_oi", "rejected", nil, ahead(90))},
			want:     Limit{Claim: "7d_oi", Until: failoverNow + 90},
			ok:       true,
		},
		{
			name: "of two limiting claims, the one with the latest reset limits the account",
			readings: []ledger.Reading{
				failoverReading("work-1", "5h", "rejected", nil, ahead(60)),
				failoverReading("work-1", "7d", "rejected", nil, ahead(600)),
			},
			want: Limit{Claim: "7d", Until: failoverNow + 600},
			ok:   true,
		},
		{
			name: "a tie on reset goes to the claim listed first",
			readings: []ledger.Reading{
				failoverReading("work-1", "7d_oi", "rejected", nil, ahead(60)),
				failoverReading("work-1", "5h", "rejected", nil, ahead(60)),
			},
			want: Limit{Claim: "5h", Until: failoverNow + 60},
			ok:   true,
		},
		{
			name:     "an allowed reading does not limit the account",
			readings: []ledger.Reading{failoverReading("work-1", "5h", "allowed", new(0.9), ahead(60))},
		},
		{
			name:     "a reset at now has passed, so the rejected reading does not limit the account",
			readings: []ledger.Reading{failoverReading("work-1", "5h", "rejected", nil, new(int64(failoverNow)))},
		},
		{
			name:     "a rejected reading with no reset does not limit the account",
			readings: []ledger.Reading{failoverReading("work-1", "5h", "rejected", nil, nil)},
		},
		{
			name:     "a rejected claim other than 5h, 7d and 7d_oi does not limit the account",
			readings: []ledger.Reading{failoverReading("work-1", "overage", "rejected", nil, ahead(60))},
		},
		{
			name:     "a rejected reading of another account does not limit this one",
			readings: []ledger.Reading{failoverReading("work-2", "5h", "rejected", nil, ahead(60))},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := Limited(tt.readings, "work-1", failoverNow)
			if ok != tt.ok || got != tt.want {
				t.Errorf("Limited = %+v, %t; want %+v, %t", got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestGatewayFailoverChoose(t *testing.T) {
	t.Parallel()

	limited := []ledger.Reading{failoverReading("work-1", "5h", "rejected", nil, ahead(60))}
	tests := []struct {
		name     string
		accounts map[string]Account
		readings []ledger.Reading
		from     string
		want     Failover
		ok       bool
	}{
		{
			name:     "the eligible account with the most headroom on the limited claim is chosen",
			accounts: failoverAccounts(),
			readings: append(limited,
				failoverReading("work-2", "5h", "allowed", new(0.6), ahead(60)),
				failoverReading("work-3", "5h", "allowed", new(0.2), ahead(60)),
			),
			from: "work-1",
			want: Failover{Account: "work-3", Claim: "5h", Until: failoverNow + 60},
			ok:   true,
		},
		{
			name:     "headroom on the claim decides, not the reading of another claim",
			accounts: failoverAccounts(),
			readings: append(limited,
				failoverReading("work-2", "5h", "allowed", new(0.6), ahead(60)),
				failoverReading("work-3", "5h", "allowed", new(0.2), ahead(60)),
				failoverReading("work-3", "7d", "allowed", new(0.99), ahead(60)),
				failoverReading("work-2", "7d", "allowed", new(0.01), ahead(60)),
			),
			from: "work-1",
			want: Failover{Account: "work-3", Claim: "5h", Until: failoverNow + 60},
			ok:   true,
		},
		{
			name:     "an account with no reading of the claim has full headroom and is chosen",
			accounts: failoverAccounts(),
			readings: append(limited,
				failoverReading("work-2", "5h", "allowed", new(0.3), ahead(60)),
			),
			from: "work-1",
			want: Failover{Account: "work-3", Claim: "5h", Until: failoverNow + 60},
			ok:   true,
		},
		{
			name:     "a reading that gives no utilization has full headroom",
			accounts: failoverAccounts(),
			readings: append(limited,
				failoverReading("work-2", "5h", "allowed", new(0.3), ahead(60)),
				failoverReading("work-3", "5h", "allowed", nil, ahead(60)),
			),
			from: "work-1",
			want: Failover{Account: "work-3", Claim: "5h", Until: failoverNow + 60},
			ok:   true,
		},
		{
			name:     "a limited candidate is never chosen, however much headroom it shows",
			accounts: failoverAccounts(),
			readings: append(limited,
				failoverReading("work-2", "5h", "allowed", new(0.6), ahead(60)),
				failoverReading("work-3", "5h", "allowed", new(0.2), ahead(60)),
				failoverReading("work-3", "7d", "rejected", new(0.0), ahead(600)),
			),
			from: "work-1",
			want: Failover{Account: "work-2", Claim: "5h", Until: failoverNow + 60},
			ok:   true,
		},
		{
			name:     "equal headroom goes to the lower id",
			accounts: failoverAccounts(),
			readings: append(limited,
				failoverReading("work-3", "5h", "allowed", new(0.2), ahead(60)),
				failoverReading("work-2", "5h", "allowed", new(0.2), ahead(60)),
			),
			from: "work-1",
			want: Failover{Account: "work-2", Claim: "5h", Until: failoverNow + 60},
			ok:   true,
		},
		{
			name:     "a billed account of the group is never chosen, though it has full headroom",
			accounts: map[string]Account{"work-1": {Subscription: true, Group: "g"}, "billed": {Group: "g"}},
			readings: limited,
			from:     "work-1",
		},
		{
			name: "an account of another group is never chosen",
			accounts: map[string]Account{
				"work-1": {Subscription: true, Group: "g"},
				"other":  {Subscription: true, Group: "h"},
			},
			readings: limited,
			from:     "work-1",
		},
		{
			name:     "an ungrouped account is never chosen",
			accounts: map[string]Account{"work-1": {Subscription: true, Group: "g"}, "ungroup": {Subscription: true}},
			readings: limited,
			from:     "work-1",
		},
		{
			name:     "an ungrouped limited account has no failover",
			accounts: map[string]Account{"ungroup": {Subscription: true}, "work-2": {Subscription: true, Group: "g"}},
			readings: []ledger.Reading{failoverReading("ungroup", "5h", "rejected", nil, ahead(60))},
			from:     "ungroup",
		},
		{
			name:     "a limited account that is billed has no failover",
			accounts: map[string]Account{"billed": {Group: "g"}, "work-2": {Subscription: true, Group: "g"}},
			readings: []ledger.Reading{failoverReading("billed", "5h", "rejected", nil, ahead(60))},
			from:     "billed",
		},
		{
			name:     "an account that is not limited has no failover",
			accounts: failoverAccounts(),
			readings: []ledger.Reading{failoverReading("work-1", "5h", "allowed", new(0.9), ahead(60))},
			from:     "work-1",
		},
		{
			name:     "a limited account with no eligible candidate has no failover",
			accounts: map[string]Account{"work-1": {Subscription: true, Group: "g"}},
			readings: limited,
			from:     "work-1",
		},
		{
			name: "a candidate limited on a claim other than the limited one is not chosen",
			accounts: map[string]Account{
				"work-1": {Subscription: true, Group: "g"},
				"work-2": {Subscription: true, Group: "g"},
			},
			readings: append(limited, failoverReading("work-2", "7d_oi", "rejected", nil, ahead(60))),
			from:     "work-1",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := Choose(tt.accounts, tt.readings, tt.from, failoverNow)
			if ok != tt.ok || got != tt.want {
				t.Errorf("Choose(%s) = %+v, %t; want %+v, %t", tt.from, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestGatewayFailoverEligible(t *testing.T) {
	t.Parallel()

	accounts := failoverAccounts()
	accounts["work-4"] = Account{Subscription: true, Group: "g-work"}
	readings := []ledger.Reading{failoverReading("work-4", "7d", "rejected", new(1.0), ahead(600))}
	tests := []struct {
		name      string
		from      string
		candidate string
		want      bool
	}{
		{"a grouped subscription sibling is eligible", "work-1", "work-2", true},
		{"a sibling limited on another claim is not eligible", "work-1", "work-4", false},
		{"the limited account itself is not eligible", "work-1", "work-1", false},
		{"a billed account of the group is not eligible", "work-1", "billed", false},
		{"an account of another group is not eligible", "work-1", "other", false},
		{"an ungrouped account is not eligible", "work-1", "ungroup", false},
		{"an unknown candidate is not eligible", "work-1", "nobody", false},
		{"an ungrouped source has no group to fail over within", "ungroup", "work-2", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := Eligible(accounts, readings, tt.from, tt.candidate, failoverNow); got != tt.want {
				t.Errorf("Eligible(%s, %s) = %t; want %t", tt.from, tt.candidate, got, tt.want)
			}
		})
	}
}

func TestGatewayFailoverReason(t *testing.T) {
	t.Parallel()

	reason := FailoverReason("7d_oi", 1_700_000_060)
	if want := "failover 7d_oi until 1700000060"; reason != want {
		t.Fatalf("FailoverReason = %q; want %q", reason, want)
	}
	claim, until, ok := ParseFailoverReason(reason)
	if !ok || claim != "7d_oi" || until != 1_700_000_060 {
		t.Errorf("ParseFailoverReason(%q) = %q, %d, %t; want 7d_oi, 1700000060, true", reason, claim, until, ok)
	}

	others := []string{"", "answer 5h until 1700000060", "failover 5h until none", "failover  until 5", "failover 5h"}
	for _, other := range others {
		if _, _, ok := ParseFailoverReason(other); ok {
			t.Errorf("ParseFailoverReason(%q) parsed a failover; want it refused", other)
		}
	}
}
