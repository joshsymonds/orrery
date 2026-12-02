package store

import (
	"context"
	"errors"
	"time"
)

// HostHealth is one health message a host sent. ID numbers it in the order the controller stored it, Host is the orrery
// name of the host, HostTime the host's own clock when it built the message, and Received the controller's clock when
// it stored it. Health is the marshaled orrery.fleet.v1.Health the host sent.
type HostHealth struct {
	ID       int64
	Host     string
	HostTime time.Time
	Received time.Time
	Health   []byte
}

// errHealthInboxUnbuilt is what the health inbox's methods return until they are built.
var errHealthInboxUnbuilt = errors.New("the health inbox is not built yet")

// SaveHostHealth stores health as a new health message of host, sent at hostTime by the host's clock and received at
// received by the controller's. In the same write it prunes every host's rows received before received minus
// EventRetention. The marshaled health is stored as given.
func (s *Store) SaveHostHealth(ctx context.Context, host string, hostTime, received time.Time, health []byte) error {
	return errHealthInboxUnbuilt
}

// NewestHostHealth returns the newest health message stored for host, the one with the highest ID. The bool is false,
// with no error, when host has none.
func (s *Store) NewestHostHealth(ctx context.Context, host string) (HostHealth, bool, error) {
	return HostHealth{}, false, errHealthInboxUnbuilt
}

// NewestHostHealths returns the newest health message stored for every host, one to each host, in host order. It reads on
// the store's read connection and returns an error that matches ErrUnavailable when the store file is missing or the
// database is busy, as HostReports does.
func (r *Reader) NewestHostHealths(ctx context.Context) ([]HostHealth, error) {
	return nil, errHealthInboxUnbuilt
}
