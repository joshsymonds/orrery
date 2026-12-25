// Package publication installs one executable, from an exact Git commit or from retained bytes with a known digest, at
// one authorized path on this machine.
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

// Target names one executable, tracked by a commit or retained in a Package, and the one file it is to become.
type Target struct {
	// Repository is the absolute path of the repository: a worktree's top directory or a git directory.
	Repository string
	// Revision is the full object id of a commit.
	Revision string
	// Artifact is the slash-separated path in the commit of a file that Git records as executable.
	Artifact string
	// Package is the absolute path of a retained executable to publish in place of a tracked one. It needs a Digest and
	// excludes Repository, Revision and Artifact.
	Package string
	// Digest is what the content must have. A tracked executable is identified by its commit and can omit it.
	Digest string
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

// renameFunc is renameat2(2).
type renameFunc func(fromDir int, from string, toDir int, to string, flags uint) error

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
// gets mode 0755, and a replaced file's access is kept, with whoever could read it able to run it. Ending ctx stops the
// call only before the replacement.
//
// The content is written beside the destination first, in a file that gets a name starting ".orrery-publication-" only
// once it is complete. The next Install of the destination removes it if a crash leaves it, and never removes or
// replaces another's file with such a name. The directory's file system must support unnamed files (O_TMPFILE) and
// renames that replace nothing (RENAME_NOREPLACE).
func (t Target) Install(ctx context.Context) (Receipt, error) {
	return t.install(ctx, unix.Renameat2)
}

// Replace is Install under a guard. An error that is not ErrUncertain means that this call replaced nothing.
func (t Target) Replace(ctx context.Context, guard Guard) (Receipt, error) {
	return t.replace(ctx, &guard, unix.Renameat2)
}

// install is Install, replacing the destination with rename.
func (t Target) install(ctx context.Context, rename renameFunc) (Receipt, error) {
	return t.replace(ctx, nil, rename)
}

// replace is Replace with rename, or Install without a guard.
func (t Target) replace(ctx context.Context, guard *Guard, rename renameFunc) (Receipt, error) {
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
	receipt.Confirmed = before.confirmed
	if err != nil {
		return receipt, err
	}
	if err = dir.recover(name); err != nil || before.confirmed {
		return receipt, err
	}
	if changedErr := guard.expects(dir, name); changedErr != nil {
		return receipt, changedErr
	}
	staged, err := t.stage(ctx, dir, program, before, guard)
	if err != nil {
		return receipt, err
	}
	var flags uint
	if !before.exists {
		flags = unix.RENAME_NOREPLACE
	}
	kept := false
	if err = rename(dir.fd(), staged.name, dir.fd(), name, flags); err != nil {
		var discardErr error
		kept, discardErr = dir.discard(staged)
		err = errors.Join(fmt.Errorf("publication: replace %s: %w", t.Destination, err), discardErr)
	}
	return t.settle(program, before, staged, kept, err)
}

// stage writes program beside the destination and names it once it is complete, the guard has answered and the
// destination is still what before observed.
func (t Target) stage(
	ctx context.Context,
	dir directory,
	program artifact,
	before observation,
	guard *Guard,
) (stagedFile, error) {
	file, err := dir.write(before.installedMode(), func(file io.Writer) error {
		return t.copyTo(ctx, program, file)
	})
	if err != nil {
		return stagedFile{}, err
	}
	defer file.Close()
	if refusedErr := guard.answer(ctx); refusedErr != nil {
		return stagedFile{}, refusedErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return stagedFile{}, fmt.Errorf("publication: install %s: %w", t.Destination, ctxErr)
	}
	if holdErr := dir.stillHolds(t.Destination, before); holdErr != nil {
		return stagedFile{}, holdErr
	}
	return dir.name(file, filepath.Base(t.Destination), program.digest)
}

// settle reports the outcome of a replacement whose call returned renameErr, by what the destination now holds and by
// whether the staged file was kept under its staging name, which proves that it replaced nothing. The reply alone
// decides nothing: a call can take effect and still report a failure.
func (t Target) settle(
	program artifact,
	before observation,
	staged stagedFile,
	kept bool,
	renameErr error,
) (Receipt, error) {
	receipt := Receipt{Digest: program.digest, Changed: renameErr == nil}
	after, err := t.observe(program)
	switch {
	case after.confirmed:
		receipt.Confirmed = true
		receipt.Changed = receipt.Changed || sameFile(after.stat, staged.stat)
		return receipt, nil
	case renameErr != nil && (kept || err == nil && after.same(before)):
		return receipt, renameErr
	case err != nil:
		return receipt, errors.Join(ErrUncertain, renameErr, err)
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
	if err := cleanPath("destination", t.Destination); err != nil {
		return err
	}
	if (t.Package != "" || t.Digest != "") && !ValidDigest(t.Digest) {
		return fmt.Errorf("publication: digest %q is not a sha256 digest", t.Digest)
	}
	if t.Package == "" {
		return t.validateTracked()
	}
	if t.Repository != "" || t.Revision != "" || t.Artifact != "" {
		return errors.New("publication: name either a package or a tracked executable, not both")
	}
	return cleanPath("package", t.Package)
}

func (t Target) validateTracked() error {
	if err := cleanPath("repository", t.Repository); err != nil {
		return err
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

func cleanPath(field, value string) error {
	if !filepath.IsAbs(value) || filepath.Clean(value) != value || strings.ContainsRune(value, 0) {
		return fmt.Errorf("publication: %s %q is not a clean absolute path", field, value)
	}
	return nil
}
