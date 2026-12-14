package accountroute

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/ledger"
)

func TestUsageRetentionResolver(t *testing.T) {
	t.Parallel()

	t.Run("capacity and sticky eligibility", func(t *testing.T) {
		t.Parallel()
		retentionCapacity(t)
	})
	t.Run("selected rejection and isolation", func(t *testing.T) {
		t.Parallel()
		retentionLimits(t)
	})
	t.Run("choices and withdrawals", func(t *testing.T) {
		t.Parallel()
		retentionQuestions(t)
	})

	doc, err := os.ReadFile("../../docs/accounts.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(doc), "\n") {
		for _, prefix := range []string{
			"- **Retained reading**", "- **Limited**", "- **Headroom**", "**Valid window.", "**Limited claim.",
			"**Headroom.", "**Failover target.", "**Until the limit lifts.", "**Its choices.", "**Answering it.", "**Withdrawn.",
		} {
			if strings.HasPrefix(line, prefix) {
				t.Logf("docs/accounts.md: %s", line)
			}
		}
	}
}

func retentionCapacity(t *testing.T) {
	t.Helper()
	accounts := failoverAccounts()
	source := failoverReading("work-1", "7d_oi", "rejected", nil, ahead(600))
	peer := failoverReading("work-3", "7d_oi", "allowed", new(0.21), ahead(60))
	zero := failoverReading("work-2", source.Claim, "", new(0.0), ahead(60))
	for _, target := range []string{"work-2", "work-3"} {
		choice, ok := Choose(accounts, []ledger.Reading{source, zero}, source.Account, failoverNow)
		t.Logf("measured zero dropped=%t versus genuinely absent work-3: choice=%+v", zero.Dropped, choice)
		if !ok || choice.Account != target {
			t.Fatalf("want %s", target)
		}
		zero.Dropped = true
	}
	for _, tc := range []struct {
		name    string
		status  string
		used    *float64
		reset   *int64
		dropped bool
		usable  bool
	}{
		{"one second before reset, measured zero", "", new(0.0), ahead(1), false, true},
		{"at reset", "allowed", new(0.0), ahead(0), false, false},
		{"after reset", "allowed", new(0.0), ahead(-1), false, false},
		{"dropped", "allowed", new(0.0), ahead(60), true, false},
		{"withdrawn", "withdrawn", new(0.0), ahead(60), false, false},
		{"unknown reset", "allowed", new(0.0), nil, false, false},
		{"reset alone", "", nil, ahead(60), false, false},
		{"explicit rejection overrides zero", "rejected", new(0.0), ahead(60), false, false},
		{"corrected allowance", "allowed", nil, ahead(60), false, true},
	} {
		candidate := failoverReading("work-2", source.Claim, tc.status, tc.used, tc.reset)
		candidate.Dropped = tc.dropped
		rows := []ledger.Reading{source, peer, candidate,
			failoverReading("work-2", "5h", "allowed", new(0.0), ahead(60)),
			failoverReading("other", source.Claim, "allowed", new(0.0), ahead(60)),
		}
		eligible := Eligible(accounts, rows, source.Account, candidate.Account, failoverNow)
		choice, ok := Choose(accounts, rows, source.Account, failoverNow)
		t.Logf("%s: work-2 eligible=%t, choice=%+v", tc.name, eligible, choice)
		want := peer.Account
		if tc.usable {
			want = candidate.Account
		}
		if eligible != tc.usable || !ok ||
			choice != (Failover{Account: want, Claim: source.Claim, Until: *source.Reset}) {
			t.Errorf("%s: want eligible=%t, target=%s on %s", tc.name, tc.usable, want, source.Claim)
		}
	}
}

func retentionLimits(t *testing.T) {
	t.Helper()
	short := failoverReading("work-1", "5h", "rejected", nil, ahead(1))
	long := failoverReading("work-1", "7d", "rejected", new(0.21), ahead(90))
	long.Dropped = true
	rows := []ledger.Reading{short, long,
		failoverReading("work-1", "overage", "rejected", nil, nil),
		failoverReading("work-1", "7d_oi", "rejected", new(1.0), nil),
		failoverReading("work-2", "7d", "rejected", nil, ahead(120)),
	}
	check := func(name string, now int64, want Limit) {
		t.Helper()
		got, ok := Limited(rows, short.Account, now)
		t.Logf("%s: now=%d limited=%t limit=%+v", name, now, ok, got)
		if got != want || ok != (want != Limit{}) {
			t.Fatalf("%s: want limit %+v", name, want)
		}
	}
	check("dropped later rejection ignored", failoverNow, Limit{Claim: "5h", Until: *short.Reset})
	check("equality, unknown reset and status-only overage cannot limit", *short.Reset, Limit{})
	check("after expiry", *short.Reset+1, Limit{})
	rows[1].Dropped = false
	check("explicit rejection with retained 21%", *short.Reset+2, Limit{Claim: "7d", Until: *long.Reset})
	rows[1].Status = "allowed"
	check("newer allowance lifts limit", *short.Reset+3, Limit{})
}

func retentionQuestions(t *testing.T) {
	t.Helper()
	const reset = failoverNow + 600
	state := LimitState{
		Default: "work-1", Conversations: []string{"/example"}, Now: failoverNow,
		Members: map[string]Member{
			"work-1": {Group: "work"}, "work-2": {Group: "work"}, "billed": {Billed: true},
			"other": {Group: "other"}, "solo": {}, "absent": {},
		},
		Readings: []ledger.Reading{
			failoverReading("work-1", "5h", "rejected", nil, ahead(600)),
			failoverReading("work-2", "5h", "allowed", new(0.0), ahead(0)),
			failoverReading("other", "5h", "allowed", new(0.21), nil),
			failoverReading("solo", "5h", "", nil, ahead(60)),
		},
	}
	check := func(name, choice string, wantErr error, want ...Choice) {
		t.Helper()
		questions := Questions(state)
		got, err := CheckAnswer(state, "work-1", reset, choice)
		t.Logf("%s: Questions=%+v CheckAnswer(%s)=%v", name, questions, choice, err)
		if !errors.Is(err, wantErr) {
			t.Fatalf("%s: want error %v", name, wantErr)
		}
		if want == nil {
			if len(questions) != 0 {
				t.Fatal("want withdrawal")
			}
			return
		}
		if len(questions) != 1 || questions[0].Key() != "work-1@5h@1700000600" ||
			!slices.Equal(questions[0].Choices, want) {
			t.Fatalf("%s: want one 5h question with choices %+v", name, want)
		}
		if err == nil && (got.Key() != questions[0].Key() || !slices.Equal(got.Choices, want)) {
			t.Fatalf("answer judged a different question: %+v", got)
		}
	}
	billed, wait := Choice{Account: "billed", Billed: true}, Choice{Wait: true}
	other, solo := Choice{Account: "other"}, Choice{Account: "solo"}
	check("unknown reset, absent and reset-only not offered", "other", ErrChoiceNotOffered, billed, wait)
	state.Readings[2].Reset = ahead(60)
	state.Readings[3].Utilization = new(0.0)
	check("known reset repair and genuine zero", "other", nil, billed, other, solo, wait)
	state.Readings[2].Dropped = true
	check("dropped since listing", "other", ErrChoiceNotOffered, billed, solo, wait)
	state.Now += 60
	check("choices expire, wait remains", WaitChoice, nil, billed, wait)
	state.Readings[1].Reset = ahead(300)
	check("group headroom restored", "billed", ErrQuestionWithdrawn)
	state.Readings[1].Dropped = true
	check("group target invalidated", "billed", nil, billed, wait)
	state.Readings[0].Dropped = true
	check("source rejection invalidated", WaitChoice, ErrQuestionWithdrawn)
}
