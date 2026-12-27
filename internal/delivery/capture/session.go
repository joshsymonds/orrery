package capture

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	launchArg  = "orrery-capture-launch"
	witnessArg = "orrery-capture-witness"
	self       = "/proc/self/exe"
	reportFD   = 4
)

// The scheduled child is already a session leader with a parent-death
// signal. Install a witness before exec, on the same thread, so even a
// command that forks immediately cannot outrun registration. Neither
// helper needs a public CLI entry point (including in worker test binaries).
//
//nolint:gochecknoinits // Exec must run on the initial thread to preserve the parent-death signal.
func init() {
	if len(os.Args) == 0 {
		return
	}
	switch os.Args[0] {
	case witnessArg:
		name, readErr := os.Readlink("/proc/self/fd/3")
		if readErr != nil || !strings.HasPrefix(name, "/memfd:witness-orrery-") {
			os.Exit(1)
		}
		for {
			if err := unix.Pause(); !errors.Is(err, unix.EINTR) {
				os.Exit(1)
			}
		}
	case launchArg:
		if len(os.Args) >= 3 && strings.HasPrefix(os.Getenv(markName), "scheduled-") {
			runtime.LockOSThread()
			// fd 4 reports start errors and closes on successful exec.
			unix.CloseOnExec(reportFD)
			err := launch()
			fmt.Fprint(os.NewFile(reportFD, "launch error"), err)
			os.Exit(1)
		}
	}
}

func launch() error {
	// CLONE_PARENT makes the witness a sibling. The command can wait
	// for its own children normally. A separate process group keeps job
	// signals away from the witness. It inherits no output or secrets.
	id := strings.TrimPrefix(os.Getenv(markName), "scheduled-")
	sid := strconv.Itoa(os.Getpid())
	file, err := markFile(witnessMark(id) + sid)
	if err != nil {
		return err
	}
	defer file.Close()
	p, err := os.StartProcess(self, []string{witnessArg}, &os.ProcAttr{
		Env:   []string{},
		Files: []*os.File{nil, nil, nil, file},
		Sys:   &syscall.SysProcAttr{Cloneflags: unix.CLONE_PARENT, Setpgid: true},
	})
	if err != nil {
		return fmt.Errorf("start session witness: %w", err)
	}
	if err = p.Release(); err != nil {
		return fmt.Errorf("release session witness: %w", err)
	}
	//nolint:gosec // The worker resolved the executable and passed the original argv without shell expansion.
	return fmt.Errorf("exec command: %w", syscall.Exec(os.Args[1], os.Args[2:], os.Environ()))
}

func witnessMark(id string) string { return "witness-" + executionFile(id) + "-" }

func wrapLaunch(cmd *exec.Cmd, id string) (*os.File, error) {
	file, err := markFile(executionFile(id))
	if err != nil {
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("capture: launch pipe: %w", err), file.Close())
	}
	cmd.ExtraFiles = []*os.File{file, w}
	cmd.Args = append([]string{launchArg, cmd.Path}, cmd.Args...)
	cmd.Path = self
	return r, nil
}

func launchError(r *os.File, exited bool) error {
	if r == nil || !exited {
		return nil
	}
	data, err := io.ReadAll(r)
	if len(data) > 0 {
		err = errors.New(string(data))
	}
	if err != nil {
		return fmt.Errorf("capture: start the command: %w", err)
	}
	return nil
}
