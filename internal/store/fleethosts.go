package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// FleetHostState is the state of a host of a class as the fleet keeps it: Launching while its launch runs, Live once it
// is listed, and Gone once it is retired or lost.
type FleetHostState string

// The states a fleet host can be in.
const (
	FleetHostLaunching FleetHostState = "launching"
	FleetHostLive      FleetHostState = "live"
	FleetHostGone      FleetHostState = "gone"
)

// FleetHost is a host of a launched class as the fleet keeps it: its Name and Class, its State, the CPUs, memory, GPUs
// and video memory it was listed with, and when it was listed. Listed is zero until the host is listed. A zero CPUs,
// MemBytes, GPUs or VRAMBytes is not known: no run has reported that size yet.
type FleetHost struct {
	Name      string
	Class     string
	State     FleetHostState
	CPUs      int
	MemBytes  int64
	GPUs      int
	VRAMBytes int64
	Listed    time.Time
}

// ErrFleetHostNotFound is returned when no fleet host has the name asked for.
var ErrFleetHostNotFound = errors.New("fleet host not found")

// PutFleetHost records host, replacing the row of its name. It fails when host's State is not one of the FleetHostState
// values.
func (s *Store) PutFleetHost(ctx context.Context, host FleetHost) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		if err := queries.UpsertFleetHost(ctx, sqlcgen.UpsertFleetHostParams{
			Name: host.Name, Class: host.Class, State: string(host.State),
			Cpus: sizeColumn(int64(host.CPUs)), MemBytes: sizeColumn(host.MemBytes),
			Gpus: sizeColumn(int64(host.GPUs)), VramBytes: sizeColumn(host.VRAMBytes), Listed: unixMilli(host.Listed),
		}); err != nil {
			return fmt.Errorf("record fleet host %s: %w", host.Name, err)
		}
		return nil
	})
}

// SetFleetHostState sets the state of the host named name, and when it was listed: a host that is moved to gone keeps
// the listed time it was given. It returns ErrFleetHostNotFound when no host has the name.
func (s *Store) SetFleetHostState(ctx context.Context, name string, state FleetHostState, listed time.Time) error {
	return s.write(ctx, func(queries *sqlcgen.Queries) error {
		rows, err := queries.SetFleetHostState(ctx, sqlcgen.SetFleetHostStateParams{
			State: string(state), Listed: unixMilli(listed), Name: name,
		})
		if err != nil {
			return fmt.Errorf("set state of fleet host %s: %w", name, err)
		}
		if rows == 0 {
			return fmt.Errorf("set state of fleet host %s: %w", name, ErrFleetHostNotFound)
		}
		return nil
	})
}

// FleetHosts returns the fleet's hosts, ordered by name.
func (s *Store) FleetHosts(ctx context.Context) ([]FleetHost, error) {
	rows, err := sqlcgen.New(s.read).ListFleetHosts(ctx)
	if err != nil {
		return nil, fmt.Errorf("list fleet hosts: %w", err)
	}
	hosts := make([]FleetHost, 0, len(rows))
	for _, row := range rows {
		hosts = append(hosts, FleetHost{
			Name: row.Name, Class: row.Class, State: FleetHostState(row.State),
			CPUs: int(sizeOf(row.Cpus)), MemBytes: sizeOf(row.MemBytes),
			GPUs: int(sizeOf(row.Gpus)), VRAMBytes: sizeOf(row.VramBytes), Listed: timeOfMilli(row.Listed),
		})
	}
	return hosts, nil
}

// recordFleetHostSize sets the size the run reported of the fleet host it ran on, the host named by its MachineInstance:
// its CPUs, memory, GPUs and video memory. It writes nothing unless the run names an instance and reported both its CPUs
// and its memory, the size recordFleetMachine needs, and nothing when no fleet host has the instance's name.
func recordFleetHostSize(ctx context.Context, queries *sqlcgen.Queries, run ProcessRun) error {
	if run.MachineInstance == "" || run.MachineCPUs <= 0 || run.MachineMemBytes <= 0 {
		return nil
	}
	if _, err := queries.SizeFleetHost(ctx, sqlcgen.SizeFleetHostParams{
		Cpus: sizeColumn(int64(run.MachineCPUs)), MemBytes: sizeColumn(run.MachineMemBytes),
		Gpus: sizeColumn(int64(run.MachineGPUs)), VramBytes: sizeColumn(run.MachineVRAMBytes),
		Name: run.MachineInstance,
	}); err != nil {
		return fmt.Errorf("size fleet host %s: %w", run.MachineInstance, err)
	}
	return nil
}

// sizeColumn returns the column holding v, or NULL when v is zero, which means the size is not known.
func sizeColumn(v int64) sql.NullInt64 {
	if v == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: v, Valid: true}
}

// sizeOf returns the size a column holds, or zero when it is NULL.
func sizeOf(column sql.NullInt64) int64 {
	if !column.Valid {
		return 0
	}
	return column.Int64
}
