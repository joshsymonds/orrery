package store

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// FleetMachine is a machine of the fleet as the runs on it measured it: its CPUs and its memory, and when it was last
// updated.
type FleetMachine struct {
	Machine  string
	CPUs     int
	MemBytes int64
	Updated  time.Time
}

// FleetWait is a request waiting for a machine with room for it, and when it arrived.
type FleetWait struct {
	Request string
	Arrival time.Time
}

// recordFleetMachine upserts the size the run reported of its machine, under the machine's name: the part of the run's
// Machine before its first /. The machine is updated at the run's end, or at the time of the write when the run has no
// end. A later report replaces it. It writes nothing unless the run reported both its CPUs and its memory.
func recordFleetMachine(ctx context.Context, queries *sqlcgen.Queries, run ProcessRun) error {
	if run.MachineCPUs <= 0 || run.MachineMemBytes <= 0 {
		return nil
	}
	machine, _, _ := strings.Cut(run.Machine, "/")
	updated := run.Ended
	if updated.IsZero() {
		updated = time.Now()
	}
	if err := queries.UpsertFleetMachine(ctx, sqlcgen.UpsertFleetMachineParams{
		Machine: machine, Cpus: int64(run.MachineCPUs), MemBytes: run.MachineMemBytes, Updated: updated.UnixMilli(),
	}); err != nil {
		return fmt.Errorf("record fleet machine %s: %w", machine, err)
	}
	return nil
}

// FleetMachines returns the fleet's machines, ordered by name.
func (s *Store) FleetMachines(ctx context.Context) ([]FleetMachine, error) {
	rows, err := sqlcgen.New(s.read).ListFleetMachines(ctx)
	if err != nil {
		return nil, fmt.Errorf("list fleet machines: %w", err)
	}
	machines := make([]FleetMachine, 0, len(rows))
	for _, row := range rows {
		machines = append(machines, FleetMachine{
			Machine: row.Machine, CPUs: int(row.Cpus), MemBytes: row.MemBytes, Updated: time.UnixMilli(row.Updated),
		})
	}
	return machines, nil
}

// AddFleetWait records that request waits for a machine, arrived at arrival, unless it already waits. It returns the
// arrival request keeps: the one it was first recorded with.
func (s *Store) AddFleetWait(ctx context.Context, request string, arrival time.Time) (time.Time, error) {
	var kept time.Time
	err := s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.InsertFleetWait(ctx, sqlcgen.InsertFleetWaitParams{
			Request: request, Arrival: arrival.UnixMilli(),
		}); err != nil {
			return fmt.Errorf("insert fleet wait %s: %w", request, err)
		}
		row, err := queries.GetFleetWait(ctx, request)
		if err != nil {
			return fmt.Errorf("read fleet wait %s: %w", request, err)
		}
		kept = time.UnixMilli(row.Arrival)
		return nil
	})
	if err != nil {
		return time.Time{}, err
	}
	return kept, nil
}

// RemoveFleetWait removes request's wait. A request that waits for no machine has none to remove, and that is no error.
func (s *Store) RemoveFleetWait(ctx context.Context, request string) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.DeleteFleetWait(ctx, request); err != nil {
			return fmt.Errorf("remove fleet wait %s: %w", request, err)
		}
		return nil
	})
}

// FleetWaits returns the fleet's waits, the earliest arrival first.
func (s *Store) FleetWaits(ctx context.Context) ([]FleetWait, error) {
	rows, err := sqlcgen.New(s.read).ListFleetWaits(ctx)
	if err != nil {
		return nil, fmt.Errorf("list fleet waits: %w", err)
	}
	waits := make([]FleetWait, 0, len(rows))
	for _, row := range rows {
		waits = append(waits, FleetWait{Request: row.Request, Arrival: time.UnixMilli(row.Arrival)})
	}
	return waits, nil
}
