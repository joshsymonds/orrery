package publication

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const (
	// newFileAccess is the access a file that does not exist yet is given before it is made runnable.
	newFileAccess = 0o644
	// ownerRun is the mode bit that lets a file's owner run it.
	ownerRun = 0o100
	// othersWrite is the mode bit that lets every user write.
	othersWrite = 0o002
)

// directory is the open directory of a destination. Every name is used relative to it, so a path that is changed while
// a call runs cannot redirect the call.
type directory struct {
	file *os.File
	stat unix.Stat_t
}

// observation is what one name in a directory held at one moment.
type observation struct {
	exists    bool
	stat      unix.Stat_t
	confirmed bool
}

// openDirectory opens the existing directory at path, which must belong to this user, be closed to writes by every
// user, and be reached through no symlink.
func openDirectory(path string) (directory, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{
		Flags: unix.O_RDONLY | unix.O_DIRECTORY | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS,
	})
	if errors.Is(err, unix.ELOOP) {
		return directory{}, fmt.Errorf("publication: directory %s is reached through a symlink", path)
	}
	if err != nil {
		return directory{}, fmt.Errorf("publication: open directory %s: %w", path, err)
	}
	dir := directory{file: os.NewFile(uintptr(fd), path)}
	if err = unix.Fstat(fd, &dir.stat); err != nil {
		return directory{}, errors.Join(fmt.Errorf("publication: stat directory %s: %w", path, err), dir.file.Close())
	}
	if int64(dir.stat.Uid) != int64(os.Geteuid()) || dir.stat.Mode&othersWrite != 0 {
		return directory{}, errors.Join(
			fmt.Errorf(
				"publication: directory %s must belong to this user and be closed to writes by every user",
				path,
			),
			dir.file.Close(),
		)
	}
	return dir, nil
}

// fd returns the directory's descriptor, which stays open until dir.file is closed.
func (d directory) fd() int {
	return int(d.file.Fd())
}

// lock takes the directory for one installation at a time, across processes, and returns its release. The kernel
// releases it when the process ends. It does not wait: a directory in use is refused.
func (d directory) lock() (func(), error) {
	if err := unix.Flock(d.fd(), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, fmt.Errorf("publication: another publication may be using %s: %w", d.file.Name(), err)
	}
	return func() {
		// A child being forked elsewhere can hold a copy of the descriptor for a moment, so closing it is not enough.
		//nolint:errcheck // The caller closes the directory next, which releases the lock if this did not.
		_ = unix.Flock(d.fd(), unix.LOCK_UN)
	}, nil
}

// look returns what name is, following no symlink. Anything but a regular file is refused.
func (d directory) look(name string) (observation, error) {
	var found observation
	err := unix.Fstatat(d.fd(), name, &found.stat, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return observation{}, nil
	}
	if err != nil {
		return observation{}, fmt.Errorf("publication: stat %s in %s: %w", name, d.file.Name(), err)
	}
	if found.stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return observation{}, fmt.Errorf("publication: %s in %s is not a regular file", name, d.file.Name())
	}
	found.exists = true
	return found, nil
}

// observe reports what name is and whether it holds program. A match is confirmed only once it is on disk, so that a
// receipt outlives a power loss that follows a replacement whose caller never saw it finish.
func (d directory) observe(name string, program artifact) (observation, error) {
	found, err := d.look(name)
	if err != nil || !found.exists || found.stat.Size != program.size || found.stat.Mode&ownerRun == 0 {
		return found, err
	}
	fd, err := unix.Openat(d.fd(), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return found, fmt.Errorf("publication: open %s in %s: %w", name, d.file.Name(), err)
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	content := sha256.New()
	if _, err = io.Copy(content, file); err != nil {
		return found, fmt.Errorf("publication: read %s in %s: %w", name, d.file.Name(), err)
	}
	if digestText(content) != program.digest {
		return found, nil
	}
	if err = errors.Join(file.Sync(), d.file.Sync()); err != nil {
		return found, fmt.Errorf(
			"%w: %s in %s matches but may not be on disk: %w",
			ErrUncertain,
			name,
			d.file.Name(),
			err,
		)
	}
	// The file read is the file named, and it did not change while it was read.
	var read unix.Stat_t
	if err = unix.Fstat(fd, &read); err != nil {
		return found, fmt.Errorf("publication: stat %s in %s: %w", name, d.file.Name(), err)
	}
	now, err := d.look(name)
	if err != nil {
		return found, err
	}
	if !now.same(found) || !now.same(observation{exists: true, stat: read}) {
		return found, fmt.Errorf("publication: %s in %s changed while it was read", name, d.file.Name())
	}
	found.confirmed = true
	return found, nil
}

// stillHolds checks that path still leads to this directory and that the name there is still what before observed.
func (d directory) stillHolds(path string, before observation) error {
	again, err := openDirectory(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer again.file.Close()
	now, err := again.look(filepath.Base(path))
	if err != nil {
		return err
	}
	if !sameFile(again.stat, d.stat) || !now.same(before) {
		return fmt.Errorf("publication: %s was changed by another during the installation, and was left alone", path)
	}
	return nil
}

// write creates the staged file for name with mode, fills it with fill and puts it on disk.
func (d directory) write(name string, mode uint32, fill func(io.Writer) error) (unix.Stat_t, error) {
	var staged unix.Stat_t
	if err := d.discard(name); err != nil {
		return staged, err
	}
	fd, err := unix.Openat(
		d.fd(),
		stagingName(name),
		unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC,
		unix.S_IRUSR|unix.S_IWUSR,
	)
	if err != nil {
		return staged, fmt.Errorf("publication: stage %s in %s: %w", name, d.file.Name(), err)
	}
	file := os.NewFile(uintptr(fd), stagingName(name))
	defer file.Close()
	if fillErr := fill(file); fillErr != nil {
		return staged, fillErr
	}
	if err = errors.Join(unix.Fchmod(fd, mode), file.Sync(), unix.Fstat(fd, &staged)); err != nil {
		return staged, fmt.Errorf("publication: stage %s in %s: %w", name, d.file.Name(), err)
	}
	return staged, nil
}

// discard removes the staged file for name, if there is one.
func (d directory) discard(name string) error {
	if err := unix.Unlinkat(d.fd(), stagingName(name), 0); err != nil && !errors.Is(err, unix.ENOENT) {
		return fmt.Errorf("publication: remove the staged %s in %s: %w", name, d.file.Name(), err)
	}
	return nil
}

// stagingName returns the name content for name is written under before it takes name's place. It is the same on every
// call, so an installation finds what a crashed one left.
func stagingName(name string) string {
	sum := sha256.Sum256([]byte(name))
	return ".orrery-publication-" + hex.EncodeToString(sum[:])
}

// installedMode returns the mode of the file that takes the observed one's place: its access, with its owner and
// whoever else can read it able to run it, and only its owner able to write it.
func (o observation) installedMode() uint32 {
	access := uint32(newFileAccess)
	if o.exists {
		access = o.stat.Mode & (unix.S_IRWXU | unix.S_IRWXG | unix.S_IRWXO)
	}
	access |= unix.S_IRUSR
	readers := access & (unix.S_IRUSR | unix.S_IRGRP | unix.S_IROTH)
	return (access | readers>>2) &^ (unix.S_IWGRP | unix.S_IWOTH)
}

// same reports whether two observations found the same file with the same content and access, or both found none.
func (o observation) same(other observation) bool {
	return o.exists == other.exists && sameFile(o.stat, other.stat) && o.stat.Size == other.stat.Size &&
		o.stat.Mtim == other.stat.Mtim && o.stat.Ctim == other.stat.Ctim
}

// sameFile reports whether two stats describe one file, whatever has been written to it.
func sameFile(a, b unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino
}
