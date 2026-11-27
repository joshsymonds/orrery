package holdertest

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// procRoot is the proc file system Leaked reads.
const procRoot = "/proc"

// Leak is a holder process a test run left running: its pid and its command line, with its arguments joined by spaces.
type Leak struct {
	PID     int
	Command string
}

// Leaked returns the holders still running from the orrery binary at bin, read from the proc file system at root: each
// live process whose first argument is bin and whose second is holder. A holder detaches from the test binary that
// started it, so one a test does not stop outlives the run, reparented to init, until its idle timeout. A process that
// has exited and waits to be reaped has an empty command line, so it is never named. A process that ends while it is
// read, or whose files this user cannot read, is left out.
func Leaked(root, bin string) ([]Leak, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", root, err)
	}
	var leaks []Leak
	for _, entry := range entries {
		pid, convErr := strconv.Atoi(entry.Name())
		if convErr != nil || pid == os.Getpid() {
			continue
		}
		cmdline, readErr := os.ReadFile(filepath.Clean(filepath.Join(root, entry.Name(), "cmdline")))
		if errors.Is(readErr, fs.ErrNotExist) || errors.Is(readErr, fs.ErrPermission) {
			continue
		}
		if readErr != nil {
			return nil, fmt.Errorf("read the command line of process %d: %w", pid, readErr)
		}
		args := bytes.Split(bytes.TrimRight(cmdline, "\x00"), []byte{0})
		if len(args) < 2 || string(args[0]) != bin || string(args[1]) != "holder" {
			continue
		}
		leaks = append(leaks, Leak{PID: pid, Command: string(bytes.Join(args, []byte(" ")))})
	}
	return leaks, nil
}

// reportLeaks names each holder from the orrery binary at bin that the run left running on stderr, kills it with its
// process group, which holds the child it runs, and returns 1 when it found any, so the run fails as a test that leaves
// a tmux server behind does. It returns code otherwise. A run whose proc file system cannot be read keeps code.
func reportLeaks(code int, bin string) int {
	leaks, err := Leaked(procRoot, bin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "holder leak check: %v\n", err)
		return code
	}
	if len(leaks) == 0 {
		return code
	}
	fmt.Fprintf(os.Stderr, "tests left %d orrery holder processes running (stop each session or holder a test "+
		"starts, as holder.Clear does); they are killed now:\n", len(leaks))
	for _, leak := range leaks {
		fmt.Fprintf(os.Stderr, "  pid %d: %s\n", leak.PID, leak.Command)
		// A holder leads its own session, so its group id is its pid and the group holds the child it runs.
		for _, target := range []int{-leak.PID, leak.PID} {
			if killErr := syscall.Kill(target, syscall.SIGKILL); killErr != nil && !errors.Is(killErr, syscall.ESRCH) {
				fmt.Fprintf(os.Stderr, "  kill %d: %v\n", target, killErr)
			}
		}
	}
	return 1
}
