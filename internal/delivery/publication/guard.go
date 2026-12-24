package publication

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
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
type Lease struct {
	dir    directory
	name   string
	unlock func()
}

// ValidDigest reports whether digest has the form of a Receipt's Digest.
func ValidDigest(digest string) bool {
	return regexp.MustCompile(`^sha256:[0-9a-f]{64}$`).MatchString(digest)
}

// Claim takes the directory of path until Release, without waiting. The kernel ends the claim of a process that dies.
func Claim(path string) (*Lease, error) {
	dir, err := openDirectory(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	unlock, err := dir.lock()
	if err != nil {
		return nil, errors.Join(err, dir.file.Close())
	}
	return &Lease{dir: dir, name: filepath.Base(path), unlock: unlock}, nil
}

// Look reports what the claimed path holds. What it reports is on disk.
func (l *Lease) Look() (Held, error) {
	return l.dir.held(l.name)
}

// Release ends the claim.
func (l *Lease) Release() {
	defer l.dir.file.Close()
	l.unlock()
}

// Look claims path, reports what it holds and ends the claim. Because no publication was under way, a write that an
// earlier process recorded and that is not visible here never happened.
func Look(path string) (Held, error) {
	lease, err := Claim(path)
	if err != nil {
		return Held{}, err
	}
	defer lease.Release()
	return lease.Look()
}

// held reads whatever regular file has name.
func (d directory) held(name string) (Held, error) {
	found, err := d.look(name)
	if err != nil {
		return Held{}, err
	}
	if !found.exists {
		return Held{Digest: Absent}, nil
	}
	file, digest, err := d.read(name)
	if err != nil {
		return Held{}, err
	}
	defer file.Close()
	if settledErr := d.settled(name, found, file); settledErr != nil {
		return Held{}, settledErr
	}
	return Held{Digest: digest, Runnable: found.stat.Mode&ownerRun != 0}, nil
}

// expects refuses a destination that does not hold what the guard names. No guard expects anything.
func (g *Guard) expects(dir directory, name string) error {
	if g == nil {
		return nil
	}
	held, err := dir.held(name)
	if err != nil {
		return err
	}
	if held.Digest != g.Expect {
		return fmt.Errorf("%w: %s in %s holds %s, not %q", ErrChanged, name, dir.file.Name(), held.Digest, g.Expect)
	}
	return nil
}

// answer asks for the decision that comes immediately before the replacement.
func (g *Guard) answer(ctx context.Context) error {
	if g == nil || g.Before == nil {
		return nil
	}
	return g.Before(ctx)
}
