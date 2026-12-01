package holder

import (
	"slices"
	"strings"
	"testing"

	"github.com/joshsymonds/orrery/internal/engine/proc"
)

// TestGateSliceParentIsAppSlice checks, by the slice naming, that the gate slice is a child of app.slice, where the
// conversations' scopes run: a dash in a slice's name separates it from its parent, so the parent of
// app-orrerygates.slice is app.slice.
func TestGateSliceParentIsAppSlice(t *testing.T) {
	stem := strings.TrimSuffix(GateSlice, ".slice")
	i := strings.LastIndex(stem, "-")
	if i < 0 {
		t.Fatalf("gate slice %s has no dash, so it names no parent slice", GateSlice)
	}
	if parent := stem[:i] + ".slice"; parent != "app.slice" {
		t.Errorf("parent of gate slice %s = %s, want app.slice", GateSlice, parent)
	}
}

// TestGateSliceGateScopeArgvNamesTheSliceWithoutWeight checks that a gate's scope names GateSlice with --slice and takes
// no CPU weight of its own, so it runs in the gate slice at the slice's weight.
func TestGateSliceGateScopeArgvNamesTheSliceWithoutWeight(t *testing.T) {
	const scope = "/synthetic/systemd-run"
	cfg := LaunchConfig{
		Scope:     scope,
		Session:   testSession,
		Child:     proc.Config{Path: "/synthetic/child"},
		GateLimit: launchGateLimit,
	}
	prog, argv := holderCommand(cfg, "/synthetic/orrery", "/synthetic/state", scopeUnit(testSession, testScopeNonce))
	if prog != scope {
		t.Fatalf("program = %q, want the scope %q", prog, scope)
	}
	i := slices.Index(argv, "--slice")
	if i < 0 || i+1 >= len(argv) || argv[i+1] != GateSlice {
		t.Errorf("gate scope argv %q, want --slice %s", argv, GateSlice)
	}
	for _, arg := range argv {
		if strings.Contains(arg, "CPUWeight") {
			t.Errorf("gate scope argv %q takes a CPU weight, want the gate slice's alone", argv)
		}
	}
}
