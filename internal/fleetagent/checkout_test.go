package fleetagent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/gen/orrery/v1/orreryv1connect"
)

type emptyCheckoutPanes struct{ orreryv1connect.PanesClient }

func (emptyCheckoutPanes) List(
	context.Context,
	*connect.Request[v1.PanesListRequest],
) (*connect.Response[v1.PanesListResponse], error) {
	return connect.NewResponse(&v1.PanesListResponse{}), nil
}

func checkoutDir(tb testing.TB, path string) string {
	tb.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		tb.Fatal(err)
	}
	return path
}

func BenchmarkHeartbeatSessionDirs(b *testing.B) {
	r := reporter{panes: emptyCheckoutPanes{}}
	base := b.TempDir()
	for i := range 10 {
		r.cfg.Roots = append(r.cfg.Roots, checkoutDir(b, filepath.Join(base, fmt.Sprint(i))))
	}
	for i := range 1000 {
		r.hints.Dirs = append(r.hints.Dirs, filepath.Join(base, "9", "missing", fmt.Sprint(i)))
	}
	for b.Loop() {
		if _, err := r.buildHeartbeat(b.Context(), r.discoverCheckouts()); err != nil {
			b.Fatal(err)
		}
	}
}

// Adding unrelated roots must not multiply the cost of resolving stale directories.
func TestHeartbeatSessionDirsScale(t *testing.T) {
	r := reporter{panes: emptyCheckoutPanes{}}
	base := t.TempDir()
	for i := range 100 {
		r.hints.Dirs = append(r.hints.Dirs, filepath.Join(base, "missing", fmt.Sprint(i)))
	}
	build := func() {
		if _, err := r.buildHeartbeat(t.Context(), r.discoverCheckouts()); err != nil {
			t.Fatal(err)
		}
	}
	r.cfg.Roots = []string{base}
	one := testing.AllocsPerRun(2, build)
	for i := range 9 {
		r.cfg.Roots = append(r.cfg.Roots, checkoutDir(t, filepath.Join(base, fmt.Sprint(i))))
	}
	if many := testing.AllocsPerRun(2, build); many > 2*one {
		t.Fatalf("100 stale paths with 10 roots took %.0f allocations, one root took %.0f", many, one)
	}
}
