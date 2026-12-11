package store

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// TestHoldsOfOneMemberNameOnTwoHostsAreTwoHolds checks that a hold names its member's host: the member of one name on
// two hosts is held twice, each with its own since, and ending one host's hold leaves the other's.
func TestHoldsOfOneMemberNameOnTwoHostsAreTwoHolds(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	t0 := engineNowAt()
	box := HoldRow{Host: "box", Member: "gate-1", Since: t0}
	desk := HoldRow{Host: "desk", Member: "gate-1", Since: t0.Add(time.Minute)}
	for _, row := range []HoldRow{desk, box} {
		if err := s.AddHold(ctx, row); err != nil {
			t.Fatalf("AddHold %+v: %v", row, err)
		}
	}
	got, err := s.Holds(ctx)
	if err != nil {
		t.Fatalf("Holds: %v", err)
	}
	if want := []HoldRow{box, desk}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Holds = %+v, want both hosts' holds, by member then host, %+v", got, want)
	}
	if err = s.EndHold(ctx, "box", "gate-1"); err != nil {
		t.Fatalf("EndHold: %v", err)
	}
	got, err = s.Holds(ctx)
	if err != nil {
		t.Fatalf("Holds after EndHold: %v", err)
	}
	if want := []HoldRow{desk}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Holds after ending box's hold = %+v, want desk's alone %+v", got, want)
	}
}

// TestAddGrantGrantsOneMemberNameOnEachHost checks that a grant's member is keyed by its host: the member of one name is
// granted on two hosts at once, and a second grant of it on one of those hosts is refused.
func TestAddGrantGrantsOneMemberNameOnEachHost(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	t0 := engineNowAt()
	if err := s.AddGrant(
		ctx,
		grantRowOf("g1", t0, GrantMember{Host: "desk", Pool: "gate", Member: "gate-1"}),
	); err != nil {
		t.Fatalf("AddGrant on desk: %v", err)
	}
	if err := s.AddGrant(
		ctx,
		grantRowOf("g2", t0, GrantMember{Host: "box", Pool: "gate", Member: "gate-1"}),
	); err != nil {
		t.Fatalf("AddGrant of the member of that name on box: %v", err)
	}
	err := s.AddGrant(ctx, grantRowOf("g3", t0, GrantMember{Host: "box", Pool: "gate", Member: "gate-1"}))
	if !errors.Is(err, ErrMemberGranted) {
		t.Fatalf("AddGrant of box's granted member = %v, want ErrMemberGranted", err)
	}
	rows, err := s.Grants(ctx)
	if err != nil {
		t.Fatalf("Grants: %v", err)
	}
	hosts := map[string]string{}
	for _, row := range rows {
		for _, member := range row.Members {
			hosts[row.ID] = member.Host
		}
	}
	if want := map[string]string{"g1": "desk", "g2": "box"}; !reflect.DeepEqual(hosts, want) {
		t.Fatalf("hosts of the stored grants' members = %v, want %v", hosts, want)
	}
}

// TestNameUnhostedHoldsHoldsTheMemberOnEachHost checks that a hold stored with no host, which held its member in every
// host's pool, becomes a hold on that member for each host named, with its since, and is removed. A host that already
// holds the member keeps its own since, a hold of a named host is left alone, and a call naming no host changes nothing.
func TestNameUnhostedHoldsHoldsTheMemberOnEachHost(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s := openSyncStore(t)
	t0 := engineNowAt()
	earlier := t0.Add(-time.Hour)
	for _, row := range []HoldRow{
		{Host: "", Member: "gate-7", Since: t0},
		{Host: "", Member: "gate-8", Since: t0},
		{Host: "desk", Member: "gate-7", Since: earlier},
		{Host: "desk", Member: "gate-9", Since: earlier},
	} {
		if err := s.AddHold(ctx, row); err != nil {
			t.Fatalf("AddHold %+v: %v", row, err)
		}
	}
	if named, err := s.NameUnhostedHolds(ctx, []string{""}); err != nil || named != 0 {
		t.Fatalf("NameUnhostedHolds of no host = %d, %v; want 0 and nothing changed", named, err)
	}
	named, err := s.NameUnhostedHolds(ctx, []string{"box", "desk"})
	if err != nil {
		t.Fatalf("NameUnhostedHolds: %v", err)
	}
	if named != 2 {
		t.Fatalf("NameUnhostedHolds named %d holds, want the 2 unhosted ones", named)
	}
	got, err := s.Holds(ctx)
	if err != nil {
		t.Fatalf("Holds: %v", err)
	}
	want := []HoldRow{
		{Host: "box", Member: "gate-7", Since: t0},
		{Host: "desk", Member: "gate-7", Since: earlier},
		{Host: "box", Member: "gate-8", Since: t0},
		{Host: "desk", Member: "gate-8", Since: t0},
		{Host: "desk", Member: "gate-9", Since: earlier},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Holds after naming = %+v, want %+v", got, want)
	}
	if named, err = s.NameUnhostedHolds(ctx, []string{"box", "desk"}); err != nil || named != 0 {
		t.Fatalf("second NameUnhostedHolds = %d, %v; want 0, as no hold is unhosted", named, err)
	}
}
