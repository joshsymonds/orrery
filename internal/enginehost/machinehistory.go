package enginehost

import (
	"context"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// MachineHistory answers how a machine has done over a window. It is not built yet: it is refused as unimplemented,
// naming the machine_history ruling tool that waits on it.
func (*MachineReads) MachineHistory(context.Context, *v1.MachineHistoryRequest) (*v1.MachineHistoryResponse, error) {
	return nil, machineUnimplemented("MachineHistory", "machine_history")
}
