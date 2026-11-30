package store

import (
	"errors"
	"path/filepath"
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

// TestPoolHostsMigrationKeysMembersAndHoldsByHost stores a grant over two pools of two hosts, a grant whose pools JSON
// does not name its member's pool, and a hold, at migration 00157, then opens the store, which migrates it to 00158.
// Each grant member reads the host its grant's pools JSON gives its pool, or "" when it names none, and the hold reads
// the empty host.
func TestPoolHostsMigrationKeysMembersAndHoldsByHost(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "orrery.db")
	fixture := openStoreAtVersion(t, path, 157)
	pools := `[{"name":"gate","host":"desk","cap":2,"members":["gate-1"]},` +
		`{"name":"builds","host":"box","cap":1,"members":["b-1"]}]`
	seeds := []struct {
		query string
		args  []any
	}{
		{`INSERT INTO grants (id, project, client_pid, client_start, pools, granted, command, holder, host)
			VALUES ('g1', '/work/one', 4242, 1, ?, 1800000000, '[]', '', 'desk')`, []any{pools}},
		{`INSERT INTO grants (id, project, client_pid, client_start, pools, granted, command, holder, host)
			VALUES ('g2', '/work/two', 4243, 1, '{"build":["a"]}', 1800000001, '[]', '', '')`, nil},
		{`INSERT INTO grant_members (member, grant_id, pool, position) VALUES ('gate-1', 'g1', 'gate', 0)`, nil},
		{`INSERT INTO grant_members (member, grant_id, pool, position) VALUES ('b-1', 'g1', 'builds', 1)`, nil},
		{`INSERT INTO grant_members (member, grant_id, pool, position) VALUES ('m-1', 'g2', 'build', 0)`, nil},
		{`INSERT INTO holds (member, since) VALUES ('gate-7', 1800000000)`, nil},
	}
	for _, seed := range seeds {
		if _, err := fixture.ExecContext(ctx, seed.query, seed.args...); err != nil {
			fixture.Close()
			t.Fatalf("seed fixture: %v", err)
		}
	}
	if err := fixture.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}

	s, err := Open(ctx, path, noSync())
	if err != nil {
		t.Fatalf("Open at version 157: %v", err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	})
	rows, err := s.Grants(ctx)
	if err != nil {
		t.Fatalf("Grants: %v", err)
	}
	got := map[string][]GrantMember{}
	for _, row := range rows {
		got[row.ID] = row.Members
	}
	want := map[string][]GrantMember{
		"g1": {{Host: "desk", Pool: "gate", Member: "gate-1"}, {Host: "box", Pool: "builds", Member: "b-1"}},
		"g2": {{Host: "", Pool: "build", Member: "m-1"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("grant members after migration = %+v, want %+v", got, want)
	}
	holds, err := s.Holds(ctx)
	if err != nil {
		t.Fatalf("Holds: %v", err)
	}
	if wantHolds := []HoldRow{{Host: "", Member: "gate-7", Since: time.Unix(1800000000, 0)}}; !reflect.DeepEqual(
		holds, wantHolds) {
		t.Fatalf("holds after migration = %+v, want the unhosted hold %+v", holds, wantHolds)
	}
}
