package enginehost

import (
	"context"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/engine/v1"
)

// CommandMetrics answers how a command has run. It is not built yet: it is refused as unimplemented, naming the
// command_metrics ruling tool that waits on it.
func (*MachineReads) CommandMetrics(context.Context, *v1.CommandMetricsRequest) (*v1.CommandMetricsResponse, error) {
	return nil, machineUnimplemented("CommandMetrics", "command_metrics")
}
