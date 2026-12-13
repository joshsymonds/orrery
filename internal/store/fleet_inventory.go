package store

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// FleetInventory is one controller snapshot, before any interpretation of the
// reported names, protobufs or timestamps. It includes gone rows.
type FleetInventory struct {
	Hosts   []FleetHost
	Reports []HostReport
	Health  []HostHealth
}

// FleetInventory reads all three inventories in one read-only transaction.
// Missing, busy or pre-fleet stores return ErrUnavailable, not an empty fleet.
func (r *Reader) FleetInventory(ctx context.Context) (FleetInventory, error) {
	var snapshot FleetInventory
	var preFleet bool
	err := r.readEngineDB(ctx, func(tx sqlcgen.DBTX) error {
		ready, err := fleetSchemaReady(ctx, tx)
		if err != nil {
			return err
		}
		if !ready {
			preFleet = true
			return nil
		}
		queries := sqlcgen.New(tx)
		hosts, err := queries.ListFleetHosts(ctx)
		if err != nil {
			return fmt.Errorf("list fleet hosts: %w", err)
		}
		reports, err := queries.ListHostReports(ctx)
		if err != nil {
			return fmt.Errorf("list host reports: %w", err)
		}
		health, err := queries.ListNewestHostHealth(ctx)
		if err != nil {
			return fmt.Errorf("list newest host health: %w", err)
		}
		for _, row := range hosts {
			snapshot.Hosts = append(snapshot.Hosts, FleetHost{
				Name: row.Name, Class: row.Class, State: FleetHostState(row.State),
				CPUs: int(sizeOf(row.Cpus)), MemBytes: sizeOf(row.MemBytes),
				GPUs: int(sizeOf(row.Gpus)), VRAMBytes: sizeOf(row.VramBytes), Listed: timeOfMilli(row.Listed),
			})
		}
		for _, row := range reports {
			snapshot.Reports = append(snapshot.Reports, hostReportOf(row))
		}
		for _, row := range health {
			snapshot.Health = append(snapshot.Health, hostHealthOf(row))
		}
		return nil
	})
	// Don't let ErrUnavailable mask an error ending the read or closing the database.
	if err == nil && preFleet {
		return FleetInventory{}, ErrUnavailable
	}
	return snapshot, err
}

// Only an applied Goose version with the corresponding inventory tables can
// establish that the snapshot predates the fleet. A missing table alone could
// equally mean a damaged controller. Never run the migration provider here.
func fleetSchemaReady(ctx context.Context, tx sqlcgen.DBTX) (bool, error) {
	const (
		reportsVersion = 173
		healthVersion  = 187
		fleetVersion   = 221
	)
	var version int64
	var reports, health, hosts bool
	err := tx.QueryRowContext(ctx, `SELECT max(version_id),
		EXISTS (SELECT 1 FROM sqlite_schema WHERE type='table' AND name='host_reports'),
		EXISTS (SELECT 1 FROM sqlite_schema WHERE type='table' AND name='host_health'),
		EXISTS (SELECT 1 FROM sqlite_schema WHERE type='table' AND name='fleet_hosts')
		FROM goose_db_version WHERE is_applied=1`).Scan(&version, &reports, &health, &hosts)
	if err != nil {
		return false, fmt.Errorf("read fleet schema: %w", err)
	}
	if version <= 0 || reports != (version >= reportsVersion) || health != (version >= healthVersion) ||
		hosts != (version >= fleetVersion) {
		return false, fmt.Errorf("inconsistent fleet schema at migration %d", version)
	}
	return hosts, nil
}
