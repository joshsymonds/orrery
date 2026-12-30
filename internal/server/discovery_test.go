package server_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"

	engine "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/store"
)

type directoryProjection struct{ calls atomic.Int32 }

func (p *directoryProjection) Project(
	_ context.Context,
	req *connect.Request[engine.ProjectRequest],
) (*connect.Response[engine.ProjectResponse], error) {
	p.calls.Add(1)
	out := new(engine.ProjectResponse)
	for _, d := range req.Msg.Directories {
		key := d.Host + "-" + filepath.Base(d.Dir)
		if !d.Checked {
			key = "inventory-" + key
		} else if d.Checkout != "" && d.Root == d.Checkout {
			key = d.Host + "-" + filepath.Base(d.Root)
		}
		out.DirectoryKeys = append(out.DirectoryKeys, key)
	}
	return connect.NewResponse(out), nil
}

func TestHostDiscovery(t *testing.T) {
	t.Parallel()
	rig := newPaneWorkRig(t)
	root := t.TempDir()
	repo := filepath.Join(root, "team", "deep", "app")
	dir := filepath.Join(repo, "cmd")
	makeHostFolder(t, dir)
	makeHostFolder(t, filepath.Join(repo, ".git"))
	startRootedHost(t, rig, root)
	rig.awaitHost(t)
	home := t.TempDir()
	client := hostClient(t, statusHandler(t, server.Config{
		HostName: routingController,
		Hosts:    []string{routingHost},
		Fleet:    rig.fleet,
		Home:     home,
		Threads:  &directoryProjection{},
	}))
	for _, host := range []string{"", "missing"} {
		_, err := client.ConversationModels(t.Context(), connect.NewRequest(&v1.ConversationModelsRequest{Host: host}))
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("%s: %v", host, err)
		}
	}
	models, err := client.ConversationModels(
		t.Context(),
		connect.NewRequest(&v1.ConversationModelsRequest{Host: routingHost}),
	)
	if err != nil {
		t.Fatal(err)
	}
	groups := models.Msg.Groups
	if len(groups) != 3 || !groups[1].Unavailable || !groups[2].Unavailable || !groups[0].Models[0].Preset ||
		strings.Contains(models.Msg.String(), root) {
		t.Fatal(models.Msg)
	}
	resolved, err := client.ResolveProject(
		t.Context(),
		connect.NewRequest(&v1.ResolveProjectRequest{Host: routingHost, Dir: dir}),
	)
	if err != nil || resolved.Msg.Dir != resolvedPath(t, dir) || resolved.Msg.RepositoryId != routingHost+"-app" {
		t.Fatalf("manual path: %v %v", resolved, err)
	}
	if err := os.Remove(filepath.Join(repo, ".git")); err != nil {
		t.Fatal(err)
	}
	ordinary, err := client.ResolveProject(
		t.Context(),
		connect.NewRequest(&v1.ResolveProjectRequest{Host: routingHost, Dir: dir}),
	)
	if err != nil || ordinary.Msg.RepositoryId != routingHost+"-cmd" {
		t.Fatalf("removed checkout: %v %v", ordinary, err)
	}
	local, err := client.ResolveProject(
		t.Context(),
		connect.NewRequest(&v1.ResolveProjectRequest{Host: routingController, Dir: home}),
	)
	if err != nil || local.Msg.Dir != resolvedPath(t, home) {
		t.Fatalf("controller home: %v %v", local, err)
	}
	_, err = client.ResolveProject(t.Context(), connect.NewRequest(&v1.ResolveProjectRequest{Dir: home}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("empty host with valid home: %v", err)
	}
	for _, host := range []string{routingHost, routingController, "", "unknown"} {
		_, err = client.ResolveProject(
			t.Context(),
			connect.NewRequest(&v1.ResolveProjectRequest{Host: host, Dir: t.TempDir()}),
		)
		if connect.CodeOf(err) != connect.CodeInvalidArgument {
			t.Fatalf("%s: %v", host, err)
		}
	}
}

func TestHostCheckoutInventory(t *testing.T) {
	t.Parallel()
	beat := &fleet.Heartbeat{
		Roots: []string{"/work"}, Folders: []string{"/work/empty", "/work/ordinary"},
		Checkouts: map[string]string{"/work/empty": "/work/empty", "/hidden": "/hidden"},
	}
	path := seedReports(t, storedReport{host: statusHostB, heard: reportNow(), heartbeat: beat})
	projection := new(directoryProjection)
	client := hostClient(
		t,
		statusHandler(
			t,
			server.Config{
				HostName: routingController,
				Hosts:    []string{statusHostB},
				Threads:  projection,
				Sessions: store.NewReader(path),
				Now:      reportNow,
			},
		),
	)
	read := func(msg *v1.HostStatusRequest) *v1.HostStatusResponse {
		t.Helper()
		res, err := client.Status(t.Context(), connect.NewRequest(msg))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}
	poll := read(&v1.HostStatusRequest{}).Hosts[1]
	if len(poll.Folders) != 0 || len(poll.Checkouts) != 0 || projection.calls.Load() != 0 {
		t.Errorf("ordinary poll: %v, calls %d", poll, projection.calls.Load())
	}
	want := []string{"/work", "/work/empty", "/work/ordinary"}
	legacy := read(&v1.HostStatusRequest{IncludeFolders: true}).Hosts[1]
	if !slices.Equal(legacy.Folders, want) || len(legacy.Checkouts) != 0 || projection.calls.Load() != 0 {
		t.Errorf("folders only: %v, calls %d", legacy, projection.calls.Load())
	}
	first := read(&v1.HostStatusRequest{IncludeCheckouts: true})
	if !slices.Equal(first.Hosts[1].Folders, want) || projection.calls.Load() != 1 {
		t.Errorf("checkout inventory: %v, calls %d", first, projection.calls.Load())
	}
	got := first.Hosts[1].Checkouts
	if len(got) != 1 || got[0].Dir != "/work/empty" || got[0].RepositoryId != "inventory-"+statusHostB+"-empty" {
		t.Fatal(first)
	}
}
