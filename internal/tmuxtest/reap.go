package tmuxtest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// serverComm is the command name a tmux server process has: tmux names its server process so.
const serverComm = "tmux: server"

// reapGrace is how long Reap waits for an orphan to exit on SIGTERM before it sends SIGKILL.
const reapGrace = 2 * time.Second

// reapPoll is how often Reap looks for an orphan that was sent SIGTERM.
const reapPoll = 20 * time.Millisecond

// Orphan is a test's tmux server that has outlived the test binary that started it.
type Orphan struct {
	// PID is the server's process id.
	PID int
	// Name is the server's -L name.
	Name string
	// Owner is the pid of the test binary, taken from Name.
	Owner int
}

// Reaper stops the tmux servers that tests started and that outlived their test binaries: a binary killed, timed out
// or ended by a panic runs no cleanup, and a tmux server runs on as a daemon. A server is an orphan only when its
// command name is a tmux server's, its -L name is a test server's (orrery-<word>(-<word>)*-<pid>-<hex>, such as
// orrery-test-<pid>-<hex> or orrery-test-send-<pid>-<hex>), and that pid is gone. Both processes must
// belong to the invoking user and the PID namespace of the proc mount.
type Reaper struct {
	// ProcRoot is the process table, /proc in production.
	ProcRoot string
	// Signal sends sig to pid, using a pidfd in production.
	Signal func(pid int, sig syscall.Signal) error
	// Exited reports whether process pid has left ProcRoot after a SIGTERM, waiting as long as the reaper allows.
	Exited func(pid int) bool
}

// DefaultReaper returns the Reaper over /proc that signals by pidfd and gives each orphan reapGrace to exit
// on SIGTERM.
func DefaultReaper() Reaper {
	reaper := Reaper{ProcRoot: "/proc", Signal: signalServer}
	reaper.Exited = func(pid int) bool {
		grace := time.After(reapGrace)
		poll := time.NewTicker(reapPoll)
		defer poll.Stop()
		for reaper.present(pid) {
			select {
			case <-grace:
				return !reaper.present(pid)
			case <-poll.C:
			}
		}
		return true
	}
	return reaper
}

// signalServer pins the target and verifies its eligibility again so a PID recycled during
// the final check cannot direct the signal to an unrelated process.
func signalServer(pid int, sig syscall.Signal) error {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return fmt.Errorf("open pidfd: %w", err)
	}
	handle := os.NewFile(uintptr(fd), "pidfd")
	defer handle.Close()
	if _, ok := (Reaper{ProcRoot: "/proc"}).orphanAt(pid); !ok {
		return errChanged
	}
	if sendErr := unix.PidfdSendSignal(fd, sig, nil, 0); sendErr != nil {
		return fmt.Errorf("signal pidfd: %w", sendErr)
	}
	return nil
}

var errChanged = errors.New("orphan identity changed")

type candidate struct {
	Orphan
	dir fs.FileInfo
}

// Reap returns servers that exited, were already gone at signal time or were sent SIGKILL.
// It joins signal failures after trying every candidate.
func (r Reaper) Reap() ([]Orphan, error) {
	candidates, scanErr := r.candidates()
	if scanErr != nil {
		return nil, scanErr
	}
	var reaped []Orphan
	var errs []error
	for _, server := range candidates {
		err := r.send(server, syscall.SIGTERM)
		if err == nil && !r.Exited(server.PID) {
			err = r.send(server, syscall.SIGKILL)
		}
		switch {
		case err == nil || errors.Is(err, syscall.ESRCH):
			reaped = append(reaped, server.Orphan)
		case errors.Is(err, errChanged):
			continue
		default:
			errs = append(errs, err)
		}
	}
	return reaped, errors.Join(errs...)
}

func (r Reaper) send(server candidate, sig syscall.Signal) error {
	current, ok := r.orphanAt(server.PID)
	if !ok || current.Orphan != server.Orphan || !os.SameFile(current.dir, server.dir) {
		return errChanged
	}
	if err := r.Signal(server.PID, sig); err != nil {
		return fmt.Errorf("tmuxtest: %s tmux server %d (%s): %w",
			unix.SignalName(sig), server.PID, server.Name, err)
	}
	return nil
}

// Orphans returns the orphan test servers in ProcRoot, in pid order.
func (r Reaper) Orphans() ([]Orphan, error) {
	servers, err := r.candidates()
	if err != nil {
		return nil, err
	}
	var result []Orphan
	for _, server := range servers {
		result = append(result, server.Orphan)
	}
	return result, nil
}

func (r Reaper) candidates() ([]candidate, error) {
	entries, err := fs.ReadDir(os.DirFS(r.ProcRoot), ".")
	if err != nil {
		return nil, fmt.Errorf("tmuxtest: read process table %s: %w", r.ProcRoot, err)
	}
	var orphans []candidate
	for _, entry := range entries {
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil || pid <= 0 {
			continue
		}
		if orphan, ok := r.orphanAt(pid); ok {
			orphans = append(orphans, orphan)
		}
	}
	slices.SortFunc(orphans, func(a, b candidate) int { return a.PID - b.PID })
	return orphans, nil
}

// orphanAt reports the orphan at pid, if the process there is one. A process that leaves the table while it is read is
// none.
func (r Reaper) orphanAt(pid int) (candidate, bool) {
	proc := os.DirFS(r.ProcRoot)
	dir := strconv.Itoa(pid)
	info, err := fs.Stat(proc, dir)
	if err != nil {
		return candidate{}, false
	}
	comm, err := fs.ReadFile(proc, path.Join(dir, "comm"))
	if err != nil || strings.TrimSuffix(string(comm), "\n") != serverComm {
		return candidate{}, false
	}
	cmdline, err := fs.ReadFile(proc, path.Join(dir, "cmdline"))
	if err != nil {
		return candidate{}, false
	}
	name, ok := serverName(strings.Split(strings.TrimSuffix(string(cmdline), "\x00"), "\x00"))
	if !ok {
		return candidate{}, false
	}
	owner, ok := testOwner(name)
	if !ok || owner == pid || r.present(owner) {
		return candidate{}, false
	}
	if !localProcess(proc, "self", os.Getpid()) || !localProcess(proc, dir, pid) {
		return candidate{}, false
	}
	return candidate{Orphan: Orphan{PID: pid, Name: name, Owner: owner}, dir: info}, true
}

// NSpid lists IDs from the proc mount's PID namespace down to the process's own.
// A single matching ID for both self and server makes the embedded test PID local.
// Require all credentials to match, including the saved and filesystem UIDs.
func localProcess(proc fs.FS, dir string, pid int) bool {
	status, err := fs.ReadFile(proc, path.Join(dir, "status"))
	if err != nil {
		return false
	}
	uid := strconv.Itoa(os.Getuid())
	var owned, local bool
	for line := range strings.Lines(string(status)) {
		key, value, _ := strings.Cut(line, ":")
		switch key {
		case "Uid":
			owned = slices.Equal(strings.Fields(value), []string{uid, uid, uid, uid})
		case "NSpid":
			local = strings.TrimSpace(value) == strconv.Itoa(pid)
		}
	}
	return owned && local
}

// present reports whether pid is in the process table.
func (r Reaper) present(pid int) bool {
	_, err := fs.Stat(os.DirFS(r.ProcRoot), strconv.Itoa(pid))
	return !errors.Is(err, fs.ErrNotExist)
}

// serverName returns the -L name of the tmux command line argv, when argv runs tmux with one.
func serverName(argv []string) (string, bool) {
	if len(argv) == 0 || filepath.Base(argv[0]) != "tmux" {
		return "", false
	}
	for i, arg := range argv[1:] {
		if arg == "-L" && i+2 < len(argv) {
			return argv[i+2], true
		}
		if name, ok := strings.CutPrefix(arg, "-L"); ok && name != "" {
			return name, true
		}
	}
	return "", false
}

// testOwner returns the pid of the test binary that named a test server name, when name is one:
// orrery-<word>(-<word>)*-<pid>-<hex>, each word lowercase letters, the pid decimal and the hex lowercase.
func testOwner(name string) (int, bool) {
	fields := strings.Split(name, "-")
	if len(fields) < 4 || fields[0] != "orrery" {
		return 0, false
	}
	pidText, hex := fields[len(fields)-2], fields[len(fields)-1]
	for _, word := range fields[1 : len(fields)-2] {
		if word == "" || !allIn(word, "abcdefghijklmnopqrstuvwxyz") {
			return 0, false
		}
	}
	if pidText == "" || hex == "" || !allIn(pidText, "0123456789") || !allIn(hex, "0123456789abcdef") {
		return 0, false
	}
	pid, err := strconv.Atoi(pidText)
	if err != nil || pid <= 0 {
		return 0, false
	}
	return pid, true
}

// allIn reports whether every byte of s is in set.
func allIn(s, set string) bool {
	for i := range len(s) {
		if !strings.ContainsRune(set, rune(s[i])) {
			return false
		}
	}
	return true
}
