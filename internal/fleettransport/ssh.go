package fleettransport

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
)

var sshBinding = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9][a-zA-Z0-9_.:-]*$`)

func (r workerRoutes) ssh(ctx context.Context, host string) (*exec.Cmd, error) {
	if !filepath.IsAbs(r.config.SSHExecutable) {
		return nil, errRoute
	}
	// Retain existing private host aliases, identity and known-hosts files.
	// Never join an existing multiplexed connection with different options.
	client, err := os.Open(filepath.Clean(r.config.SSHExecutable))
	if err != nil {
		return nil, errRoute
	}
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3")
	cmd.Args[0] = "ssh"
	cmd.ExtraFiles = []*os.File{client}
	cmd.Args = append(cmd.Args, "-T", "-a", "-x", "-S", "none",
		"-oBatchMode=yes", "-oStrictHostKeyChecking=yes", "-oUpdateHostKeys=no", "-oVerifyHostKeyDNS=no",
		"-oClearAllForwardings=yes", "-oForwardAgent=no", "-oForwardX11=no", "-oGSSAPIDelegateCredentials=no",
		"-oPermitLocalCommand=no", "-oControlMaster=no", "-oTunnel=no", "--", host, remoteBootstrap)
	cmd.Env = []string{}
	if socket := os.Getenv("SSH_AUTH_SOCK"); socket != "" {
		cmd.Env = append(cmd.Env, "SSH_AUTH_SOCK="+socket)
	}
	return cmd, nil
}

// Constant shell text. The bootstrap prefix is consumed before framed stdio;
// no host, path, project data or peer value is interpolated into a command.
// Copy even an installed image into an anonymous sealed descriptor to avoid
// executing a replacement after hashing. A mismatch is NOT a cache miss.
const remoteBootstrap = `cd / && exec python3 -I -S -c '
import fcntl, hashlib, os, sys
stream = sys.stdin.buffer
pin, size = stream.readline().split()
size = int(size)
try:
    source = open(os.path.expanduser("~/.local/libexec/orrery-fleet-helper"), "rb")
except FileNotFoundError:
    source = stream
    os.write(1, b"C")
fd = os.memfd_create("orrery-fleet-helper", os.MFD_CLOEXEC | os.MFD_ALLOW_SEALING)
digest = hashlib.sha256()
while size:
    data = source.read(min(size, 65536))
    if not data or os.write(fd, data) != len(data):
        sys.exit(1)
    digest.update(data)
    size -= len(data)
if digest.hexdigest().encode() != pin or (source is not stream and source.read(1)):
    sys.exit(1)
fcntl.fcntl(fd, fcntl.F_ADD_SEALS, fcntl.F_SEAL_WRITE | fcntl.F_SEAL_SHRINK | fcntl.F_SEAL_GROW | fcntl.F_SEAL_SEAL)
os.write(1, b"V")
os.execve(fd, ["orrery-fleet-helper", "fleet-stdio"], {})
'`

func (l *sessionLink) provide(ctx context.Context, image *os.File, digest string) error {
	info, statErr := image.Stat()
	if statErr != nil {
		return errRoute
	}
	return l.transfer(ctx, func() error {
		if _, err := fmt.Fprintf(l.in, "%s %d\n", digest, info.Size()); err != nil {
			return errRoute
		}
		var reply [1]byte
		if _, err := io.ReadFull(l.out, reply[:]); err != nil {
			return errRoute
		}
		if reply[0] == 'C' {
			if _, err := io.CopyN(l.in, image, info.Size()); err != nil {
				return errRoute
			}
			if _, err := io.ReadFull(l.out, reply[:]); err != nil {
				return errRoute
			}
		}
		if reply[0] != 'V' {
			return errRoute
		}
		return nil
	})
}
