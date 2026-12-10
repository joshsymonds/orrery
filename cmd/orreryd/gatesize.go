package main

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// gateExpect returns the Expect the grants broker sizes a gate with: the size of the gate's command as st's process
// runs measured it (see store.Store.CommandSize), read for the gate's task of its epic, and for its project when the
// task has no measured run of the command. A measured command gives its peak, its CPU time, its run time, the work a
// box reported and the machine its measured run ran on, which is the machine the gate is judged on. An unmeasured
// command gives only the machine its latest run reported, empty when it never ran, so the gate takes that machine's
// unsized turn.
func gateExpect(
	st *store.Store,
) func(ctx context.Context, project, epic, task string, kind grants.Kind, argv []string) (grants.Expectation, error) {
	return func(
		ctx context.Context, project, epic, task string, _ grants.Kind, argv []string,
	) (grants.Expectation, error) {
		size, err := st.CommandSize(ctx, project, epic, task, argv)
		if err != nil {
			return grants.Expectation{}, fmt.Errorf("read expected cost: %w", err)
		}
		if !size.Measured {
			return grants.Expectation{Machine: size.Machine}, nil
		}
		return grants.Expectation{
			PeakBytes: size.PeakBytes, CPUUsec: size.CPUUsec, RunUsec: size.RunUsec, WorkUsec: size.WorkUsec,
			Measured: true, Machine: size.Machine,
		}, nil
	}
}
