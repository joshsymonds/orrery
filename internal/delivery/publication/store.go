package publication

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// packageMode lets only this user read a retained package, and nobody run it.
const packageMode = 0o400

// packageName is the name of the file that holds a package, inside the directory of its digest.
const packageName = "package"

// Store keeps verified executables by digest in one directory of this user. Each digest has a directory of its own,
// so a copy of one digest never holds up another.
type Store struct {
	// Dir is the absolute path of the directory, free of symlinks. It exists.
	Dir string
}

// Package returns where the Store keeps the content with digest. A Target with that Package verifies it on every use.
func (s Store) Package(digest string) string {
	return filepath.Join(s.Dir, strings.Replace(digest, ":", "-", 1), packageName)
}

// Keep makes the Store hold the content with digest. Only when it does not yet, fill writes that content, once, while
// other calls for the same digest get ErrBusy. Other digests are not affected. What has another digest is not kept, and
// a damaged copy is replaced.
func (s Store) Keep(ctx context.Context, digest string, fill func(context.Context, io.Writer) error) error {
	if !ValidDigest(digest) {
		return fmt.Errorf("publication: digest %q is not a sha256 digest", digest)
	}
	path := s.Package(digest)
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("publication: prepare the store for %s: %w", digest, err)
	}
	lease, err := Claim(path)
	if err != nil {
		return err
	}
	defer lease.Release()
	held, err := lease.Look()
	if err != nil || held.Digest == digest {
		return err
	}
	// The digest's directory is made durable before it holds a package, so a package that is found is there to stay.
	if syncErr := s.sync(); syncErr != nil {
		return syncErr
	}
	content := sha256.New()
	file, err := lease.dir.write(packageMode, func(file io.Writer) error {
		return fill(ctx, io.MultiWriter(file, content))
	})
	if err != nil {
		return err
	}
	defer file.Close()
	if got := digestText(content); got != digest {
		return fmt.Errorf("publication: the retrieved package has digest %s, not %s", got, digest)
	}
	return lease.adopt(file, held.Digest != Absent)
}

// sync puts the names of the digests' directories on disk.
func (s Store) sync() error {
	dir, err := openDirectory(s.Dir)
	if err != nil {
		return err
	}
	defer dir.file.Close()
	if err = dir.file.Sync(); err != nil {
		return fmt.Errorf("publication: sync the store %s: %w", s.Dir, err)
	}
	return nil
}

// adopt gives file the claimed name, in place of a damaged file that has it.
func (l *Lease) adopt(file *os.File, damaged bool) error {
	if damaged {
		if err := unix.Unlinkat(l.dir.fd(), l.name, 0); err != nil {
			return fmt.Errorf("publication: remove the damaged package %s: %w", l.name, err)
		}
	}
	open := fmt.Sprintf("/proc/self/fd/%d", file.Fd())
	if err := unix.Linkat(unix.AT_FDCWD, open, l.dir.fd(), l.name, unix.AT_SYMLINK_FOLLOW); err != nil {
		return fmt.Errorf("publication: keep package %s: %w", l.name, err)
	}
	if err := l.dir.file.Sync(); err != nil {
		return errors.Join(ErrUncertain, err)
	}
	return nil
}
