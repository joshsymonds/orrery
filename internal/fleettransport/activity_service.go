package fleettransport

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
)

// wireActivity offers this service its exclusion owner for its own private
// root. Only a spot destination whose installation supplied a trusted proof
// intent gets one. The owner shares the service's authenticated worker and
// busy root, the exact boot of the authenticated host, and the trusted clock.
// Every other start leaves the owner nil, so the service refuses exclusion and
// ordinary startup continues unchanged.
func (s *OwnerService) wireActivity(cfg WorkerConfig) {
	if s == nil || cfg.Spot == nil || cfg.Proof == nil || cfg.Runtime == nil ||
		s.auth == nil || s.auth.Clock == nil || s.busy == nil || s.busy.root != cfg.PrivateRoot {
		return
	}
	session := cfg.Spot.SessionID()
	connection, err := activityConnection(session)
	if err != nil {
		return
	}
	inventory, err := NewActivityInventory(cfg.PrivateRoot, cfg.Runtime, s.auth, cfg.Proof)
	if err != nil {
		return
	}
	owner, err := NewActivityOwner(cfg.PrivateRoot, s.host.BootID, connection, inventory, s.auth.Clock.Now)
	if err != nil {
		return
	}
	s.activity = owner
}

// activityConnection names the owner-route connection of this service process.
// It binds the authenticated spot session and a fresh nonce, so a restarted
// owner process on the same boot never reads an earlier lease as current.
func activityConnection(session string) (uint64, error) {
	if session == "" {
		return 0, ErrActivityRefused
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return 0, fmt.Errorf("activity connection nonce: %w", err)
	}
	sum := sha256.Sum256(append([]byte("orrery-activity-connection/1 "+session+" "), nonce[:]...))
	connection := binary.BigEndian.Uint64(sum[:8])
	if connection == 0 {
		return 0, ErrActivityRefused
	}
	return connection, nil
}
