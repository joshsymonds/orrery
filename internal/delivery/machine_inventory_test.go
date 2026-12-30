package delivery

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joshsymonds/vada/internal/holder"
)

func labOffer(name string) machineOffer {
	return machineOffer{
		Name:      name,
		Type:      "lab",
		Provider:  "test",
		Instance:  "i-" + name,
		Root:      "root-" + name,
		Boot:      "boot",
		Platform:  "linux/amd64",
		CPUs:      2,
		MemoryMiB: 2048,
	}
}

func putInventory(t *testing.T, c *Controller, offers ...machineOffer) {
	t.Helper()
	if err := holder.PrepareDir(c.root); err != nil {
		t.Fatal(err)
	}
	if err := persist(filepath.Join(c.root, machineInventory), offers); err != nil {
		t.Fatal(err)
	}
}

func labEnrollment(t *testing.T, c *Controller, action, host string, during func()) schedulerDecision {
	t.Helper()
	words := "Enroll " + host + " for Atlas"
	c.Scheduler = schedulerScript(func(context.Context, string, string) (json.RawMessage, error) {
		if during != nil {
			during()
		}
		return json.Marshal(schedulerIntent{Action: action, Host: host, Project: "Atlas", Intent: words})
	})
	p := projectNames(map[string]string{"project": "/Atlas"})
	d, err := c.newSchedulingDecision(t.Context(), host, words, "", "", p)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestSchedulerInventoryBinding(t *testing.T) {
	f := newPolicyFixture(t)
	c := f.Controller
	o := labOffer("a")
	o.Expires = c.now().Add(time.Hour).UnixMilli()
	for _, name := range []string{"a", "lab"} {
		putInventory(t, c, o)
		action := enrollMachine
		if name == "lab" {
			action = enrollType
		}
		d := labEnrollment(t, c, action, name, func() {
			other := o
			other.Provider, other.Instance, other.Root = "different", "new", "new-root"
			putInventory(t, c, other)
		})
		if d.Machine != nil && d.Machine.Rule.Provider != "test" {
			t.Errorf("bound %s to replacement: %+v", name, d.Machine.Rule)
		}
	}
}

func TestSchedulerExpiredOffer(t *testing.T) {
	f := newPolicyFixture(t)
	o := labOffer(f.host)
	o.HourlyMicros = 1
	o.Expires = f.now().Add(-time.Hour).UnixMilli()
	putInventory(t, f.Controller, o)
	d := labEnrollment(t, f.Controller, enrollMachine, f.host, nil)
	if d.Machine != nil {
		t.Fatalf("priced offer became free: %+v", d.Machine.Rule)
	}
}

func TestSchedulerRemoveIndividual(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"absent", "overlap"} {
		t.Run(mode, func(t *testing.T) {
			f := newPolicyFixture(t)
			ctx := t.Context()
			o := labOffer("a")
			o.Expires = f.now().Add(time.Hour).UnixMilli()
			putInventory(t, f.Controller, o)
			d := labEnrollment(t, f.Controller, enrollMachine, o.Name, nil)
			if d.Machine == nil {
				t.Fatal(d.Reply)
			}
			if err := f.applySchedulerDecision(ctx, "a", &d); err != nil {
				t.Fatal(err)
			}
			if mode == "absent" {
				putInventory(t, f.Controller)
			} else {
				if err := f.reconcileMachines(ctx); err != nil {
					t.Fatal(err)
				}
				group := labEnrollment(t, f.Controller, enrollType, "lab", nil)
				if group.Machine == nil {
					t.Fatal(group.Reply)
				}
				if err := f.applySchedulerDecision(ctx, "lab", &group); err != nil {
					t.Fatal(err)
				}
			}
			c := f.restarted()
			reply := machineTurn(t, c, "remove", "Remove a", removeMachine, "a")
			putInventory(t, c, o)
			if err := c.reconcileMachines(ctx); err != nil {
				t.Fatal(err)
			}
			if len(schedulerSnapshot(t, c).Hosts) != 0 {
				t.Fatal("removed host returned", reply)
			}
		})
	}
}

func TestSchedulerTypeReconciliation(t *testing.T) {
	f := newPolicyFixture(t)
	c := f.Controller
	ctx := t.Context()
	a, b := labOffer("a"), labOffer("b")
	a.Expires = c.now().Add(time.Hour).UnixMilli()
	b.Expires = a.Expires
	putInventory(t, c, labOffer("permanent"))
	if len(c.inventory().offers) != 1 {
		t.Error("missing permanent type")
	}
	putInventory(t, c, a)
	d := labEnrollment(t, c, enrollType, "lab", nil)
	if d.Machine == nil {
		t.Fatal(d.Reply)
	}
	if err := c.applySchedulerDecision(ctx, "lab", &d); err != nil {
		t.Fatal(err)
	}
	reconcile := func() {
		t.Helper()
		if err := c.reconcileMachines(ctx); err != nil {
			t.Fatal(err)
		}
	}
	reconcile()
	if hs := schedulerSnapshot(t, c).Hosts; len(hs) != 1 {
		t.Fatal(hs)
	}
	member, err := c.member(ctx, a.Name)
	if err != nil {
		t.Fatal(err)
	}
	a.Expires += time.Hour.Milliseconds()
	putInventory(t, c, a)
	if !c.machineCurrent(ctx, a.Name, member.Target) {
		t.Error("renewal blocked final sample")
	}
	reconcile()
	c.Scheduler = schedulerScript(func(context.Context, string, string) (json.RawMessage, error) {
		putInventory(t, c, a, b)
		reconcile()
		return json.RawMessage(`{"action":"drain","host":"a","intent":"Drain a"}`), nil
	})
	reply, err := c.schedulerTurn(ctx, "drain", "Drain a", "")
	if err != nil || !schedulerSnapshot(t, c).Hosts[0].Draining {
		t.Error(reply, err)
	}
	for _, offers := range [][]machineOffer{{a, b}, {}} {
		putInventory(t, c, offers...)
		reconcile()
		before := f.writes.Reads("GetFleetParts")
		reconcile()
		if n := f.writes.Reads("GetFleetParts") - before; n > 1 {
			t.Errorf("unchanged fleet read %d snapshots", n)
		}
	}
}

func TestSchedulerMemoryBound(t *testing.T) {
	fs := fstest.MapFS{
		"proc/meminfo":                        {Data: []byte("MemTotal: 33554432 kB\nMemAvailable: 25165824 kB\n")},
		"proc/self/cgroup":                    {Data: []byte("0::/lab/worker\n")},
		"sys/fs/cgroup/lab/worker/memory.max": {Data: []byte("max\n")},
		"sys/fs/cgroup/lab/memory.max":        {Data: []byte("2147483648\n")},
		"sys/fs/cgroup/lab/memory.current":    {Data: []byte("536870912\n")},
	}
	total, available, err := memoryCapacity(fs)
	if err != nil || total != 2048*mebibyte || available != 1536*mebibyte {
		t.Fatal(total, available, err)
	}
}

func TestSchedulerRateOrder(t *testing.T) {
	i := schedulerIntent{
		Intent: "Enroll type lab for Atlas, maximum hourly rate of $0.20 and $1 total",
		Hourly: "$0.20",
		Total:  "$1",
	}
	if !i.priceEvidence() {
		t.Fatal("rejected explicit hourly rate")
	}
	i.Hourly, i.Total = i.Total, i.Hourly
	if i.priceEvidence() {
		t.Fatal("transposed limits")
	}
}
