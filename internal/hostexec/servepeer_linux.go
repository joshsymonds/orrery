package hostexec

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joshsymonds/orrery/internal/holder"
)

func publicProcess(pid int, expected os.FileInfo) bool {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	exe, err := os.Stat(filepath.Join(dir, "exe"))
	if err != nil || !os.SameFile(expected, exe) {
		return false
	}
	proc, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	admitted := publicProcessInfo(proc)
	return proc.Close() == nil && admitted
}

// Read the command, cgroup and parent through the same /proc/PID directory. Only exe above is a kernel link
// to a file outside that directory; its target must match the installed sibling binary.
func publicProcessInfo(proc *os.Root) bool {
	cmd, err := proc.ReadFile("cmdline")
	if err != nil || !isPublicCommand(strings.Split(strings.TrimSuffix(string(cmd), "\x00"), "\x00")) {
		return false
	}
	self, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return false
	}
	peer, err := proc.ReadFile("cgroup")
	return err == nil && publicServiceGroup(string(self), string(peer), sameLauncher(proc))
}

func sameLauncher(proc *os.Root) bool {
	stat, err := proc.ReadFile("stat")
	if err != nil {
		return false
	}
	parent, err := holder.ParentOf(stat)
	return err == nil && parent > 1 && parent == os.Getppid()
}

// The installed controller trusts its sibling service, not another instance launched in a model's scope.
// Unmanaged binaries must share both a launcher and a group: a model spawning its own serve is not a sibling.
func publicServiceGroup(controller, peer string, sibling bool) bool {
	const unit = "/orreryd.service"
	for line := range strings.Lines(controller) {
		prefix, managed := strings.CutSuffix(strings.TrimSpace(line), unit)
		if !managed {
			continue
		}
		for group := range strings.Lines(peer) {
			if strings.TrimSpace(group) == prefix+"/orrery-serve.service" {
				return true
			}
		}
		return false
	}
	return sibling && controller != "" && controller == peer
}
