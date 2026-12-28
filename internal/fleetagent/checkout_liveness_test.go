package fleetagent_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/joshsymonds/orrery/internal/delivery/workspace"
	"github.com/joshsymonds/orrery/internal/fleetagent"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/node"
)

type directoryFleet struct {
	*fakeFleet
	dir string
}

func (f directoryFleet) Report(
	_ context.Context,
	req *connect.Request[fleetv1.ReportRequest],
) (*connect.Response[fleetv1.ReportResponse], error) {
	f.reports <- req.Msg
	return connect.NewResponse(&fleetv1.ReportResponse{SessionDirs: []string{f.dir}}), nil
}

type changingHost struct {
	*fakePanes
	change <-chan struct{}
}

func (h changingHost) Watch(ctx context.Context, send func(node.PaneEvent) error) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-h.change:
		pane := snapshotA()
		if err := send(node.PaneEvent{Pane: &pane}); err != nil {
			return err
		}
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestSlowCheckoutDiscoveryKeepsReportsLive(t *testing.T) {
	testSlowDiscovery(t, false)
}

func TestSlowPaneCheckoutKeepsReportsLive(t *testing.T) {
	testSlowDiscovery(t, true)
}

func testSlowDiscovery(t *testing.T, paneLookup bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	slow := filepath.Join(root, "a", "b", "slow")
	if err := os.MkdirAll(filepath.Join(slow, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	fleet, clock := newFakeFleet(), newFakeClock()
	panes := newFakePanes(nil)
	cfg := testConfig(panes, fleet, clock)
	cfg.Roots = []string{root}
	cfg.Fleet = directoryFleet{fleet, slow}
	started, release := make(chan struct{}), make(chan struct{})
	cfg.Panes = changingHost{panes, started}
	wantPanes := 1
	calls := 0
	cfg.Folders = func([]string) []string {
		calls++
		if calls == 2 {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return nil
	}
	if paneLookup {
		wantPanes++
		src := filepath.Join(slow, "src")
		if err := os.Mkdir(src, 0700); err != nil {
			t.Fatal(err)
		}
		panes.handler = panesHandler([]*v1.Pane{{OrreryId: "listed", Cwd: src}})
		cfg.Fleet = directoryFleet{fleet, src}
		cfg.Folders = func([]string) []string { return nil }
		cfg.ProjectRoot = func(dir string) string {
			if dir == src {
				calls++
				// First pane, then saved session, then the repeated pane lookup.
				if calls == 3 {
					close(started)
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
			}
			return workspace.ProjectRoot(dir)
		}
	}
	done := make(chan error, 1)
	go func() { done <- fleetagent.Report(ctx, cfg) }()
	next := func() *fleetv1.ReportRequest {
		t.Helper()
		select {
		case req := <-fleet.reports:
			return req
		case <-ctx.Done():
			t.Fatal("report stalled during checkout discovery")
			return nil
		}
	}
	tick := func() {
		t.Helper()
		select {
		case w := <-clock.waits:
			w.ch <- time.Time{}
		case <-ctx.Done():
			t.Fatal("heartbeat clock stalled")
		}
	}
	tick()
	if next().GetHeartbeat() == nil || next().GetHealth() == nil {
		t.Fatal("missing initial heartbeat and health")
	}
	tick()
	if next().GetPane() == nil {
		t.Fatal("pane change blocked")
	}
	for range 6 {
		tick()
		if next().GetHealth() == nil {
			t.Fatal("expected health while checkout discovery is pending")
		}
	}
	close(release)
	hb := next().GetHeartbeat()
	if hb == nil || len(hb.Panes) != wantPanes {
		t.Fatal("heartbeat lost concurrent pane change")
	}
	if hb.Checkouts[slow] != slow {
		t.Fatalf("missing deep checkout after discovery resumed: %v", hb.Checkouts)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
