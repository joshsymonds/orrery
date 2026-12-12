package hostexec

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// KERN_PROCARGS2 starts with argc and the executable path recorded by the kernel, independently of argv[0].
// Read only argc argument strings, never the environment following them.
func publicProcess(pid int, expected os.FileInfo) bool {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || info == nil || info.Eproc.Ppid <= 1 || int(info.Eproc.Ppid) != os.Getppid() {
		return false
	}
	data, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil || len(data) < 4 {
		return false
	}
	count := int(binary.NativeEndian.Uint32(data))
	name, rest, ok := bytes.Cut(data[4:], []byte{0})
	if !ok || count < 1 || count > len(rest) || !filepath.IsAbs(string(name)) {
		return false
	}
	exe, err := os.Stat(filepath.Clean(string(name)))
	if err != nil || !os.SameFile(expected, exe) {
		return false
	}
	args := strings.SplitN(string(bytes.TrimLeft(rest, "\x00")), "\x00", count+1)
	return len(args) >= count && isPublicCommand(args[:count])
}
