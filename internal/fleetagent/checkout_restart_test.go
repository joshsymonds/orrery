package fleetagent

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1/fleetv1connect"
	"github.com/joshsymonds/orrery/internal/node"
)

type checkoutFleet struct {
	fleetv1connect.FleetClient
	dirs []string
}

func (f *checkoutFleet) Report(
	context.Context,
	*connect.Request[fleetv1.ReportRequest],
) (*connect.Response[fleetv1.ReportResponse], error) {
	return connect.NewResponse(&fleetv1.ReportResponse{SessionDirs: f.dirs}), nil
}

type checkoutHost struct{ node.HostPanes }

func (checkoutHost) Handler() http.Handler { return http.NotFoundHandler() }

func TestHeartbeatNestedCheckoutRestart(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outer := checkoutDir(t, filepath.Join(base, "outer"))
	checkoutDir(t, filepath.Join(outer, ".git"))
	nested := checkoutDir(t, filepath.Join(outer, "sub", "nested"))
	marker := checkoutDir(t, filepath.Join(nested, ".git"))
	dir := checkoutDir(t, filepath.Join(nested, "src"))
	fleet := &checkoutFleet{dirs: []string{dir}}
	cfg := Config{Roots: []string{base}, StateDir: t.TempDir(), Panes: checkoutHost{}, Fleet: fleet}
	start := func() *reporter {
		r := newReporter(cfg)
		r.panes = emptyCheckoutPanes{}
		return r
	}
	check := func(r *reporter, want string) {
		t.Helper()
		hb, failure := r.buildHeartbeat(t.Context(), r.discoverCheckouts())
		if failure != nil {
			t.Fatal(failure)
		}
		if hb.Checkouts[outer] != outer || hb.Checkouts[nested] != want {
			t.Fatalf("nested checkout = %q, want %q in %v", hb.Checkouts[nested], want, hb.Checkouts)
		}
	}
	r := start()
	r.heartbeat(t.Context(), r.discoverCheckouts())
	check(r, nested)
	check(start(), nested)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	check(start(), "")
	checkoutDir(t, marker)
	fleet.dirs = nil
	r.heartbeat(t.Context(), r.discoverCheckouts())
	check(start(), "")
}

func TestMissingNestedCheckoutRestart(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outer := checkoutDir(t, filepath.Join(base, "outer"))
	checkoutDir(t, filepath.Join(outer, ".git"))
	inner := checkoutDir(t, filepath.Join(outer, "vendor", "inner"))
	checkoutDir(t, filepath.Join(inner, ".git"))
	cfg := Config{
		Roots:    []string{base},
		StateDir: t.TempDir(),
		Panes:    checkoutHost{},
		Fleet:    &checkoutFleet{dirs: []string{outer, inner}},
	}
	start := func() *reporter { r := newReporter(cfg); r.panes = emptyCheckoutPanes{}; return r }
	r := start()
	r.heartbeat(t.Context(), r.discoverCheckouts())
	r.heartbeat(t.Context(), r.discoverCheckouts())
	if err := os.Rename(inner, inner+"-away"); err != nil {
		t.Fatal(err)
	}
	r = start()
	hb, err := r.buildHeartbeat(t.Context(), r.discoverCheckouts())
	if err != nil {
		t.Fatal(err)
	}
	if hb.Checkouts[inner] != inner || hb.Checkouts[outer] != outer {
		t.Fatalf("missing nested history would inherit parent in %v", hb.Checkouts)
	}

	checkoutDir(t, inner)
	if scan := r.discoverCheckouts(); scan.checkouts[inner] != "" {
		t.Fatalf("recreated ordinary directory retained stale checkout in %v", scan.checkouts)
	}
}

type inspectingFleet struct {
	*checkoutFleet
	inspect func(*fleetv1.Heartbeat)
}

func (f inspectingFleet) Report(
	ctx context.Context,
	req *connect.Request[fleetv1.ReportRequest],
) (*connect.Response[fleetv1.ReportResponse], error) {
	f.inspect(req.Msg.GetHeartbeat())
	return f.checkoutFleet.Report(ctx, req)
}

func TestPaneOnlyCheckoutRestart(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outer := filepath.Join(base, "outer")
	inner := filepath.Join(outer, "vendor", "inner")
	checkoutDir(t, filepath.Join(outer, ".git"))
	marker := checkoutDir(t, filepath.Join(inner, ".git"))
	src := checkoutDir(t, filepath.Join(inner, "src"))
	cfg := Config{Roots: []string{base}, StateDir: t.TempDir(), Panes: checkoutHost{}}
	restart := func() {
		t.Helper()
		scan := newReporter(cfg).discoverCheckouts()
		if scan.checkouts[outer] != outer || scan.checkouts[inner] != inner {
			t.Errorf("restart without pane would merge inner into outer: %v", scan.checkouts)
		}
	}
	sent := false
	cfg.Fleet = inspectingFleet{&checkoutFleet{}, func(hb *fleetv1.Heartbeat) {
		sent = true
		if hb.Checkouts[inner] != inner {
			t.Fatalf("pane checkout missing: %v", hb.Checkouts)
		}
		restart()
	}}
	r := newReporter(cfg)
	r.panes = emptyCheckoutPanes{}
	snap := node.PaneSnapshot{ID: "only"}
	snap.Fields.Dir = src
	r.remember(snap)
	r.heartbeat(t.Context(), r.discoverCheckouts())
	if !sent {
		t.Fatal("missing heartbeat")
	}
	restart()
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if scan := newReporter(cfg).discoverCheckouts(); scan.checkouts[inner] != "" {
		t.Fatalf("stale root: %v", scan.checkouts)
	}
}

func TestHeartbeatRepeatedListing(t *testing.T) {
	snap := node.PaneSnapshot{ID: "busy"}
	snap.Fields.Dir = "/repo/src"
	listing := node.PaneEvent{Full: true, Listing: []node.PaneSnapshot{snap}}
	sent := false
	cfg := Config{Panes: checkoutHost{}, Fleet: inspectingFleet{&checkoutFleet{}, func(hb *fleetv1.Heartbeat) {
		sent = true
		if len(hb.Panes) != 1 || hb.Checkouts["/repo"] != "/repo" {
			t.Errorf("incomplete heartbeat: %v", hb)
		}
	}}}
	r := newReporter(cfg)
	r.panes = emptyCheckoutPanes{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if err := r.watchEvent(ctx, listing); err != nil {
		t.Fatal(err)
	}
	// Every negative lookup lasts past the next full listing. Bound the
	// counterexample by attempts so a regression cannot hang the suite.
	lookups := 0
	r.cfg.ProjectRoot = func(dir string) string {
		switch dir {
		case "/repo":
			return dir
		case snap.Fields.Dir:
			lookups++
			if lookups > 2 {
				cancel()
			} else if err := r.watchEvent(ctx, listing); err != nil {
				t.Fatal(err)
			}
		}
		return ""
	}
	r.heartbeat(ctx, r.discoverCheckouts())
	if !sent {
		t.Fatalf("unchanged listings starved the heartbeat across %d lookups", lookups)
	}
}

func TestSessionSubdirectoryRestart(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outer := filepath.Join(base, "outer")
	inner := filepath.Join(outer, "vendor", "inner")
	checkoutDir(t, filepath.Join(outer, ".git"))
	marker := checkoutDir(t, filepath.Join(inner, ".git"))
	src := checkoutDir(t, filepath.Join(inner, "src"))
	fleet := &checkoutFleet{dirs: []string{src}}
	cfg := Config{Roots: []string{base}, StateDir: t.TempDir(), Panes: checkoutHost{}, Fleet: fleet}
	r := newReporter(cfg)
	r.panes = emptyCheckoutPanes{}
	r.heartbeat(t.Context(), r.discoverCheckouts())
	check := func() {
		t.Helper()
		roots := newReporter(cfg).discoverCheckouts().checkouts
		if roots[outer] != outer || roots[inner] != inner {
			t.Errorf("restart after losing src merged the session checkout into outer: %v", roots)
		}
	}
	r.cfg.Fleet = inspectingFleet{fleet, func(hb *fleetv1.Heartbeat) {
		if hb.Checkouts[inner] != inner {
			t.Fatal("missing inner checkout before restart")
		}
		if err := os.Remove(src); err != nil {
			t.Fatal(err)
		}
		check()
	}}
	r.heartbeat(t.Context(), r.discoverCheckouts())
	check()
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	if scan := newReporter(cfg).discoverCheckouts(); scan.checkouts[inner] != "" {
		t.Fatalf("retained stale checkout in %v", scan.checkouts)
	}
}
