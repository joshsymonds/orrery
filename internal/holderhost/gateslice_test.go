package holderhost

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// gateSliceCommander is a commander that records the argv of its call and returns err for it.
type gateSliceCommander struct {
	argv []string
	err  error
}

// Command records call's argv and returns the commander's error.
func (c *gateSliceCommander) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	c.argv = call.Argv
	return nil, c.err
}

// TestGateSliceSetWeightRunsSetPropertyOnTheSlice checks that the gate slice's weight is set at runtime to 20 by
// systemctl --user set-property on holder.GateSlice, through the command.
func TestGateSliceSetWeightRunsSetPropertyOnTheSlice(t *testing.T) {
	c := &gateSliceCommander{}
	if err := setGateSliceWeight(t.Context(), c); err != nil {
		t.Fatalf("setGateSliceWeight: %v", err)
	}
	want := []string{"systemctl", "--user", "set-property", "--runtime", holder.GateSlice, "CPUWeight=20"}
	if !slices.Equal(c.argv, want) {
		t.Errorf("command argv = %q, want %q", c.argv, want)
	}
}

// TestGateSliceSetWeightReturnsTheCommandError checks that a failed command is returned, so the caller can log it.
func TestGateSliceSetWeightReturnsTheCommandError(t *testing.T) {
	boom := errors.New("no user bus")
	err := setGateSliceWeight(t.Context(), &gateSliceCommander{err: boom})
	if !errors.Is(err, boom) {
		t.Errorf("setGateSliceWeight error = %v, want one that wraps %v", err, boom)
	}
}
