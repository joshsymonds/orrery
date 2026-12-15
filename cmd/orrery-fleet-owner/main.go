// Command orrery-fleet-owner is installed only as private Linux SSH handlers.
package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/joshsymonds/orrery/internal/clock"
	"github.com/joshsymonds/orrery/internal/fleetinstall"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

func main() {
	if !run() {
		os.Exit(1)
	}
}

func run() bool {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return false
	}
	root := filepath.Join(home, ".local/state/orrery/fleet-owner")
	mode := "read"
	switch filepath.Base(os.Args[0]) {
	case "orrery-fleet-owner-read":
		if len(os.Args) != 1 {
			return false
		}
	case "orrery-fleet-owner-bootstrap":
		if len(os.Args) == 1 {
			// The service owns its lifetime after SSH closes. The child alone writes
			// the acknowledgement and drops both pipes immediately afterwards.
			child := exec.CommandContext(context.Background(), "/proc/self/exe", "service")
			child.Args[0] = os.Args[0]
			child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			child.Env = []string{"HOME=" + home, "PATH=/run/current-system/sw/bin:/usr/bin:/bin"}
			child.Stdin, child.Stdout = os.Stdin, os.Stdout
			return child.Start() == nil && child.Process.Release() == nil
		}
		if len(os.Args) != 2 {
			return false
		}
		switch os.Args[1] {
		case "service":
			mode = "bootstrap"
		case "ready", "export":
			mode = os.Args[1]
		default:
			return false
		}
	default:
		return false
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	if mode == "bootstrap" {
		return fleetinstall.OwnerCommand(
			ctx,
			root,
			mode,
			clock.System{},
			hostexec.NewLocal().Command,
			os.Stdin,
			ack{},
		) == nil
	}
	return fleetinstall.OwnerCommand(
		ctx,
		root,
		mode,
		clock.System{},
		hostexec.NewLocal().Command,
		os.Stdin,
		os.Stdout,
	) == nil
}

type ack struct{}

func (ack) Write(data []byte) (int, error) {
	n, err := os.Stdout.Write(data)
	return n, errors.Join(err, os.Stdin.Close(), os.Stdout.Close())
}
