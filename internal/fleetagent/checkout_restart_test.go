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
