package store

import (
	"context"
	"errors"
	"time"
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
// and video memory it was listed with, and when it was listed. Listed is zero until the host is listed.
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

// errFleetHostsNotBuilt is returned by the fleet host methods until they are built.
var errFleetHostsNotBuilt = errors.New("fleet hosts: not built yet")

// PutFleetHost records host, replacing the row of its name. It is a stub, not built yet: it returns an error.
func (s *Store) PutFleetHost(_ context.Context, _ FleetHost) error {
	return errFleetHostsNotBuilt
}

// SetFleetHostState sets the state of the host named name, and when it was listed. It is a stub, not built yet: it
// returns an error.
func (s *Store) SetFleetHostState(_ context.Context, _ string, _ FleetHostState, _ time.Time) error {
	return errFleetHostsNotBuilt
}

// FleetHosts returns the fleet's hosts, ordered by name. It is a stub, not built yet: it returns an error.
func (s *Store) FleetHosts(_ context.Context) ([]FleetHost, error) {
	return nil, errFleetHostsNotBuilt
}
