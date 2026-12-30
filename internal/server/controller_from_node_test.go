package server_test

import (
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/vada/internal/gen/vada/fleet/v1"
	vadav1 "github.com/joshsymonds/vada/internal/gen/vada/v1"
	"github.com/joshsymonds/vada/internal/open"
	"github.com/joshsymonds/vada/internal/server"
	"github.com/joshsymonds/vada/internal/store"
)

// controllerPickerHandler returns the guarded handler of a Picker test whose controller, routingController, has the
// stored report controller, with no other host listed, and the path the fake claude writes its stdin to. The fake
// claude prints reply.
func controllerPickerHandler(t *testing.T, root string, controller storedReport, reply string) (http.Handler, string) {
	t.Helper()
	claude, stdin := installProposeClaude(t, reply)
	cfg := open.Config{Tmux: newTmuxClient(t), Claude: claude, Root: root, Home: t.TempDir()}
	path := seedReports(t, controller)
	handler := statusHandler(t, server.Config{
		HostName: routingController,
		Picker:   func() (open.Config, error) { return cfg, nil },
		Sessions: store.NewReader(path),
		Now:      reportNow,
	})
	return handler, stdin
}

// TestControllerRunsNodeServeStatusFromHealth answers Host.Status over a controller with no status command, whose node
// stored a health with its readings and stats. The controller's entry, the answer's host and the answer's stats all
// read that health: the controller is one host like the others, and its node's report is the source of its status.
func TestControllerRunsNodeServeStatusFromHealth(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "vada.db")
	s := openEventStore(t, path)
	saveHealthMessage(t, s, routingController, time.Unix(reportUnix, 0), &fleetv1.Health{
		Readings: &fleetv1.HostReadings{LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory},
		Stats:    controllerStats(),
	})
	handler := statusHandler(t, server.Config{
		HostName: routingController,
		Sessions: store.NewReader(path),
		Now:      reportNow,
	})

	got, err := hostClient(t, handler).Status(t.Context(), connect.NewRequest(&vadav1.HostStatusRequest{}))
	if err != nil {
		t.Fatalf("Host.Status: %v", err)
	}
	want := &vadav1.HostStatusResponse{
		OwnerScope: "65b1be2dfb511121898d1b2f41aa75b1bc1bd57281f3408bb49464979c95a369",
		Host:       routingController,
		Stats:      controllerStats(),
		Hosts: []*vadav1.HostEntry{{
			Name: routingController, LoadPercent: statusLocalLoad, MemoryPercent: statusLocalMemory, Heard: reportUnix,
			Reachable: true, Stats: controllerStats(),
		}},
	}
	if !proto.Equal(want, got.Msg) {
		t.Fatalf("Host.Status = %v, want %v", got.Msg, want)
	}
}

// TestControllerPanesThroughNodePickerFolders proposes over a controller whose stored heartbeat lists one folder under
// its root. Another folder under that root is on disk but unreported, and the model's reply names it too, so it is
// dropped: the controller's folders are those its node reported, not the directories of this machine.
func TestControllerPanesThroughNodePickerFolders(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	reported := filepath.Join(root, "reported")
	unreported := filepath.Join(root, "unreported")
	mkdirAt(t, reported)
	mkdirAt(t, unreported)
	handler, _ := controllerPickerHandler(t, root, storedReport{
		host: routingController, heard: time.Unix(reportUnix, 0), heartbeat: statusHeartbeat(reported),
		load: statusLocalLoad, memory: statusLocalMemory,
	}, "a "+unreported+"\na "+reported+"\n")

	got, err := propose(t, handler, "example text")
	if err != nil {
		t.Fatalf("Picker.Propose: %v", err)
	}
	requireProposals(t, []*vadav1.StartProposal{{Host: routingController, Dir: reported}}, got)
}

// TestControllerPanesThroughNodePickerLoad proposes over a controller whose stored health reads a load and memory that
// no other source gives. The stdin the model reads carries the controller's line with the health's readings.
func TestControllerPanesThroughNodePickerLoad(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	folder := filepath.Join(root, "dir-a1")
	mkdirAt(t, folder)
	handler, stdin := controllerPickerHandler(t, root, storedReport{
		host: routingController, heard: time.Unix(reportUnix, 0), heartbeat: statusHeartbeat(folder),
		load: 88.5, memory: 12.25,
	}, "a "+folder+"\n")

	if _, err := propose(t, handler, "example text"); err != nil {
		t.Fatalf("Picker.Propose: %v", err)
	}
	if lines := readStdin(t, stdin); !slices.Contains(lines, "host a load 88.5% memory 12.25%") {
		t.Errorf("stdin has no line of the controller's health readings in %q", lines)
	}
}
