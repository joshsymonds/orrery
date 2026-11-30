package store

import (
	"context"
	"errors"
	"time"
)

// errHostReportsNotYet is what the host report methods return until their bodies are written.
var errHostReportsNotYet = errors.New("host reports: not implemented yet")

// HostReport is the last heartbeat a host reported. Host is the orrery name of the host, Heard the time the controller
// last heard from it, and Heartbeat the marshaled orrery.fleet.v1.Heartbeat it sent.
type HostReport struct {
	Host      string
	Heard     time.Time
	Heartbeat []byte
}

// SaveHostReport stores heartbeat as the last heartbeat of host, heard at heard, replacing the one stored before. The
// marshaled heartbeat is stored as given.
func (s *Store) SaveHostReport(_ context.Context, _ string, _ time.Time, _ []byte) error {
	return errHostReportsNotYet
}

// HostReport returns the last heartbeat stored for host. The bool is false, with no error, when host has never
// reported.
func (s *Store) HostReport(_ context.Context, _ string) (HostReport, bool, error) {
	return HostReport{}, false, errHostReportsNotYet
}

// HostReports returns the last heartbeat stored for every host, in host order. It reads on the store's read connection
// and returns an error that matches ErrUnavailable when the store file is missing or the database is busy.
func (r *Reader) HostReports(_ context.Context) ([]HostReport, error) {
	return nil, errHostReportsNotYet
}
