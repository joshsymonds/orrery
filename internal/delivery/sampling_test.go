package delivery

import (
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
)

func TestSamplingKeepsExistingDeadline(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	now := time.Now()
	c.now = func() time.Time { return now }
	h := schedulerBuilder()
	for _, quiet := range []bool{false, true} {
		every := observeEvery
		if quiet {
			every = observeQuiet
		}
		snap := fleet.Snapshot{
			At:    now,
			Hosts: []fleet.HostStatus{{Host: h, SeenAt: now.Add(time.Second - every + retryAfter)}},
			Live:  []fleet.Reservation{{Host: h.ID, Request: fleet.Request{Quiet: quiet}}},
		}
		if delay := c.observeHosts(t.Context(), snap); delay > retryAfter+time.Second || delay <= 0 {
			t.Errorf("quiet=%t: next sample in %v, due within %v", quiet, delay, retryAfter+time.Second)
		}
	}
}

func TestQueuedWorkKeepsHostExpiryWake(t *testing.T) {
	ctx := t.Context()
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	now := time.Now()
	c.now = func() time.Time { return now }
	c.ledger = fleet.New(new(fleet.Memory), fleet.DefaultPolicy(), c.now)
	h := schedulerBuilder()
	h.Transient = true
	h.ExpiresAt = now.Add(time.Second)
	if err := c.ledger.SetHost(ctx, h); err != nil {
		t.Fatal(err)
	}
	q := fleet.Request{
		ID:       "waiting",
		Project:  "other",
		Design:   "test",
		Platform: h.Platform,
		Need:     h.Capacity,
		Limit:    time.Minute,
	}
	if err := c.ledger.Enqueue(ctx, q); err != nil {
		t.Fatal(err)
	}
	delay, err := c.placeRound(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if delay != time.Second {
		t.Errorf("membership expires in one second, wake in %v", delay)
	}
}

func TestOnlyAdmissibleProbesDelayPlanning(t *testing.T) {
	c := New(nil, nil, t.TempDir(), "local", nil, nil)
	now := time.Now()
	c.now = func() time.Time { return now }
	h := schedulerBuilder()
	h.Projects = []string{"project"}
	h.Capacity.Storage = 100
	q := fleet.Request{Project: "project", Platform: h.Platform, SetupStorage: 101}
	snap := fleet.Snapshot{At: now, Hosts: []fleet.HostStatus{{Host: h}}, Queue: []fleet.Queued{{Request: q}}}
	c.placing.probing[h.ID] = now
	check := func(want time.Duration) {
		t.Helper()
		if got := c.awaitAnswers(snap); got != want {
			t.Errorf("probe hold = %v, want %v", got, want)
		}
	}
	check(0)
	snap.Queue[0].Request.SetupStorage = 100
	check(answerWithin)
	snap.PlacementOff = true
	check(0)
}
