package holdertest

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// binDirPrefix starts the name of the directory Main builds orrery into, which goes on with the test binary's pid, a
// dash and the random part os.MkdirTemp gives: orrery-holder-bin-<pid>-<digits>.
const binDirPrefix = "orrery-holder-bin-"

// Orphan is a holder a test started from Main's build of orrery whose test binary is gone: a binary killed, timed out
// or ended by a panic runs no cleanup and no leak check, and its holders run on until their idle timeout.
type Orphan struct {
	// PID is the holder's process id.
	PID int
	// Bin is the orrery the holder runs, in Main's build directory.
	Bin string
	// Owner is the pid of the test binary, taken from the build directory's name.
	Owner int
}

// Reaper kills the holders whose test binaries are gone. A process is such a holder only when its first argument is
// orrery in a directory named as Main names its build directory, under one of TempDirs, its second argument is holder,
// and the test binary pid that directory names is no longer in the process table. A live test binary's holders, and
// every holder run from any other orrery, never match.
type Reaper struct {
	// ProcRoot is the process table, /proc in production.
	ProcRoot string
	// TempDirs are the directories Main's build directories may be made in: in production /tmp, where the check recipes
	// run tests with TMPDIR=/tmp, and the reaper's own os.TempDir(), where a test run by hand under the same TMPDIR makes
	// them.
	TempDirs []string
	// Kill kills the holder at pid with its process group when still reports that pid is still that holder,
	// killHolder in production.
	Kill func(pid int, still func() bool) error
	// RemoveAll removes a build directory, os.RemoveAll in production.
	RemoveAll func(path string) error
}

// DefaultReaper returns the Reaper over /proc, /tmp and os.TempDir() that kills with killHolder.
func DefaultReaper() Reaper {
	dirs := []string{"/tmp"}
	if temp := filepath.Clean(os.TempDir()); temp != "/tmp" {
		dirs = append(dirs, temp)
	}
	return Reaper{ProcRoot: procRoot, TempDirs: dirs, Kill: killHolder, RemoveAll: os.RemoveAll}
}

// Reap SIGKILLs each orphan holder with its process group, which holds the child it runs, while it is still the same
// orphan (orphanAt), then removes the build directory each one ran from. It returns the orphans it found. A process
// gone by the time it is killed is skipped; any other failure is returned, joined, after every orphan has been tried.
func (r Reaper) Reap() ([]Orphan, error) {
	orphans, err := r.Orphans()
	if err != nil {
		return nil, err
	}
	var errs []error
	dirs := map[string]bool{}
	for _, orphan := range orphans {
		still := func() bool {
			now, ok := r.orphanAt(orphan.PID)
			return ok && now == orphan
		}
		if killErr := r.Kill(orphan.PID, still); killErr != nil {
			errs = append(errs, fmt.Errorf("holdertest: %w", killErr))
		}
		dirs[filepath.Dir(orphan.Bin)] = true
	}
	for _, dir := range slices.Sorted(func(yield func(string) bool) {
		for dir := range dirs {
			if !yield(dir) {
				return
			}
		}
	}) {
		if rmErr := r.RemoveAll(dir); rmErr != nil {
			errs = append(errs, fmt.Errorf("holdertest: remove %s: %w", dir, rmErr))
		}
	}
	return orphans, errors.Join(errs...)
}

// Orphans returns the orphan holders in ProcRoot, in pid order.
func (r Reaper) Orphans() ([]Orphan, error) {
	entries, err := os.ReadDir(r.ProcRoot)
	if err != nil {
		return nil, fmt.Errorf("holdertest: read process table %s: %w", r.ProcRoot, err)
	}
	var orphans []Orphan
	for _, entry := range entries {
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil || pid <= 0 {
			continue
		}
		if orphan, ok := r.orphanAt(pid); ok {
			orphans = append(orphans, orphan)
		}
	}
	slices.SortFunc(orphans, func(a, b Orphan) int { return a.PID - b.PID })
	return orphans, nil
}

// orphanAt reports the orphan holder at pid, if the process there is one. A process that leaves the table while it is
// read is none.
func (r Reaper) orphanAt(pid int) (Orphan, bool) {
	cmdline, err := fs.ReadFile(os.DirFS(r.ProcRoot), strconv.Itoa(pid)+"/cmdline")
	if err != nil {
		return Orphan{}, false
	}
	args := bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0})
	if len(args) < 2 || string(args[1]) != "holder" {
		return Orphan{}, false
	}
	bin := string(args[0])
	owner, ok := buildOwner(r.TempDirs, bin)
	if !ok || owner == pid || r.present(owner) {
		return Orphan{}, false
	}
	return Orphan{PID: pid, Bin: bin, Owner: owner}, true
}

// present reports whether pid is in the process table.
func (r Reaper) present(pid int) bool {
	_, err := fs.Stat(os.DirFS(r.ProcRoot), strconv.Itoa(pid))
	return !errors.Is(err, fs.ErrNotExist)
}

// buildOwner returns the pid of the test binary whose Main built bin, when bin is orrery in a build directory under one
// of tempDirs named orrery-holder-bin-<pid>-<digits>.
func buildOwner(tempDirs []string, bin string) (int, bool) {
	parent := filepath.Dir(filepath.Dir(bin))
	if filepath.Base(bin) != "orrery" || !slices.ContainsFunc(tempDirs, func(dir string) bool {
		return filepath.Clean(dir) == parent
	}) {
		return 0, false
	}
	rest, ok := strings.CutPrefix(filepath.Base(filepath.Dir(bin)), binDirPrefix)
	if !ok {
		return 0, false
	}
	pidText, random, ok := strings.Cut(rest, "-")
	if !ok || random == "" || !digits(pidText) || !digits(random) {
		return 0, false
	}
	pid, err := strconv.Atoi(pidText)
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// digits reports whether s is one or more decimal digits.
func digits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}
