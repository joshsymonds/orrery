package enginehost

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/hostexec"
	"github.com/joshsymonds/orrery/internal/proof"
)

type discoveryCheckouts struct {
	hostexec.Host
	roots []string
}

func (h *discoveryCheckouts) MkdirTemp(ctx context.Context, dir, pattern string) (string, error) {
	root, err := h.Host.MkdirTemp(ctx, dir, pattern)
	if err == nil && strings.HasPrefix(pattern, "proof-discover-") {
		h.roots = append(h.roots, root)
	}
	return root, err
}

// Observe real discovery in isolated linked Git worktrees. Do not let the
// discovery cache or a shared directory manufacture the equivalence.
func TestProofMeasurementAcrossCheckouts(t *testing.T) {
	project, req, auth := measuredRecipe(t, false)
	host := &discoveryCheckouts{Host: hostexec.NewLocal()}
	project.Hosts = hostexec.Map{project.Pin.Host: host}
	project.Discovery = nil
	project.inventory = nil
	a, err := project.Resolve(t.Context(), auth, req)
	if err != nil {
		t.Fatal(err)
	}
	project.Pin.Authority = "second receiver"
	b, err := project.Resolve(t.Context(), auth, req)
	if err != nil {
		t.Fatal(err)
	}
	if len(host.roots) != 2 || host.roots[0] == host.roots[1] {
		t.Fatalf("expected two distinct workspaces, got %v", host.roots)
	}
	measurement := proof.Measurement(a.Actual)
	if measurement == nil || !slices.Equal(measurement, proof.Measurement(b.Actual)) ||
		a.Actual.Digest == b.Actual.Digest {
		t.Fatal("physical measurements must agree but authority seals must differ")
	}
}
