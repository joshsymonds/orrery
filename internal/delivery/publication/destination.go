package publication

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const (
	// newFileAccess is the access a file that does not exist yet is given before it is made runnable.
	newFileAccess = 0o644
	// ownerRun is the mode bit that lets a file's owner run it.
	ownerRun = 0o100
	// othersWrite is the mode bit that lets every user write.
	othersWrite = 0o002
	// stagingPrefix starts every name that content is given before it takes the destination's place.
	stagingPrefix = ".orrery-publication-"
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

// stagedFile is a complete file of this installation beside its destination.
type stagedFile struct {
	name string
	stat unix.Stat_t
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
	if errors.Is(err, unix.ENOENT) {
		return directory{}, fmt.Errorf("%w: open directory %s: %w", ErrOffline, path, err)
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
	err := unix.Flock(d.fd(), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return nil, fmt.Errorf("%w in %s: %w", ErrBusy, d.file.Name(), err)
	}
	if err != nil {
		return nil, fmt.Errorf("publication: claim %s: %w", d.file.Name(), err)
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
	file, digest, err := d.read(name)
	if err != nil {
		return found, err
	}
	defer file.Close()
	if digest != program.digest {
		return found, nil
	}
	if settledErr := d.settled(name, found, file); settledErr != nil {
		return found, settledErr
	}
	found.confirmed = true
	return found, nil
}

// settled puts file, read as name, on disk and checks that it is still what found observed.
func (d directory) settled(name string, found observation, file *os.File) error {
	if err := errors.Join(file.Sync(), d.file.Sync()); err != nil {
		return fmt.Errorf(
			"%w: %s in %s was read but may not be on disk: %w",
			ErrUncertain,
			name,
			d.file.Name(),
			err,
		)
	}
	// The file read is the file named, and it did not change while it was read.
	var read unix.Stat_t
	if err := unix.Fstat(int(file.Fd()), &read); err != nil {
		return fmt.Errorf("publication: stat %s in %s: %w", name, d.file.Name(), err)
	}
	now, err := d.look(name)
	if err != nil {
		return err
	}
	if !now.same(found) || !now.same(observation{exists: true, stat: read}) {
		return fmt.Errorf("publication: %s in %s changed while it was read", name, d.file.Name())
	}
	return nil
}

// read opens the regular file at name and returns it with the digest of its content.
func (d directory) read(name string) (*os.File, string, error) {
	fd, err := unix.Openat(d.fd(), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, "", fmt.Errorf("publication: open %s in %s: %w", name, d.file.Name(), err)
	}
	file := os.NewFile(uintptr(fd), name)
	content := sha256.New()
	if _, err = io.Copy(content, file); err != nil {
		return nil, "", errors.Join(
			fmt.Errorf("publication: read %s in %s: %w", name, d.file.Name(), err), file.Close())
	}
	return file, digestText(content), nil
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
		return fmt.Errorf("%w: %s was changed by another during the installation, and was left alone", ErrChanged, path)
	}
	return nil
}

// write puts what fill writes on disk in this directory, in a file with mode that has no name yet. A crash leaves
// nothing of it.
func (d directory) write(mode uint32, fill func(io.Writer) error) (*os.File, error) {
	fd, err := unix.Openat(d.fd(), ".", unix.O_WRONLY|unix.O_TMPFILE|unix.O_CLOEXEC, unix.S_IRUSR|unix.S_IWUSR)
	if err != nil {
		return nil, fmt.Errorf("publication: create an unnamed file in %s: %w", d.file.Name(), err)
	}
	file := os.NewFile(uintptr(fd), "unnamed file")
	if err = fill(file); err != nil {
		return nil, errors.Join(err, file.Close())
	}
	if err = errors.Join(unix.Fchmod(fd, mode), file.Sync()); err != nil {
		return nil, errors.Join(fmt.Errorf("publication: write in %s: %w", d.file.Name(), err), file.Close())
	}
	return file, nil
}

// name gives file, which holds the content of digest, the first staging name for name that nothing else has.
func (d directory) name(file *os.File, name, digest string) (stagedFile, error) {
	var staged stagedFile
	if err := unix.Fstat(int(file.Fd()), &staged.stat); err != nil {
		return staged, fmt.Errorf("publication: stat the staged %s in %s: %w", name, d.file.Name(), err)
	}
	open := fmt.Sprintf("/proc/self/fd/%d", file.Fd())
	for attempt := 0; ; attempt++ {
		staged.name = stagingName(name, digest, attempt)
		err := unix.Linkat(unix.AT_FDCWD, open, d.fd(), staged.name, unix.AT_SYMLINK_FOLLOW)
		if err == nil {
			return staged, nil
		}
		if !errors.Is(err, unix.EEXIST) {
			return staged, fmt.Errorf("publication: stage %s in %s: %w", name, d.file.Name(), err)
		}
	}
}

// discard removes staged and reports whether it did. Another's file that has taken the name stays.
func (d directory) discard(staged stagedFile) (bool, error) {
	var now unix.Stat_t
	err := unix.Fstatat(d.fd(), staged.name, &now, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) || err == nil && !sameFile(now, staged.stat) {
		return false, nil
	}
	if err == nil {
		err = unix.Unlinkat(d.fd(), staged.name, 0)
	}
	if err != nil {
		return false, fmt.Errorf("publication: remove the staged %s in %s: %w", staged.name, d.file.Name(), err)
	}
	return true, nil
}

// recover removes the staged files that crashed installations of name left. The caller holds the lock, so no running
// installation owns one. Only a file whose name is the one its own content is staged under is taken for such: whatever
// else has a staging name belongs to another, and stays.
func (d directory) recover(name string) error {
	entries, err := d.file.ReadDir(-1)
	if err != nil {
		return fmt.Errorf("publication: list %s: %w", d.file.Name(), err)
	}
	for _, entry := range entries {
		_, suffix, _ := strings.Cut(strings.TrimPrefix(entry.Name(), stagingPrefix), "-")
		attempt, parseErr := strconv.Atoi(suffix)
		if parseErr != nil || !strings.HasPrefix(entry.Name(), stagingPrefix) || !entry.Type().IsRegular() {
			continue
		}
		var stat unix.Stat_t
		if err = unix.Fstatat(d.fd(), entry.Name(), &stat, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return fmt.Errorf("publication: stat %s in %s: %w", entry.Name(), d.file.Name(), err)
		}
		if int64(stat.Uid) != int64(os.Geteuid()) || stat.Mode&unix.S_IRUSR == 0 {
			continue
		}
		file, digest, readErr := d.read(entry.Name())
		if readErr != nil {
			return readErr
		}
		err = errors.Join(unix.Fstat(int(file.Fd()), &stat), file.Close())
		if err != nil {
			return fmt.Errorf("publication: stat %s in %s: %w", entry.Name(), d.file.Name(), err)
		}
		if stagingName(name, digest, attempt) != entry.Name() {
			continue
		}
		if _, err = d.discard(stagedFile{name: entry.Name(), stat: stat}); err != nil {
			return err
		}
	}
	return nil
}

// stagingName returns the name that content with digest is given before it takes name's place. It follows from the
// content, so a file proves by its name that an installation of name left it. Attempts number the names to try.
func stagingName(name, digest string, attempt int) string {
	sum := sha256.Sum256([]byte(name + "\x00" + digest))
	return stagingPrefix + hex.EncodeToString(sum[:]) + "-" + strconv.Itoa(attempt)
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
