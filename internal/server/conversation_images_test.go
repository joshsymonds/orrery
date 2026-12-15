package server_test

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/server"
	"github.com/joshsymonds/orrery/internal/store"
)

type imageFleet struct {
	fleetv1connect.HostsClient
	host string
	spec *fleetv1.FileSpec
	data []byte
}

func (f *imageFleet) Call(
	_ context.Context, req *connect.Request[fleetv1.HostsCallRequest],
) (*connect.Response[fleetv1.HostsCallResponse], error) {
	f.host = req.Msg.GetHost()
	f.spec = req.Msg.GetWork().GetFile().GetFile()
	return connect.NewResponse(&fleetv1.HostsCallResponse{Result: &fleetv1.Result{
		Ok: true, Answer: &fleetv1.Result_File{File: &fleetv1.FileAnswer{Data: f.data}},
	}}), nil
}

func TestConversationImage(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "orrery.db")
	db := openEventStore(t, path)
	applyEngineOps(t, db, store.EngineAdd{ID: eventEngine, Dir: "/project", Host: "other", State: "idle"})
	saveReport(t, db, storedReport{host: "other", heard: time.Now(), heartbeat: reportedHeartbeat()})
	fleet := &imageFleet{data: []byte("\x89PNG\r\n\x1a\n")}
	handler, err := server.New(server.Config{
		Logins: []string{allowedLogin}, Tmux: newTmuxClient(t), Push: newPushStore(t),
		Sessions: store.NewReader(path), Fleet: fleet, Hosts: []string{"other"},
	})
	if err != nil {
		t.Fatal(err)
	}
	const image = "web/build/shots/mermaid/desktop.png"
	const endpoint = "/conversation-image?session=" + eventEngine + "&path="
	header := connectHeader(allowedLogin, "", true)
	for _, name := range []string{image, "/project/" + image, "./" + image} {
		rec := serve(t, handler, http.MethodGet, endpoint+url.QueryEscape(name), header, "")
		assertStatus(t, rec, http.StatusOK)
		if rec.Body.String() != string(fleet.data) || rec.Header().Get("Content-Type") != "image/png" {
			t.Fatal("image bytes or media type lost")
		}
		if fleet.host != "other" || fleet.spec.GetRoot() != "/project" || fleet.spec.GetName() != image ||
			fleet.spec.GetOperation() != fleetv1.FileOperation_FILE_OPERATION_READ_ROOTED || fleet.spec.GetMaxBytes() == 0 {
			t.Fatalf("host = %q, read = %v", fleet.host, fleet.spec)
		}
	}
	const pane = "/conversation-image?host=other&pane=%255&path=" + image
	assertStatus(t, serve(t, handler, http.MethodGet, pane, header, ""), http.StatusOK)
	if fleet.host != "other" || fleet.spec.GetRoot() != readsBFolder {
		t.Fatalf("pane read rooted on %q at %q", fleet.host, fleet.spec.GetRoot())
	}
	fleet.spec = nil
	for _, name := range []string{"../a.png", "/project2/a.png", "a/../b.png", ".env", "file:///etc/a.png", "a.svg"} {
		rec := serve(t, handler, http.MethodGet, endpoint+url.QueryEscape(name), header, "")
		assertStatus(t, rec, http.StatusNotFound)
	}
	assertStatus(t, serve(t, handler, http.MethodGet, endpoint+image, nil, ""), http.StatusForbidden)
	assertStatus(t, serve(t, handler, http.MethodGet, endpoint+image,
		connectHeader(allowedLogin, "", false), ""), http.StatusForbidden)
	if fleet.spec != nil {
		t.Fatal("invalid request reached a host")
	}
	fleet.data = []byte("<script>not an image</script>")
	assertStatus(t, serve(t, handler, http.MethodGet, endpoint+image, header, ""), http.StatusNotFound)
}
