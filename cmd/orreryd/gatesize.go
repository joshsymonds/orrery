package main

import (
	"context"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/grants"
	"github.com/joshsymonds/orrery/internal/store"
)

// gateExpect returns the Expect the grants broker sizes a gate with: the size of the gate's command as st's process
// runs measured it (see store.Store.CommandSize), read for the gate's task of its epic, and for its project when the
// task has no uncrowded measured run of the command. The size comes from the newest 10 measured runs that ran
// uncrowded, each load at most 100 percent of its machine's CPUs: a measured command gives its peak, its video memory,
// the CPU time, run time, work and GPUs of its run with the most cores, and the machine and instance its newest run of
// any outcome ran on, which is the machine the gate is judged on. An unmeasured command, one with no uncrowded measured
// run, gives only that machine and instance, empty when it never ran, so the gate is judged there as an unsized
// request is, by that machine's reading (see grants.Plan).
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
		return grants.Expectation{
			PeakBytes: size.PeakBytes, CPUUsec: size.CPUUsec, RunUsec: size.RunUsec, WorkUsec: size.WorkUsec,
			Measured: size.Measured, Machine: size.Machine, GPU: size.GPU, VRAMBytes: size.VRAMBytes,
			Instance: size.Instance,
		}, nil
	}
}

// gateStallPoint returns the StallPoint the grants broker reads a request's command with: the largest stall of the
// newest passing runs of its command, on any machine, as st's process runs recorded it (see
// store.Store.CommandStallPoint). The command is keyed by its argv and workspace as its runs were recorded, and the
// stall point of a command never run is zero.
func gateStallPoint(
	st *store.Store,
) func(ctx context.Context, project string, argv []string, workspace string) (time.Duration, int, error) {
	return func(ctx context.Context, project string, argv []string, workspace string) (time.Duration, int, error) {
		return st.CommandStallPoint(ctx, project, store.CommandKey(argv, workspace))
	}
}
