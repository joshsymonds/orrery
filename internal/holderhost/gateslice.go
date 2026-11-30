package holderhost

import (
	"context"
	"fmt"
	"strconv"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// SetGateSliceWeight sets the CPUWeight of holder.GateSlice on this machine to holder.GateCPUWeight at runtime, by
// running systemctl --user set-property --runtime. Each gate's scope runs in that slice and takes its weight, so the
// weight is set as a controller and a node agent start. A failure is returned for the caller to log.
func SetGateSliceWeight(ctx context.Context) error {
	return setGateSliceWeight(ctx, hostexec.NewLocal())
}

// commander runs a program's argv, as hostexec.Host's Command does. A hostexec.Host satisfies it, and a test fakes it.
type commander interface {
	Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error)
}

// setGateSliceWeight runs the systemctl --user set-property that SetGateSliceWeight names, through cmd.
func setGateSliceWeight(ctx context.Context, cmd commander) error {
	argv := []string{
		"systemctl", "--user", "set-property", "--runtime",
		holder.GateSlice, "CPUWeight=" + strconv.Itoa(holder.GateCPUWeight),
	}
	if _, err := cmd.Command(ctx, hostexec.CommandCall{Argv: argv}); err != nil {
		return fmt.Errorf("holderhost: set gate slice weight: %w", err)
	}
	return nil
}
