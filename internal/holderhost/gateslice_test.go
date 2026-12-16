package holderhost

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// gateSliceCommander is a commander that records the argv of each call, in order, and returns err for each.
type gateSliceCommander struct {
	calls [][]string
	err   error
}

// Command records call's argv and returns the commander's error.
func (c *gateSliceCommander) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	c.calls = append(c.calls, call.Argv)
	return nil, c.err
}

// TestGateSliceSetWeightRunsSetPropertyOnTheSlice checks that the gate slice's CPU and I/O weights are set at runtime,
// each by systemctl --user set-property on holder.GateSlice, through the command.
func TestGateSliceSetWeightRunsSetPropertyOnTheSlice(t *testing.T) {
	c := &gateSliceCommander{}
	if err := setGateSliceWeight(t.Context(), c); err != nil {
		t.Fatalf("setGateSliceWeight: %v", err)
	}
	want := [][]string{
		{"systemctl", "--user", "set-property", "--runtime", holder.GateSlice, "CPUWeight=20"},
		{"systemctl", "--user", "set-property", "--runtime", holder.GateSlice, "IOWeight=20"},
	}
	if len(c.calls) != len(want) {
		t.Fatalf("command calls = %q, want %q", c.calls, want)
	}
	for i := range want {
		if !slices.Equal(c.calls[i], want[i]) {
			t.Errorf("command call %d argv = %q, want %q", i, c.calls[i], want[i])
		}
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

// failFirstCommander fails its first call with err and succeeds after it.
type failFirstCommander struct {
	gateSliceCommander
}

// Command records the call, fails the first one with the commander's error, and succeeds the rest.
func (c *failFirstCommander) Command(_ context.Context, call hostexec.CommandCall) ([]byte, error) {
	first := len(c.calls) == 0
	c.calls = append(c.calls, call.Argv)
	if first {
		return nil, c.err
	}
	return nil, nil
}

// TestGateSliceSetWeightSetsIOWeightWhenCPUWeightFails checks that a host which refuses the CPU weight still gets the
// I/O weight set, since each weight is its own call, and that the refusal is returned for the caller to log.
func TestGateSliceSetWeightSetsIOWeightWhenCPUWeightFails(t *testing.T) {
	boom := errors.New("CPUWeight refused")
	c := &failFirstCommander{gateSliceCommander{err: boom}}
	err := setGateSliceWeight(t.Context(), c)
	if !errors.Is(err, boom) {
		t.Errorf("setGateSliceWeight error = %v, want one that wraps %v", err, boom)
	}
	if len(c.calls) != 2 {
		t.Fatalf("command calls = %q, want both the CPU and the I/O weight attempted", c.calls)
	}
	if got := c.calls[1][len(c.calls[1])-1]; got != "IOWeight=20" {
		t.Errorf("second call sets %q, want IOWeight=20", got)
	}
}
