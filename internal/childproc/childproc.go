// Package childproc starts the child processes that must not outlive the process that starts them. A process that
// dies by SIGKILL runs no cleanup, so only the kernel can end its children: Start asks it to.
package childproc

import (
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

// Start starts cmd so that the kernel sends cmd SIGKILL when the process that started it dies, however it dies. It
// sets cmd.SysProcAttr.Pdeathsig and keeps cmd's other process attributes. Linux sends the signal when the thread that
// forked the child exits, not only the process, so cmd is started and waited on by a goroutine locked to its thread
// until cmd has exited. The returned channel receives cmd.Wait's error once cmd has exited. A cmd that does not start
// returns the error of cmd.Start, and no channel.
func Start(cmd *exec.Cmd) (<-chan error, error) {
	return start(cmd, nil, nil)
}

// StartObserved stops the new image at Linux's exec trap, before its first
// instruction. Only the locked tracer thread may detach it. Before reaping
// we wait non-destructively so an independent watcher can sample /proc.
func StartObserved(cmd *exec.Cmd, arm func(int) error, beforeReap func() error) (<-chan error, error) {
	if arm == nil || beforeReap == nil {
		return nil, errors.New("missing child observer")
	}
	return start(cmd, arm, beforeReap)
}

func start(cmd *exec.Cmd, arm func(int) error, beforeReap func() error) (<-chan error, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	if arm != nil {
		cmd.SysProcAttr.Ptrace = true
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
	started := make(chan error, 1)
	waited := make(chan error, 1)
	go func() {
		// The goroutine ends locked, so its thread exits with it, and only once cmd has been waited for.
		runtime.LockOSThread()
		if err := cmd.Start(); err != nil {
			started <- err
			return
		}
		if arm != nil {
			if err := release(cmd.Process.Pid, arm); err != nil {
				started <- errors.Join(err, cmd.Process.Kill(), cmd.Wait())
				return
			}
		}
		started <- nil
		var observeErr error
		if beforeReap != nil {
			observeErr = observeExit(cmd.Process.Pid, beforeReap)
		}
		waitErr := cmd.Wait()
		if observeErr != nil {
			waitErr = errors.Join(observeErr, waitErr)
		}
		waited <- waitErr
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	return waited, nil
}

// Run is Start, then the wait for cmd: it returns the error of cmd.Start or of cmd.Wait.
func Run(cmd *exec.Cmd) error {
	waited, err := Start(cmd)
	if err != nil {
		return err
	}
	return <-waited
}

func release(pid int, arm func(int) error) error {
	var status syscall.WaitStatus
	for {
		_, err := syscall.Wait4(pid, &status, 0, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("wait for exec: %w", err)
		}
		break
	}
	if !status.Stopped() || status.StopSignal() != syscall.SIGTRAP {
		return errors.New("missing child exec trap")
	}
	if err := arm(pid); err != nil {
		return fmt.Errorf("arm child observer: %w", err)
	}
	if err := syscall.PtraceDetach(pid); err != nil {
		return fmt.Errorf("release child: %w", err)
	}
	return nil
}

func observeExit(pid int, beforeReap func() error) error {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return fmt.Errorf("await child exit: %w", err)
		}
		return beforeReap()
	}
}
