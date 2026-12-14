package fleettransport

import (
	"bytes"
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
import fcntl, hashlib, os, socket, stat, sys
stream = sys.stdin.buffer
pin, size, prefix = stream.readline().split()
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
# The owner is a private service on this destination, never an SSH forward.
# Hand it only an Inspect and the binding digest, not local policy or paths.
root = os.path.expanduser("~/.local/state/orrery/fleet-owner/owner")
if os.path.realpath(root) != root:
    sys.exit(1)
os.chdir(root)
st = os.stat(".")
if st.st_uid != os.geteuid() or stat.S_IMODE(st.st_mode) != 0o700:
    sys.exit(1)
if source is not stream:
    source.close()
os.dup2(fd, 3, inheritable=True)
os.set_inheritable(3, True)
if fd != 3:
    os.close(fd)
owner = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
owner.connect("session")
os.dup2(owner.fileno(), 4, inheritable=True)
os.set_inheritable(4, True)
os.chdir("/")
os.write(1, b"V")
remaining = int(prefix)
while remaining:
    data = os.read(0, min(65536, remaining))
    if not data:
        sys.exit(1)
    owner.sendall(data)
    remaining -= len(data)
os.execve(3, ["orrery-fleet-helper", "fleet-stdio"], {})
'`

func (l *sessionLink) provide(ctx context.Context, image *os.File, binding OwnerConnection) error {
	var prefix bytes.Buffer
	digest, bindErr := binding.digest()
	if bindErr != nil || WriteFrame(&prefix, ownerInspect(binding.Fence)) != nil {
		return errRoute
	}
	prefix.WriteString(digest)
	info, statErr := image.Stat()
	if statErr != nil {
		return errRoute
	}
	return l.transfer(ctx, func() error {
		if _, err := fmt.Fprintf(
			l.in,
			"%s %d %d\n",
			binding.Endpoint.Helper.Sha256,
			info.Size(),
			prefix.Len(),
		); err != nil {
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
		if _, err := prefix.WriteTo(l.in); err != nil {
			return errRoute
		}
		return nil
	})
}
