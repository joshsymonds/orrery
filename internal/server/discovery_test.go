package server_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"connectrpc.com/connect"

	engine "github.com/joshsymonds/vada/internal/gen/vada/engine/v1"
	fleet "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	v1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/store"
)

type directoryProjection struct{}

func (directoryProjection) Project(
	_ context.Context,
	req *connect.Request[engine.ProjectRequest],
) (*connect.Response[engine.ProjectResponse], error) {
	out := new(engine.ProjectResponse)
	for _, d := range req.Msg.Directories {
		key := d.Host + "-" + filepath.Base(d.Dir)
		if d.Checkout != "" && d.Root == d.Checkout {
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
	client := hostClient(t, statusHandler(t, server.Config{
		HostName: routingController,
		Hosts:    []string{routingHost},
		Fleet:    rig.fleet,
		Home:     t.TempDir(),
		Threads:  directoryProjection{},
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
	client := hostClient(
		t,
		statusHandler(
			t,
			server.Config{
				HostName: routingController,
				Hosts:    []string{statusHostB},
				Threads:  directoryProjection{},
				Sessions: store.NewReader(path),
				Now:      reportNow,
			},
		),
	)
	read := func() *v1.HostStatusResponse {
		t.Helper()
		res, err := client.Status(t.Context(), connect.NewRequest(&v1.HostStatusRequest{IncludeFolders: true}))
		if err != nil {
			t.Fatal(err)
		}
		return res.Msg
	}
	first := read()
	if first.OwnerScope == "" || first.OwnerScope != read().OwnerScope ||
		strings.Contains(first.String(), allowedLogin) {
		t.Fatal(first)
	}
	got := first.Hosts[1].Checkouts
	if len(got) != 1 || got[0].Dir != "/work/empty" || got[0].RepositoryId != statusHostB+"-empty" {
		t.Fatal(first)
	}
}
