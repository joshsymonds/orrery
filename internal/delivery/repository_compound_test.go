package delivery

import (
	"fmt"
	"testing"
	"time"

	v1 "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
)

func BenchmarkRepositoryCompoundStatus(b *testing.B) {
	c := &Controller{now: time.Now}
	l := &lane{ShippingLane: &v1.ShippingLane{}}
	for _, n := range []int{1000, 10000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			s := &state{id: "list", Design: &v1.Design{}}
			for j := range n {
				id := fmt.Sprint(j)
				s.Instructions = append(s.Instructions, &v1.ShippingInstruction{
					Id: "list/" + id, Design: s.id, Change: id, Hold: true, WaitSeconds: new(int64(10)),
				})
			}
			for b.Loop() {
				c.shipperStatus(l, []*state{s})
			}
		})
	}
}

func TestRepositoryCompoundTiming(t *testing.T) {
	y := newStoreYard(t)
	s, l := &state{id: "list", Design: &v1.Design{}}, y.lane()
	now := y.now().UnixMilli()
	end := now + 60000
	hold := &v1.ShippingInstruction{
		Id:          "list/demo",
		Design:      s.id,
		Hold:        true,
		WaitSeconds: new(int64(10)),
		Recorded:    now - 100,
		Until:       end,
	}
	for _, tc := range []struct {
		name            string
		from, until     int64
		withdrawn, lift bool
	}{
		{"expired", 0, now, false, true},
		{"withdrawn", 0, 0, true, true},
		{"later disjoint", end, 0, false, true},
		{"later overlapping", end - 1, 0, false, false},
		{"current", 0, 0, false, false},
	} {
		other := &v1.ShippingInstruction{
			Id:          "list/other",
			Design:      s.id,
			WaitSeconds: new(int64(20)),
			Recorded:    now,
			From:        tc.from,
			Until:       tc.until,
		}
		s.Instructions = []*v1.ShippingInstruction{hold, other}
		if tc.withdrawn {
			s.Instructions = append(s.Instructions, &v1.ShippingInstruction{Id: "list/remove", Withdraw: other.Id})
		}
		f := y.shipFacts(l, []*state{s})
		if (f.keep[hold.Id] != nil) != tc.lift {
			t.Errorf("%s: want lift %t, got %v", tc.name, tc.lift, f.rows)
		}
	}
}

func TestRepositoryCompoundScopes(t *testing.T) {
	y := newStoreYard(t)
	s, l := &state{id: "list", Design: &v1.Design{}}, y.lane()
	hold := &v1.ShippingInstruction{
		Id:            "list/demo",
		Repository:    true,
		Hold:          true,
		Limit:         new(int64(2)),
		IgnoreWindows: true,
		Recorded:      2,
	}
	l.Instructions = []*v1.ShippingInstruction{hold}
	other := &v1.ShippingInstruction{Id: "list/other", Repository: true, Hold: true, Limit: new(int64(3)), Recorded: 1}
	s.Instructions = []*v1.ShippingInstruction{
		hold, other,
		{Id: "list/wait", Repository: true, WaitSeconds: new(int64(10)), Recorded: 3},
		{Id: "list/site", Repository: true, Destination: "site", Limit: new(int64(1)), Recorded: 3},
	}
	designs := []*state{s}
	check := func(want bool) {
		t.Helper()
		f := y.shipFacts(l, designs)
		if len(f.rows) != 2 || (f.keep[hold.Id] != nil) != want || f.keep[other.Id] != nil {
			t.Fatalf("want first lift %t and second blocked, got %v", want, f.rows)
		}
		if got := y.shipperStatus(l, designs); got != f.rows[0] {
			t.Fatalf("status %q differs from first row %q", got, f.rows[0])
		}
	}
	check(true)
	other.Recorded = hold.Recorded
	check(false)
	other.Recorded = 1
	s.Instructions = append(s.Instructions, &v1.ShippingInstruction{
		Id: "list/windows", Repository: true, Recorded: 3, Windows: []*v1.ShippingWindow{{}},
	})
	check(false)
}
