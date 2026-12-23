// Package knowledge records what the roles of a Design learn and reads it back within each role's commission.
//
// It works on a Design in memory. The caller decides that the actor is still responsible and that the operation is
// current and new, writes the History entry, and persists the result.
package knowledge

import "errors"

var (
	// ErrInvalid reports a malformed request, which no actor could make.
	ErrInvalid = errors.New("invalid request")
	// ErrNotFound reports a reference to something the Design does not hold.
	ErrNotFound = errors.New("not found")
	// ErrForbidden reports a request that falls outside the actor's commission.
	ErrForbidden = errors.New("not permitted")
)

const (
	director    = "Director"
	engineer    = "Engineer"
	implementer = "Implementer"
	reviewer    = "Reviewer"
	shipper     = "Shipper"
)
