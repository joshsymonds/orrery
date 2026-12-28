package delivery

import (
	"slices"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
	"github.com/joshsymonds/orrery/internal/store"
)

func TestThreadWorkspaceRefresh(t *testing.T) {
	y := newYard(t)
	y.agree()
	remoteThreadRows(
		t,
		y,
		store.EngineAdd{ID: "child", Host: "worker", Dir: remoteChild},
		store.EngineAdd{ID: "other", Host: "worker", Dir: "/other"},
	)
	remoteRoots(t, y, map[string]string{remoteRepo: remoteRepo})
	var wakes []string
	y.ThreadChanges = func(_ int64, ids []string) { wakes = append(wakes, ids...) }
	y.design(
		"list",
		y.base,
		func(d *v1.Design) { d.Invocations[0].Host = "worker"; d.Invocations[0].Workspace = remoteRepo },
	)
	if !slices.Contains(wakes, "child") || slices.Contains(wakes, "other") {
		t.Error(wakes)
	}
	y.edit("list", func(s *state) { s.Execution = withdrawn })
	d, err := y.restarted().directory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if d.repositories["child"] != localProject(y.repo).key() {
		t.Fatal(d.repositories)
	}
}

func TestThreadDiscoveryIsolation(t *testing.T) {
	y := newYard(t)
	ctx := t.Context()
	if err := y.db.SaveDeliveryVersion(
		ctx,
		store.DeliveryRecord{ID: "shipping/damaged", Version: 1, Data: []byte{0x80}},
		nil,
		nil,
	); err != nil {
		t.Fatal(err)
	}
	res, err := y.Project(ctx, connect.NewRequest(&v1.ProjectRequest{}))
	if err != nil || len(res.Msg.Threads) != 1 || res.Msg.Threads[0].Id != schedulerID() {
		t.Fatal(res, err)
	}
}

func TestThreadFirstCheckoutRefresh(t *testing.T) {
	y := newYard(t)
	remoteThreadRows(t, y, store.EngineAdd{ID: "child", Host: "worker", Dir: remoteChild})
	remoteRoots(t, y, map[string]string{remoteRepo: remoteRepo})
	y.Controller = y.restarted()
	if _, err := y.directory(t.Context()); err != nil {
		t.Fatal(err)
	}
	var wakes []string
	y.ThreadChanges = func(_ int64, ids []string) { wakes = append(wakes, ids...) }
	remoteRoots(t, y, nil)
	if !slices.Contains(wakes, "child") {
		t.Fatal(wakes)
	}
	wakes = nil
	remoteRoots(t, y, nil)
	if len(wakes) > 0 {
		t.Fatal(wakes)
	}
}

func TestThreadAliasFirstPrompt(t *testing.T) {
	y := newYard(t)
	y.agree()
	y.design(
		"list",
		y.base,
		func(d *v1.Design) { d.Invocations[0].Host = "worker"; d.Invocations[0].Workspace = remoteRepo },
	)
	remoteThreadRows(t, y, store.EngineAdd{ID: "child", Host: "worker", Dir: remoteRepo})
	ctx := t.Context()
	alias := projectLocation{"worker", remoteRepo}.threadID()
	d, err := y.projectDirectory(ctx, alias, false)
	if err != nil {
		t.Fatal(err)
	}
	var wakes []string
	y.ThreadChanges = func(_ int64, ids []string) { wakes = append(wakes, ids...) }
	if err = y.beginService(ctx, d, alias, "prompt", "question", "web"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(wakes, localProject(y.repo).threadID()) {
		t.Fatal(wakes)
	}
}

func TestThreadVirtualCheckoutRefresh(t *testing.T) {
	y := newYard(t)
	remoteThreadRows(t, y, store.EngineAdd{ID: "child", Host: "worker", Dir: remoteChild})
	if _, err := y.directory(t.Context()); err != nil {
		t.Fatal(err)
	}
	var wakes []string
	y.ThreadChanges = func(_ int64, ids []string) { wakes = append(wakes, ids...) }
	remoteRoots(t, y, map[string]string{remoteRepo: remoteRepo})
	for _, dir := range []string{remoteChild, remoteRepo} {
		if !slices.Contains(wakes, projectLocation{"worker", dir}.threadID()) {
			t.Errorf("missed %s: %v", dir, wakes)
		}
	}
}
