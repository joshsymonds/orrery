package fleet_test

import (
	"testing"

	"github.com/joshsymonds/vada/internal/delivery/scheduling/fleet"
)

func privateJob(id, host string) fleet.Request {
	return job(id, size(1, 1, 0), func(q *fleet.Request) {
		q.Hosts = []string{host}
		q.Trust = []string{"approved"}
	})
}

func TestPrivateHostPriorGrants(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	a, b := hostA(), hostB()
	b.Trust = []string{"approved"}
	y.join(a, b)
	change := y.changeProject("a", "prefer", "vada")
	change.PrivateOnly = true
	stale := y.changeProject("b", "prefer", "vada")
	stale.PrivateOnly = true
	y.enqueue(privateJob("queued", "b"))
	admitted(t, y.round(), "queued")
	y.must(y.ApplyPolicy(ctx, change))
	y.Ledger = fleet.New(y.storage, y.policy, y.clock.now)
	wantErr(t, "late retarget", y.ApplyPolicy(ctx, stale), fleet.ErrStale)
	got := y.snapshot()
	if got.PrivateHosts["vada"].Host != "a" || len(got.Live) != 0 || got.Relevant(got.Hosts[1]) {
		t.Fatal("prior grant survived restriction", got)
	}
	other := privateJob("other", "b")
	other.Project = "other"
	y.enqueue(
		privateJob("ungranted", "a"),
		other,
		job("public", size(1, 1, 0), func(q *fleet.Request) { q.Hosts = []string{"b"} }),
	)
	wantPlaced(t, y.round(), map[string]string{"public": "b", "other": "b"})
	a.Trust = b.Trust
	y.must(y.SetHost(ctx, a))
	wantPlaced(t, y.round(), map[string]string{"ungranted": "a"})
}

func TestPrivateHostFencesTransferAndStart(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	y := newYard(t)
	b := hostB()
	b.Trust = []string{"approved"}
	y.join(hostA(), b)
	y.enqueue(privateJob("before", "b"))
	r := admitted(t, y.round(), "before")
	_, err := y.Launch(ctx, r.Ticket, r.Boot)
	y.must(err)
	change := y.changeProject("a", "prefer", "vada")
	change.PrivateOnly = true
	y.must(y.BeginTransfer(ctx, r.Ticket, r.Host, "vada"))
	wantErr(t, "active send", y.ApplyPolicy(ctx, change), fleet.ErrTransferring)
	y.must(y.EndTransfer(ctx, r.Ticket))
	y.must(y.ApplyPolicy(ctx, change))
	wantErr(t, "stale send", y.BeginTransfer(ctx, r.Ticket, r.Host, "vada"), fleet.ErrFenced)
	if err := y.BeginProbe(ctx, r.Ticket); err == nil {
		t.Fatal("started on revoked private host")
	}
}
