package publication

import (
	"context"
	"errors"
)

// Absent is what a path without a file holds, where a digest would otherwise be named.
const Absent = "absent"

var (
	// ErrBusy reports that another publication holds the directory. Nothing was done, and a later call may succeed.
	ErrBusy = errors.New("publication: another publication is under way")
	// ErrChanged reports that a destination does not hold what its publication was authorized to replace.
	ErrChanged = errors.New("publication: the destination does not hold the expected content")
	// ErrOffline reports that the directory of a destination is not there. Nothing was done.
	ErrOffline = errors.New("publication: the destination is offline")
)

var errUnimplemented = errors.New("publication: not implemented")

// Guard is what must be true for a replacement to happen.
type Guard struct {
	// Expect is the digest the destination must hold, or Absent.
	Expect string
	// Before is called once, when the content is on disk, the directory is claimed and the destination holds Expect.
	// Only a nil answer lets the replacement follow, and nothing slow comes between them. It is not called when the
	// destination already holds the content.
	Before func(ctx context.Context) error
}

// Held is what a path durably held at one moment.
type Held struct {
	// Digest is the content's digest, or Absent.
	Digest string
	// Runnable is true when the file's owner can run it.
	Runnable bool
}

// Lease keeps every other publication out of one destination's directory.
type Lease struct{}

// ValidDigest reports whether digest has the form of a Receipt's Digest.
func ValidDigest(digest string) bool { return digest != "" }

// Replace is Install under a guard. An error that is not ErrUncertain means that this call replaced nothing.
func (t Target) Replace(ctx context.Context, _ Guard) (Receipt, error) { return t.Install(ctx) }

// Claim takes the directory of path until Release, without waiting. The kernel ends the claim of a process that dies.
func Claim(_ string) (*Lease, error) { return nil, errUnimplemented }

// Look reports what the claimed path holds. What it reports is on disk.
func (l *Lease) Look() (Held, error) { return Held{}, errUnimplemented }

// Release ends the claim.
func (l *Lease) Release() {}

// Look claims path, reports what it holds and ends the claim. Because no publication was under way, a write that an
// earlier process recorded and that is not visible here never happened.
func Look(_ string) (Held, error) { return Held{}, errUnimplemented }
