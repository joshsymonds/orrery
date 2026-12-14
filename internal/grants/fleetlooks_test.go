package grants

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/store"
)

// The durable part outlives each broker. Like FleetCommit, a decision removes
// only named reasons and can insert independent follow-ups in the same write.
type incidentJournal struct {
	mu     sync.Mutex
	state  store.FleetRestore
	board  fleet.BoardPage
	refuse bool
}

func (j *incidentJournal) CommitFleet(_ context.Context, commit store.FleetCommit) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.refuse {
		return fleet.ErrRulingsUnavailable
	}
	if len(commit.Reserve)+len(commit.Release)+len(commit.Claims)+len(commit.Changes) > 0 {
		return errors.New("incident attempted an execution effect")
	}
	for _, row := range commit.Reasons {
		for _, pending := range j.state.Pending {
			if row.ID == pending.ID {
				return fmt.Errorf("duplicate reason %s", row.ID)
			}
		}
	}
	if commit.Snapshot != nil {
		j.board = *commit.Snapshot
	}
	if decision := commit.Decision; decision != nil {
		j.state.Decisions = append(j.state.Decisions, *decision)
		j.state.Pending = slices.DeleteFunc(j.state.Pending, func(row fleet.Reason) bool {
			return slices.Contains(decision.Batch.Ack, row.ID)
		})
	}
	j.state.Pending = append(j.state.Pending, commit.Reasons...)
	return nil
}

func (j *incidentJournal) RestoreFleet(context.Context) (store.FleetRestore, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return store.FleetRestore{Pending: slices.Clone(j.state.Pending), Decisions: slices.Clone(j.state.Decisions)}, nil
}

func (j *incidentJournal) ReadFleetSnapshot(_ context.Context, id string) (fleet.BoardPage, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.board.Snapshot.ID != id {
		return fleet.BoardPage{}, fleet.ErrRulingsUnavailable
	}
	return j.board, nil
}

type incidentClock struct{ *wardenClock }

func (c incidentClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.AfterFunc(d, func() { ch <- c.Now() })
	return ch
}

type incidentRig struct {
	t       *testing.T
	clock   incidentClock
	journal *incidentJournal
	broker  *Broker
	wakes   []fleet.Lane
}

func newIncidentRig(t *testing.T) *incidentRig {
	t.Helper()
	rig := &incidentRig{t: t, clock: incidentClock{newWardenClock()}, journal: &incidentJournal{}}
	rig.open(nil)
	return rig
}

func (rig *incidentRig) open(db *store.Store) {
	rig.broker = NewBroker(Config{Host: testHost, Store: db, Clock: rig.clock,
		Rulings: &RulingConfig{Journal: rig.journal, Notify: rig.record}})
	rig.t.Cleanup(rig.broker.Close)
}

func (rig *incidentRig) record(ctx context.Context, lane fleet.Lane) {
	state, err := rig.journal.RestoreFleet(ctx)
	if err != nil || !slices.ContainsFunc(state.Pending, func(row fleet.Reason) bool {
		return row.Lane == lane && !row.Due.After(rig.clock.Now())
	}) {
		rig.t.Errorf("nudge before committed %s work: %v %v", lane, state.Pending, err)
	}
	rig.wakes = append(rig.wakes, lane)
}

func (rig *incidentRig) raise(reason fleet.Reason) {
	rig.t.Helper()
	if err := rig.broker.Raise(rig.t.Context(), reason); err != nil {
		rig.t.Fatal(err)
	}
}

func (rig *incidentRig) pending() []fleet.Reason {
	rig.t.Helper()
	rows, err := rig.broker.Pending(rig.t.Context())
	if err != nil {
		rig.t.Fatal(err)
	}
	return rows
}

func (rig *incidentRig) check(label string, count int, causes ...string) []fleet.Reason {
	rig.t.Helper()
	before := len(rig.wakes)
	rows := rig.pending()
	got := make([]string, 0, len(rows))
	due := make([]string, 0, len(rows))
	for _, row := range rows {
		got = append(got, row.Cause)
		due = append(due, row.Due.Format(time.TimeOnly))
	}
	rig.t.Logf("%s at %s: wakes=%d lanes=%v reasons=%v deadlines=%v", label, rig.clock.Now().Format(time.TimeOnly),
		len(rig.wakes), rig.wakes, got, due)
	if before != count || len(rig.wakes) != count || !slices.Equal(got, causes) {
		rig.t.Fatalf("want %d wakes and %v; before drain=%d", count, causes, before)
	}
	return rows
}

func (rig *incidentRig) decide(covered []fleet.Reason, looks ...fleet.Reason) {
	rig.t.Helper()
	decision := &store.FleetDecision{Decided: rig.clock.Now()}
	decision.Batch.Snapshot.ID = fmt.Sprintf("board-%d", len(rig.journal.state.Decisions))
	board := &fleet.BoardPage{Snapshot: decision.Batch.Snapshot, Signals: rig.broker.FleetSignals(), Reasons: covered}
	for _, row := range covered {
		decision.Batch.Ack = append(decision.Batch.Ack, row.ID)
	}
	for i := range looks {
		looks[i].Raised = rig.clock.Now()
		looks[i].IncidentID = looks[i].ID
	}
	if err := rig.journal.CommitFleet(
		rig.t.Context(),
		store.FleetCommit{Snapshot: board, Decision: decision, Reasons: looks},
	); err != nil {
		rig.t.Fatal(err)
	}
	rig.pending()
}

func TestFleetR6_IncidentClock(t *testing.T) {
	rig := newIncidentRig(t)
	rig.broker.Close()
	_, db := newBroker(t)
	rig.open(db)
	rig.check("empty queue baseline", 0)
	due := rig.clock.Now().Add(3 * time.Minute)
	handoff := func(id string) fleet.Reason {
		return fleet.Reason{Lane: fleet.Distress, Cause: "crowded " + id, Handoff: &fleet.Handoff{
			RulingID: id, NextLook: due, Process: fleet.ProcessEvidence{Progress: "advancing"},
		}}
	}
	rig.raise(handoff("one"))
	rig.raise(handoff("two"))
	rig.raise(handoff("one"))
	rig.broker.MachineLost("peer", []string{"g"})
	rig.broker.WakeOwnerGuidance(func(string, string) bool { return false }, "private repository path")
	if err := rig.broker.Hold(t.Context(), testHost, "slot"); err != nil {
		t.Fatal(err)
	}
	rows := rig.check(
		"simultaneous handoffs + loss + guidance + hold",
		1,
		"crowded one",
		"handoff recheck",
		"crowded two",
		"handoff recheck",
		"machine lost",
		"owner guidance changed",
		"operator hold",
	)
	for _, row := range rows {
		if row.IncidentID == "" || row.IncidentID != rows[0].IncidentID {
			t.Fatalf("split incident: %+v", rows)
		}
	}
	if rows[1].Handoff.Process.Progress != "advancing" || !rows[1].Due.Equal(due) || rows[1].ID == rows[0].ID {
		t.Fatalf("lost handoff evidence or deadline: %+v", rows[1])
	}
	if err := rig.broker.Free(t.Context(), testHost, "slot"); err != nil {
		t.Fatal(err)
	}
	if len(rig.wakes) != 2 {
		t.Fatal("no new nudge during judgment")
	}
	// The judge was working from the preceding cut when relief arrived.
	rig.decide([]fleet.Reason{rows[0], rows[2], rows[4], rows[5], rows[6]},
		fleet.Reason{ID: "hold", Lane: fleet.Distress, Cause: "held look", Due: due},
		fleet.Reason{ID: "observe", Lane: fleet.Distress, Cause: "await observation", Due: due.Add(time.Minute)})
	left := rig.check("ack does not swallow relief or follow-ups", 2,
		"handoff recheck", "handoff recheck", "operator hold lifted", "held look", "await observation")
	rig.decide(left[2:3])
	rig.broker.Close()
	rig.clock.advance(time.Minute)
	rig.open(nil)
	rig.pending()
	rig.check("restart rearmed", 2, "handoff recheck", "handoff recheck", "held look", "await observation")
	rig.clock.advance(2 * time.Minute)
	ready := rig.check(
		"coincident due looks",
		3,
		"handoff recheck",
		"handoff recheck",
		"held look",
		"await observation",
	)
	rig.decide(ready[:3])
	rig.broker.Close()
	rig.clock.advance(2 * time.Minute)
	rig.open(nil)
	rig.pending()
	rig.raise(handoff("one"))
	last := rig.check("restart overdue once; replay covered handoff", 4, "await observation")
	rig.decide(last)
	rig.clock.advance(time.Hour)
	rig.check("all acknowledged", 4)
	t.Run("due loss race", checkDueLossRace)
}

func checkDueLossRace(t *testing.T) {
	rig := newIncidentRig(t)
	due := rig.clock.Now().Add(time.Minute)
	rig.raise(fleet.Reason{Lane: fleet.Distress, Cause: "hold check", Due: due})
	rig.raise(fleet.Reason{Lane: fleet.Distress, Cause: "next observation", Due: due.Add(time.Minute)})
	rig.check("before timer race", 0, "hold check", "next observation")
	// The clock has released the callback, but loss acquires the incident lock first.
	timer := rig.clock.dueLocked(due)
	if timer == nil || !timer.at.Equal(due) {
		t.Fatal("earliest clock callback missing")
	}
	timer.pending = false
	rig.clock.now = due
	rig.broker.MachineLost("idle", nil)
	ready := rig.check("loss merged with due hold", 1, "hold check", "next observation", "machine lost")
	rig.decide([]fleet.Reason{ready[0], ready[2]})
	timer.f()
	rig.check("late callback after ack", 1, "next observation")
	rig.clock.advance(time.Minute)
	rig.check("next deadline survives race", 2, "next observation")
}

func TestFleetR2_DemandRewake(t *testing.T) {
	rig := newIncidentRig(t)
	rig.check("baseline", 0)
	arrived := rig.clock.Now()
	signal := pressureSample()
	signal.Pressure.CPUFraction = new(.8)
	signal.Successful = []fleet.PassingWindow{{Source: "passes", Runs: 2, End: arrived,
		High: fleet.Pressure{CPUFraction: new(.5)}}}
	rig.observe(signal)
	request := &fleet.RequestVersion{RequestID: "waiting", Revision: 1}
	rig.raise(fleet.Reason{Lane: fleet.Arrival, Request: request, Cause: "first"})
	rig.raise(fleet.Reason{Lane: fleet.Arrival, Cause: "second"})
	rows := rig.check("arrival batch during distress", 2, "CPU above passing", "first", "second")
	if !slices.Equal(rig.wakes, []fleet.Lane{fleet.Distress, fleet.Arrival}) ||
		rows[0].IncidentID == rows[1].IncidentID || rows[1].IncidentID != rows[2].IncidentID {
		t.Fatal("arrival suppressed, split, or folded into distress")
	}
	next := arrived.Add(17 * time.Minute)
	rig.decide(rows, fleet.Reason{ID: "look", Lane: fleet.Arrival, Request: request, Cause: "deferred", Due: next})
	rig.clock.advance(16 * time.Minute)
	rig.check("deferred, before chosen time", 2, "deferred")
	rig.clock.advance(time.Minute)
	waiting := rig.check("deferred due", 3, "deferred")
	if *waiting[0].Request != *request || rig.wakes[2] != fleet.Arrival || !waiting[0].Due.Equal(next) {
		t.Fatalf("wrong demand revisited: %v", waiting)
	}
	retry := next.Add(4 * time.Minute)
	rig.raise(fleet.Reason{ID: "fault", Lane: fleet.Arrival, Cause: "judge unavailable", Due: retry,
		Explanation: "control unavailable; retry requested", Request: request})
	pending := rig.check("recoverable fault; no automatic grant or spin", 3, "deferred", "judge unavailable")
	if pending[1].Explanation == "" || !pending[1].Due.Equal(retry) {
		t.Fatal("missing fault or recovery deadline")
	}
	rig.clock.advance(4 * time.Minute)
	ready := rig.check("judge recovery", 4, "deferred", "judge unavailable")
	age := rig.clock.Now().Sub(rows[1].Raised)
	if age != 21*time.Minute || ready[0].ID != waiting[0].ID || rig.wakes[3] != fleet.Arrival {
		t.Fatalf("lost deferred request: %v age %s", ready, age)
	}
	t.Logf("request=%s original arrival=%s age at recovery=%s", ready[0].Request.RequestID, rows[1].Raised, age)
	rig.decide(ready)
	rig.clock.advance(time.Hour)
	rig.check("judge covered demand and fault", 4)
}
