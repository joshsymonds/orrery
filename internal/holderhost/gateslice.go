package holderhost

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/joshsymonds/orrery/internal/holder"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

// SetGateSliceWeight sets the CPUWeight and the IOWeight of holder.GateSlice on this machine to holder.GateCPUWeight and
// holder.GateIOWeight at runtime, each by running systemctl --user set-property --runtime. Each gate's scope runs in that
// slice and takes its weights, so they are set as a controller and a node agent start. Each weight is its own call, so a
// host that refuses one still takes the other. Failures are returned, joined, for the caller to log.
func SetGateSliceWeight(ctx context.Context) error {
	return setGateSliceWeight(ctx, hostexec.NewLocal())
}

// commander runs a program's argv, as hostexec.Host's Command does. A hostexec.Host satisfies it, and a test fakes it.
type commander interface {
	Command(ctx context.Context, call hostexec.CommandCall) ([]byte, error)
}

// setGateSliceWeight runs, through cmd, the systemctl --user set-property that sets each weight of the gate slice: the
// CPUWeight, then the IOWeight. It attempts both whatever the first returns, and joins their failures.
func setGateSliceWeight(ctx context.Context, cmd commander) error {
	weights := []string{
		"CPUWeight=" + strconv.Itoa(holder.GateCPUWeight),
		"IOWeight=" + strconv.Itoa(holder.GateIOWeight),
	}
	var errs []error
	for _, weight := range weights {
		argv := []string{"systemctl", "--user", "set-property", "--runtime", holder.GateSlice, weight}
		if _, err := cmd.Command(ctx, hostexec.CommandCall{Argv: argv}); err != nil {
			errs = append(errs, fmt.Errorf("holderhost: set gate slice %s: %w", weight, err))
		}
	}
	return errors.Join(errs...)
}
