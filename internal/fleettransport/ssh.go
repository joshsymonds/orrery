package fleettransport

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"golang.org/x/sys/unix"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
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

// SSHOwner uses the same strict SSH client, alias and protected socket as
// execution. This control path carries no authority or project commands.
type SSHOwner struct {
	Executable, Host  string
	AuthenticatedPeer func() (fleet.Authority, bool)
}

func (s SSHOwner) matchesEndpoint(endpoint Endpoint) bool {
	if endpoint.Local || endpoint.SSHHost != s.Host || s.AuthenticatedPeer == nil {
		return false
	}
	peer, ok := s.AuthenticatedPeer()
	return ok && sameOwner(endpoint.Worker, peer)
}

const ownerPrefix = "OWN1"

const remoteControl = `cd / && exec python3 -I -S -c '
import os, socket, stat, sys
root = os.path.expanduser("~/.local/state/orrery/fleet-owner/owner")
if os.path.realpath(root) != root:
    sys.exit(1)
os.chdir(root)
st = os.stat(".")
if st.st_uid != os.geteuid() or stat.S_IMODE(st.st_mode) != 0o700:
    sys.exit(1)
with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as owner:
    owner.connect("session")
    owner.sendall(sys.stdin.buffer.read())
    while True:
        data = owner.recv(65536)
        if not data:
            break
        sys.stdout.buffer.write(data)
'`

type ownerReply struct {
	Binding      string             `json:"binding"`
	Protocol     uint32             `json:"protocol"`
	Transport    uint32             `json:"transport"`
	Features     *fv.FleetFeatures  `json:"features"`
	Observed     time.Time          `json:"observed"`
	Until        time.Time          `json:"until"`
	AsOf         time.Time          `json:"asOf"`
	Helper       *fv.FleetComponent `json:"helper"`
	Runner       *fv.FleetComponent `json:"runner"`
	Capabilities *fv.FleetComponent `json:"capabilities"`
	Policy       *fv.FleetComponent `json:"policy"`
}

func statusBinding(host fleet.Authority) string {
	return outputSHA(fmt.Appendf(nil, "%q %q %q %q %q %q %q %q %t %t %t", host.Name, host.Mapping, host.BootID,
		host.Machine.GetMachineId(), host.Machine.GetIncarnation(), host.DeviceIDs, host.Resources, host.LaunchedClass,
		host.Controller, host.Worker, host.OriginPC))
}

func statusReply(status fleet.OwnerStatus) ownerReply {
	peer, pins := status.Peer, status.Installed
	return ownerReply{Binding: statusBinding(status.Authority), Protocol: status.WorkerProtocol,
		Transport: peer.Transport, Features: peer.Features, Observed: peer.Freshness.ObservedAt,
		Until: peer.Freshness.ValidUntil, AsOf: peer.AsOf, Helper: pins.Helper, Runner: pins.Runner,
		Capabilities: pins.Capabilities, Policy: pins.Policy}
}

type ownerCall struct {
	Fence   *wire.Fence `json:"fence"`
	Acquire string      `json:"acquire"`
	Release string      `json:"release"`
}

func (s *OwnerService) control(ctx context.Context, file *os.File) {
	peer, err := unix.GetsockoptUcred(int(file.Fd()), unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || int(peer.Uid) != os.Geteuid() {
		return
	}
	var call ownerCall
	if json.NewDecoder(io.LimitReader(file, MaxFrameBytes)).Decode(&call) != nil {
		return
	}
	switch {
	case call.Acquire != "" && call.Release == "":
		err = s.Acquire(ctx, call.Fence, call.Acquire)
	case call.Release != "" && call.Acquire == "":
		err = s.Release(ctx, call.Fence, call.Release)
	case call.Fence != nil || call.Acquire != "" || call.Release != "":
		return
	}
	if err != nil {
		return
	}
	status, err := s.Owner(ctx)
	if err != nil || json.NewEncoder(file).Encode(statusReply(status)) != nil {
		return
	}
}

func (s SSHOwner) call(ctx context.Context, call ownerCall) (fleet.OwnerStatus, error) {
	if s.AuthenticatedPeer == nil || !sshBinding.MatchString(s.Host) {
		return fleet.OwnerStatus{}, errRoute
	}
	host, ok := s.AuthenticatedPeer()
	if !ok || !host.Worker || host.Controller || host.Mapping == "" || host.BootID == "" {
		return fleet.OwnerStatus{}, errRoute
	}
	routes := workerRoutes{LinkConfig{SSHExecutable: s.Executable}}
	cmd, err := routes.ssh(ctx, s.Host)
	if err != nil {
		return fleet.OwnerStatus{}, errRoute
	}
	defer cmd.ExtraFiles[0].Close()
	cmd.Args[len(cmd.Args)-1] = remoteControl
	cmd.Dir = "/"
	var buf bytes.Buffer
	buf.WriteString(ownerPrefix)
	if json.NewEncoder(&buf).Encode(call) != nil {
		return fleet.OwnerStatus{}, errRoute
	}
	cmd.Stdin = &buf
	out, err := cmd.Output()
	if err != nil {
		return fleet.OwnerStatus{}, errRoute
	}
	return s.response(host, out)
}

func (s SSHOwner) response(host fleet.Authority, out []byte) (fleet.OwnerStatus, error) {
	var reply ownerReply
	current, ok := s.AuthenticatedPeer()
	if !ok || !sameOwner(host, current) || json.Unmarshal(out, &reply) != nil {
		return fleet.OwnerStatus{}, errRoute
	}
	if reply.Binding != statusBinding(host) || reply.Protocol != ProtocolVersion {
		return fleet.OwnerStatus{}, errRoute
	}
	return fleet.OwnerStatus{
		Authority:      host.Snapshot(),
		Recovered:      true,
		WorkerProtocol: reply.Protocol,
		Installed: fleet.ExecutionPins{
			Helper:       reply.Helper,
			Runner:       reply.Runner,
			Capabilities: reply.Capabilities,
			Policy:       reply.Policy,
		},
		Peer: fleet.Peer{Transport: reply.Transport, Features: reply.Features, AsOf: reply.AsOf,
			Freshness: fleet.Freshness{Authenticated: true, ObservedAt: reply.Observed, ValidUntil: reply.Until}},
	}, nil
}

// Owner reads the current recovered service over authorized reach.
func (s SSHOwner) Owner(ctx context.Context) (fleet.OwnerStatus, error) {
	return s.call(ctx, ownerCall{})
}

// Acquire protects the destination before distributing the sealed helper.
func (s SSHOwner) Acquire(ctx context.Context, fence *wire.Fence, id string) error {
	_, err := s.call(ctx, ownerCall{Fence: fence, Acquire: id})
	return err
}

// Release requires the destination's durable cleanup receipt.
func (s SSHOwner) Release(ctx context.Context, fence *wire.Fence, id string) error {
	_, err := s.call(ctx, ownerCall{Fence: fence, Release: id})
	return err
}
