package main

import (
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

func TestFleetR8_LossDuringDrain(t *testing.T) {
	s := newSpotTest(t)
	s.start()
	s.wake()
	s.step("- launch:")
	s.rule("launch")
	s.step("- reuse:", "boot-1")
	s.rule("reuse")
	s.request(spotWork)
	if err := s.dispatch(spotWork, "old", "", "", 0); err != nil {
		t.Fatal(err)
	}
	s.wake()
	s.step("- drain:", "oldattempt", "boot-1")
	s.checkPlacement(false)
	before, id := s.head(), s.id

	// Both the private list and the provider observation now report absence.
	s.box = fleet.CapacityIdentity{}
	alarm := s.rule("drain")
	s.step("confirmed provider absence", "interrupted work requires a fresh ruling", "look-"+id)
	s.checkDrainLoss(before, id)
	t.Logf("selected %s look, not delivery retry; restarting before the loss wake is acknowledged", alarm.delay)

	s.start()
	if resumed := <-s.clock.alarms; resumed.delay != alarm.delay {
		t.Fatalf("restored look delay = %s, want %s", resumed.delay, alarm.delay)
	}
	s.step("confirmed provider absence", "interrupted work requires a fresh ruling", "look-"+id)
	s.checkDrainLoss(before, id)
	s.checkOrder("intent:launch spot-only:spot-1 receipt-before-clear")
	t.Log("across restart: one interruption and one recovery wake, no automatic replay or extra provider effect")
}

func (s *spotTest) checkDrainLoss(before fleet.CapacitySnapshot, id string) {
	s.t.Helper()
	s.checkPlacement(true)
	entries := s.history().Entries
	// The recovery board can already have advanced the head past the ruling.
	if int64(len(entries)) <= before.Revision {
		s.t.Fatalf("drain did not advance revision %d", before.Revision)
	}
	entry := entries[before.Revision]
	ruling, after := entry.Ruling, entry.After
	matches := func(got fleet.CapacityIdentity) bool {
		want := before.Target
		return got.Generation == want.Generation && got.LaunchID == want.LaunchID &&
			got.ProviderID == want.ProviderID &&
			proto.Equal(got.Machine, want.Machine)
	}
	if ruling == nil || ruling.RulingID != id || ruling.Board.Revision != before.Revision ||
		ruling.Board.BoardID != before.BoardID || ruling.Action != fleet.CapacityDrain || !matches(ruling.Target) ||
		ruling.Reason != "review demand" || after.Revision != before.Revision+1 || after.Action != fleet.CapacityDrain ||
		after.Reason != "capacity action refused: changed ownership, occupancy or permission" {
		s.t.Fatalf("wrong drain ruling or refusal: %+v after=%+v", ruling, after)
	}
	look := after.NextLook
	if look == nil || look.LookID != "look-"+id || look.RulingID != id ||
		!look.Due.Equal(s.clock.Now().Add(17*time.Second)) || ruling.NextLook == nil || *ruling.NextLook != *look {
		s.t.Fatalf("lost chosen look: ruling=%+v after=%+v", ruling.NextLook, look)
	}
	accounts := 0
	for _, event := range entries[before.Revision:] {
		head := event.After
		if event.Intent != nil || head.Pending != nil || head.PlacementOpen || head.Draining ||
			head.Target != (fleet.CapacityIdentity{}) || len(head.Fenced) != 1 || !matches(head.Fenced[0]) ||
			head.NextLook == nil || *head.NextLook != *look || !slices.Equal(head.Wakes, after.Wakes) {
			s.t.Fatalf("lost fence, look or wakes, or unexpected effect: %+v", event)
		}
		accounts += len(event.Accounts)
	}
	if len(entry.Accounts) != 1 || accounts != 1 || len(after.Wakes) != 2 {
		s.t.Fatalf("accounts=%d, loss entry=%+v", accounts, entry)
	}
	use := entry.Accounts[0]
	records := s.records()
	if use.AttemptID != "oldattempt" || !matches(use.Target) || len(records) != 6 ||
		records[4].RecordId != use.ResultID || records[5].RecordId != use.WakeID || records[5].GetWake() == nil {
		s.t.Fatalf("wrong interruption links: %+v records=%v", use, records)
	}
	result := records[4].GetResult()
	if result.GetOutcome() != fleetv1.FleetOutcome_FLEET_OUTCOME_INTERRUPTED || !result.EffectUncertain ||
		result.AttemptId != use.AttemptID || !proto.Equal(result.Machine, before.Target.Machine) ||
		!slices.ContainsFunc(after.Wakes, func(w fleet.CapacityWake) bool { return w.WakeID == use.WakeID }) ||
		!slices.ContainsFunc(
			after.Wakes,
			func(w fleet.CapacityWake) bool { return w.WakeID == "wake-"+entry.EntryID },
		) {
		s.t.Fatalf("wrong result or recovery wakes: %v %+v", result, after.Wakes)
	}
	s.t.Logf(
		"drain revision %d -> %d: %s; placement closed, exact fence generation=%d launch=%s provider=%s boot=%s; "+
			"17-second look %s due %s; interrupted=1 recovery wake=1 (%s)",
		before.Revision,
		after.Revision,
		after.Reason,
		before.Target.Generation,
		before.Target.LaunchID,
		before.Target.ProviderID,
		before.Target.Machine.GetIncarnation(),
		look.LookID,
		look.Due,
		use.WakeID,
	)
}
