// Package publication installs one executable from an exact Git commit at one authorized path on this machine.
//
// The destination itself is the record of the effect: a Receipt is always read back from it by content, so a caller that
// lost a reply, or restarted, learns what happened by asking again. The package checks no authority. Its caller decides
// what may be published where, persists that intent before Install and keeps the receipts.
package publication

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

// ErrUncertain reports that an effect may have happened and could not be confirmed. Inspect the target before deciding
// anything about it. Any other error from Install means that call left the destination as it was.
var ErrUncertain = errors.New("publication: outcome uncertain")

// Target names one executable of one commit, and the one file it is to become.
type Target struct {
	// Repository is the absolute path of the repository: a worktree's top directory or a git directory.
	Repository string
	// Revision is the full object id of a commit.
	Revision string
	// Artifact is the slash-separated path in the commit of a file that Git records as executable.
	Artifact string
	// Destination is the absolute path of the file, free of symlinks. Its directory exists and belongs to this user.
	Destination string
}

// Receipt is what a call observed at a destination.
type Receipt struct {
	// Digest is "sha256:" and the hex SHA-256 of the artifact's content. It is empty when the artifact was not read.
	Digest string
	// Confirmed is true when the destination durably holds that content, in a file its owner can run.
	Confirmed bool
	// Changed is true when this call is known to have replaced the destination. It is always false from Inspect.
	Changed bool
}

// renameFunc is renameat(2).
type renameFunc func(fromDir int, from string, toDir int, to string) error

// Inspect reports whether the destination holds the artifact. It writes nothing. An error establishes nothing about the
// destination.
func (t Target) Inspect(ctx context.Context) (Receipt, error) {
	program, err := t.resolve(ctx)
	if err != nil {
		return Receipt{}, err
	}
	found, err := t.observe(program)
	return Receipt{Digest: program.digest, Confirmed: found.confirmed}, err
}

// Install makes the destination hold the artifact, replacing any regular file there in one step, and reports what the
// destination then holds. It inspects first, and a destination that already holds the artifact is not touched. A new file
// gets mode 0755, and a replaced file's access is kept, with whoever could read it able to run it. The content is
// written beside the destination first, under a name starting ".orrery-publication-", which the next Install of the
// destination removes if a crash leaves it. Ending ctx stops the call only before the replacement.
func (t Target) Install(ctx context.Context) (Receipt, error) {
	return t.install(ctx, unix.Renameat)
}

// install is Install, replacing the destination with rename.
func (t Target) install(ctx context.Context, rename renameFunc) (Receipt, error) {
	program, err := t.resolve(ctx)
	if err != nil {
		return Receipt{}, err
	}
	receipt := Receipt{Digest: program.digest}
	dir, err := openDirectory(filepath.Dir(t.Destination))
	if err != nil {
		return receipt, err
	}
	defer dir.file.Close()
	unlock, err := dir.lock()
	if err != nil {
		return receipt, err
	}
	defer unlock()

	name := filepath.Base(t.Destination)
	before, err := dir.observe(name, program)
	if err != nil || before.confirmed {
		receipt.Confirmed = before.confirmed
		return receipt, err
	}
	staged, err := t.stage(ctx, dir, program, before)
	if err != nil {
		return receipt, errors.Join(err, dir.discard(name))
	}
	if err = rename(dir.fd(), stagingName(name), dir.fd(), name); err != nil {
		err = errors.Join(fmt.Errorf("publication: replace %s: %w", t.Destination, err), dir.discard(name))
	}
	return t.settle(program, before, staged, err)
}

// stage writes program beside the destination, then checks that the destination is still what before observed.
func (t Target) stage(ctx context.Context, dir directory, program artifact, before observation) (unix.Stat_t, error) {
	name := filepath.Base(t.Destination)
	staged, err := dir.write(name, before.installedMode(), func(file io.Writer) error {
		_, copyErr := t.copyBlob(ctx, program, file)
		return copyErr
	})
	if err != nil {
		return staged, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return staged, fmt.Errorf("publication: install %s: %w", t.Destination, ctxErr)
	}
	return staged, dir.stillHolds(t.Destination, before)
}

// settle reports the outcome of a replacement whose call returned renameErr, by what the destination now holds. The
// reply alone decides nothing: a call can take effect and still report a failure.
func (t Target) settle(program artifact, before observation, staged unix.Stat_t, renameErr error) (Receipt, error) {
	receipt := Receipt{Digest: program.digest, Changed: renameErr == nil}
	after, err := t.observe(program)
	switch {
	case err != nil:
		return receipt, errors.Join(ErrUncertain, renameErr, err)
	case after.confirmed:
		receipt.Confirmed = true
		receipt.Changed = receipt.Changed || sameFile(after.stat, staged)
		return receipt, nil
	case renameErr != nil && after.same(before):
		return receipt, renameErr
	default:
		return receipt, errors.Join(ErrUncertain, renameErr,
			fmt.Errorf("publication: %s holds something else after its replacement", t.Destination))
	}
}

// observe reads the destination afresh from its path.
func (t Target) observe(program artifact) (observation, error) {
	dir, err := openDirectory(filepath.Dir(t.Destination))
	if err != nil {
		return observation{}, err
	}
	defer dir.file.Close()
	return dir.observe(filepath.Base(t.Destination), program)
}

// validate refuses a target whose fields are not in the one exact form each takes.
func (t Target) validate() error {
	for field, value := range map[string]string{"repository": t.Repository, "destination": t.Destination} {
		if !filepath.IsAbs(value) || filepath.Clean(value) != value || strings.ContainsRune(value, 0) {
			return fmt.Errorf("publication: %s %q is not a clean absolute path", field, value)
		}
	}
	if !regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`).MatchString(t.Revision) {
		return fmt.Errorf("publication: revision %q is not a full commit id", t.Revision)
	}
	if !filepath.IsLocal(t.Artifact) || path.Clean(t.Artifact) != t.Artifact || t.Artifact == "." ||
		strings.ContainsRune(t.Artifact, 0) {
		return fmt.Errorf("publication: artifact %q is not a clean path inside the repository", t.Artifact)
	}
	return nil
}
