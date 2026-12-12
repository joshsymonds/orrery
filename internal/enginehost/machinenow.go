package enginehost

import (
	"context"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// MachineNow answers how a machine is doing now. It is not built yet: it is refused as unimplemented, naming the
// machine_now ruling tool that waits on it.
func (*MachineReads) MachineNow(context.Context, *v1.MachineNowRequest) (*v1.MachineNowResponse, error) {
	return nil, machineUnimplemented("MachineNow", "machine_now")
}
