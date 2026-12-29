package delivery

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/delivery/scheduling/fleet"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/inotify"
)

func TestLegacyRetiredProfiles(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Keep readable pointers to vanished worktrees, as on an upgraded controller.
	must(os.MkdirAll(filepath.Join(f.root, "profiles"), dirMode))
	settled := map[string]fleet.Reservation{}
	released := f.now()
	common := t.TempDir()
	for range 4 {
		env := &v1.ProjectEnvironment{Host: f.host, Repository: common, Worktree: t.TempDir()}
		key := sourceKey(env)
		must(persist(profilePath(f.root, key), env))
		must(os.Remove(env.Worktree))
		settled[key] = fleet.Reservation{
			Request: fleet.Request{ID: key, Project: key}, Phase: fleet.Released, ReleasedAt: released,
		}
	}
	data, err := json.Marshal(map[string]any{"schema": 1, "settled": settled})
	must(err)
	must(f.db.SaveSchedulingRecord(ctx, "fleet", 1, data))
	// A queued request also lost its worktree, but still needs recovery.
	env := &v1.ProjectEnvironment{Host: f.host, Repository: common, Worktree: t.TempDir()}
	key := sourceKey(env)
	must(persist(profilePath(f.root, key), env))
	must(os.Rename(env.Worktree, env.Worktree+".saved"))
	old := fleet.New(ledgerStorage{f.db}, fleet.DefaultPolicy(), f.now)
	must(old.Enqueue(ctx, fleet.Request{
		ID: "waiting", Project: key, Platform: "linux/amd64", Limit: time.Minute, Need: resources(1, 512, 0, nil),
	}))
	c := f.restarted()
	_, err = c.ledger.Active(ctx)
	must(err)

	// Observe actual opens without depending on filesystem or scheduler timing.
	w, err := inotify.New()
	must(err)
	defer func() { must(w.Close()) }()
	for key := range settled {
		_, err = w.Add(profilePath(f.root, key), unix.IN_OPEN)
		must(err)
	}
	check := func(stage string) {
		t.Helper()
		_, err := c.ledger.Active(ctx)
		must(err)
		_, err = c.ledger.Schedule(ctx)
		must(err)
		opened, err := w.Pending()
		must(err)
		if opened {
			events, err := w.Read()
			must(err)
			t.Errorf("%s opened retired profiles %d times", stage, len(events))
		}
	}
	check("warm ledger")
	must(persist(profilePath(f.root, "unrelated"), "new"))
	check("unrelated approval")
	must(os.Rename(env.Worktree+".saved", env.Worktree))
	snap, err := c.ledger.Active(ctx)
	must(err)
	if len(snap.Queue) != 1 || snap.Queue[0].Request.Project != projectOf(env) {
		t.Fatalf("did not recover queued checkout: %v", snap.Queue)
	}
	check("after queued recovery")
	n, err := c.ledger.Prune(ctx, released.Add(1))
	must(err)
	if n != len(settled) {
		t.Fatalf("pruned %d, want %d", n, len(settled))
	}
	check("after pruning")
	c = f.restarted()
	check("restart after pruning")
}

// Restoring the checkout alone doesn't republish its approval. A caller
// looking up that specific account should still get the recovered project.
func TestLegacySettledLookup(t *testing.T) {
	f := newCaptureFixture(t)
	ctx := t.Context()
	env := &v1.ProjectEnvironment{Host: f.host, Repository: t.TempDir(), Worktree: t.TempDir()}
	key := sourceKey(env)
	if err := os.MkdirAll(filepath.Join(f.root, "profiles"), dirMode); err != nil {
		t.Fatal(err)
	}
	if err := persist(profilePath(f.root, key), env); err != nil {
		t.Fatal(err)
	}
	account := fleet.Reservation{Request: fleet.Request{ID: "past", Project: key}, Phase: fleet.Released}
	data, err := json.Marshal(map[string]any{"schema": 1, "settled": map[string]fleet.Reservation{"past": account}})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.SaveSchedulingRecord(ctx, "fleet", 1, data); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(env.Worktree, env.Worktree+".saved"); err != nil {
		t.Fatal(err)
	}
	c := f.restarted()
	if _, err = c.ledger.Active(ctx); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(env.Worktree+".saved", env.Worktree); err != nil {
		t.Fatal(err)
	}
	got, ok, err := c.ledger.Lookup(ctx, "past")
	if err != nil || !ok || got.Request.Project != projectOf(env) {
		t.Fatal(got.Request.Project, ok, err)
	}
}
