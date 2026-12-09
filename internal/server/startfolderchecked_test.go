package server_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	orreryv1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/waittest"
)

// TestStartFolderCheckedQueuesOneCheckAndForwardsResolved starts a session on host b in a folder under b's root,
// reached through a symlink. The start queues exactly one check_folder item in b's inbox, which b answers with the
// resolved folder, and the engine gets that folder. The controller holds no root of its own that could resolve the
// path, so the folder the engine gets is b's answer. The fake agent of b is dialed not at all.
func TestStartFolderCheckedQueuesOneCheckAndForwardsResolved(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	project := filepath.Join(root, "project")
	makeHostFolder(t, project)
	link := filepath.Join(root, "link")
	if err := os.Symlink(project, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	rig := newPaneWorkRig(t)
	startRootedHost(t, rig, root)
	rig.awaitHost(t)
	fake := &fakeEngine{}
	control := controlClient(t, rigStartHandler(t, t.TempDir(), newFakeOrreryd(t, fake), rig))

	before := rig.inboxKinds(t, routingHost)
	resp, err := startOnHost(t, control, routingHost, link)
	if err != nil {
		t.Fatalf("Start on %s: %v", routingHost, err)
	}
	if queued := inboxQueued(before, rig.inboxKinds(t, routingHost)); !maps.Equal(queued, map[string]int{
		"check_folder": 1,
	}) {
		t.Fatalf("Start on %s queued %v in the inbox, want one check_folder item", routingHost, queued)
	}
	assertOnlyStart(t, fake, resp, routingHost, resolvedPath(t, project))
	if dials := rig.dials.Load(); dials != 0 {
		t.Fatalf("the fake agent of %s was dialed %d times, want none", routingHost, dials)
	}
}

// TestStartFolderCheckedRefusesDirOutsideRoots starts a session on host b in a folder under the controller's home,
// which b's roots do not hold. b's check refuses it, so the start answers invalid_argument, the check item is queued
// and answered, and the engine gets no start. The fake agent of b is dialed not at all.
func TestStartFolderCheckedRefusesDirOutsideRoots(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	outside := filepath.Join(home, "elsewhere")
	makeHostFolder(t, outside)
	rig := newPaneWorkRig(t)
	startRootedHost(t, rig, t.TempDir())
	rig.awaitHost(t)
	fake := &fakeEngine{}
	control := controlClient(t, rigStartHandler(t, home, newFakeOrreryd(t, fake), rig))

	before := rig.inboxKinds(t, routingHost)
	_, err := startOnHost(t, control, routingHost, outside)
	assertConnectError(t, err, connect.CodeInvalidArgument,
		"session directory must be an existing directory under the host's root")
	if queued := inboxQueued(before, rig.inboxKinds(t, routingHost)); !maps.Equal(queued, map[string]int{
		"check_folder": 1,
	}) {
		t.Fatalf("Start on %s queued %v in the inbox, want one check_folder item", routingHost, queued)
	}
	if calls := fake.recorded(); len(calls) != 0 {
		t.Fatalf("engine recorded %d calls for a refused start, want none", len(calls))
	}
	if dials := rig.dials.Load(); dials != 0 {
		t.Fatalf("the fake agent of %s was dialed %d times, want none", routingHost, dials)
	}
}

// TestStartFolderCheckedOfflineHostWaitsForCaller starts a session on host b while b holds no open Take, and b was last
// heard at paneWorkHeard. The start cannot be checked, so it waits: its check_folder is queued in b's inbox, and the
// engine gets no start. Once its caller leaves, the start answers canceled. The fake agent of b is dialed not at all.
func TestStartFolderCheckedOfflineHostWaitsForCaller(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "project")
	makeHostFolder(t, dir)
	rig := newPaneWorkRig(t)
	rig.reportHeard(t)
	fake := &fakeEngine{}
	control := controlClient(t, rigStartHandler(t, t.TempDir(), newFakeOrreryd(t, fake), rig))

	startCtx, leave := context.WithCancel(t.Context())
	answers := make(chan error, 1)
	go func() {
		_, err := control.Start(startCtx, connect.NewRequest(&orreryv1.StartRequest{
			Host: routingHost, Dir: dir, Prompt: "synthetic prompt", Id: synthSessionID,
		}))
		answers <- err
	}()
	// The check must be queued in the host's inbox before the caller leaves. The loop reads the inbox once per signal of a
	// queued item, and it ends once the check is queued, or fails at the first answer or at the guard.
	guard, stop := waittest.Guard(t)
	defer stop()
	kinds := rig.inboxKinds(t, routingHost)
	for kinds["check_folder"] == 0 {
		select {
		case err := <-answers:
			t.Fatalf("Start answered %v before its caller left, want it to wait on host %s", err, routingHost)
		case <-rig.queued:
		case <-guard:
			t.Fatalf("Start on %s queued %v in the inbox, want its check_folder queued before the caller leaves",
				routingHost, kinds)
		}
		kinds = rig.inboxKinds(t, routingHost)
	}
	leave()
	if code := connect.CodeOf(<-answers); code != connect.CodeCanceled {
		t.Fatalf("Start answered with code %v, want canceled once its caller left", code)
	}
	if calls := fake.recorded(); len(calls) != 0 {
		t.Fatalf("engine recorded %d calls for an offline host, want none", len(calls))
	}
	if dials := rig.dials.Load(); dials != 0 {
		t.Fatalf("the fake agent of %s was dialed %d times, want none", routingHost, dials)
	}
}
