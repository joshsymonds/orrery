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
// Missing or busy stores return ErrUnavailable, not an empty fleet.
func (r *Reader) FleetInventory(ctx context.Context) (FleetInventory, error) {
	var snapshot FleetInventory
	err := r.readEngineDB(ctx, func(tx sqlcgen.DBTX) error {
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
	return snapshot, err
}
