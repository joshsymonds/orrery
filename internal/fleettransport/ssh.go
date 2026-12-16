package fleettransport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httputil"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
	"github.com/joshsymonds/orrery/internal/hostexec"
)

var sshBinding = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9][a-zA-Z0-9_.:-]*$`)

// SSHResolver rechecks protected ownership before opening each agentless connection.
type SSHResolver func(context.Context, string, fleet.Authority) (SSHKey, error)

// SSHKey refers to a single entry under the private installation root.
type SSHKey struct {
	File, Key, Session string
	Origin             *OriginSSH
}

func (k SSHKey) options() ([]string, error) {
	if !filepath.IsAbs(k.File) || strings.ContainsAny(k.File, " %$\\'\"\n\r\t") || len(strings.Fields(k.Key)) != 2 ||
		strings.ContainsAny(k.Key, "\r\n") {
		return nil, errRoute
	}
	data, err := os.ReadFile(k.File)
	if err != nil || string(data) != "orrery-spot "+k.Key+"\n" {
		return nil, errRoute
	}
	return []string{"-F", "none", "-oHostKeyAlias=orrery-spot", "-oUserKnownHostsFile=" + k.File,
		"-oGlobalKnownHostsFile=none", "-oKnownHostsCommand=none", "-oCheckHostIP=no", "-oProxyCommand=none"}, nil
}

// OriginSSH opens a single use stream through the selected authenticated
// origin. No controller credentials, private paths or executable cross it.
type OriginSSH struct {
	Open func(context.Context, SSHRequest) (io.ReadWriteCloser, error)
}

// SSHRequest selects one fixed command over an authenticated origin connection.
type SSHRequest struct {
	Host    string `json:"host"`
	Key     string `json:"key"`
	Session string `json:"session"`
	Command string `json:"command"`
}

type sshCall struct {
	origin  *OriginSSH
	request SSHRequest
	cmd     *exec.Cmd
}

func (r workerRoutes) ssh(ctx context.Context, host string, worker fleet.Authority) (*sshCall, error) {
	var pin SSHKey
	if worker.LaunchedClass != "" {
		if r.config.SpotPin == nil {
			return nil, errRoute
		}
		var err error
		pin, err = r.config.SpotPin(ctx, host, worker)
		if err != nil {
			return nil, fmt.Errorf("spot ownership: %w", err)
		}
		if _, err = pin.options(); err != nil {
			return nil, err
		}
	}
	if !sshBinding.MatchString(host) {
		return nil, errRoute
	}
	call := &sshCall{origin: pin.Origin, request: SSHRequest{Host: host, Key: pin.Key, Session: pin.Session}}
	if pin.Origin != nil {
		if pin.Origin.Open == nil {
			return nil, errRoute
		}
		return call, nil
	}
	cmd, err := sshProcess(ctx, r.config.SSHExecutable, host, pin)
	if err != nil {
		return nil, err
	}
	call.cmd = cmd
	return call, nil
}

func sshProcess(ctx context.Context, executable, host string, pin SSHKey) (*exec.Cmd, error) {
	var options []string
	if pin.Key != "" {
		var err error
		options, err = pin.options()
		if err != nil {
			return nil, err
		}
	}
	if !sshBinding.MatchString(host) || !filepath.IsAbs(executable) {
		return nil, errRoute
	}
	// Only fixed hosts retain private aliases and ambient host-key configuration.
	// Never join an existing multiplexed connection with different options.
	client, err := os.Open(filepath.Clean(executable))
	if err != nil {
		return nil, errRoute
	}
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3")
	cmd.Args[0] = "ssh"
	cmd.ExtraFiles = []*os.File{client}
	cmd.Args = append(cmd.Args, options...)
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
	SpotPin           SSHResolver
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
	Session  string        `json:"session,omitempty"`
	Fence    *wire.Fence   `json:"fence"`
	Acquire  string        `json:"acquire"`
	Release  string        `json:"release"`
	Activity *activityCall `json:"activity,omitempty"`
}

func (s *OwnerService) control(ctx context.Context, file *os.File) {
	peer, err := unix.GetsockoptUcred(int(file.Fd()), unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil || int(peer.Uid) != os.Geteuid() {
		return
	}
	var call ownerCall
	if json.NewDecoder(io.LimitReader(file, MaxFrameBytes)).Decode(&call) != nil || call.Session != s.session {
		return
	}
	if call.Activity != nil {
		s.controlActivity(ctx, file, call)
		return
	}
	if s.applyOwnerCall(ctx, call) != nil {
		return
	}
	status, err := s.Owner(ctx)
	if err != nil || json.NewEncoder(file).Encode(statusReply(status)) != nil {
		return
	}
	// Only a successful receipt-backed release ends the attempt-bound owner.
	if call.Release != "" && s.auth.SpotReleased != nil {
		s.auth.SpotReleased()
	}
}

func (s *OwnerService) applyOwnerCall(ctx context.Context, call ownerCall) error {
	switch {
	case call.Acquire != "" && call.Release == "":
		return s.Acquire(ctx, call.Fence, call.Acquire)
	case call.Release != "" && call.Acquire == "":
		return s.Release(ctx, call.Fence, call.Release)
	case call.Fence != nil || call.Acquire != "" || call.Release != "":
		return errWorkerAuthority
	default:
		return nil
	}
}

func (s SSHOwner) call(ctx context.Context, call ownerCall) (fleet.OwnerStatus, error) {
	host, out, err := s.exchange(ctx, call)
	if err != nil {
		return fleet.OwnerStatus{}, err
	}
	return s.response(host, out)
}

// exchange performs one authenticated control request and returns the peer it
// was addressed to together with the raw reply. Callers authenticate the reply.
func (s SSHOwner) exchange(ctx context.Context, call ownerCall) (fleet.Authority, []byte, error) {
	if s.AuthenticatedPeer == nil || !sshBinding.MatchString(s.Host) {
		return fleet.Authority{}, nil, errRoute
	}
	host, ok := s.AuthenticatedPeer()
	if !ok || !host.Worker || host.Controller || host.Mapping == "" || host.BootID == "" {
		return fleet.Authority{}, nil, errRoute
	}
	resolve := func(ctx context.Context, host string, worker fleet.Authority) (SSHKey, error) {
		if s.SpotPin == nil {
			return SSHKey{}, errRoute
		}
		pin, err := s.SpotPin(ctx, host, worker)
		call.Session = pin.Session
		return pin, err
	}
	var buf bytes.Buffer
	routes := workerRoutes{LinkConfig{SSHExecutable: s.Executable, SpotPin: resolve}}
	cmd, err := routes.ssh(ctx, s.Host, host)
	if err != nil {
		return fleet.Authority{}, nil, errRoute
	}

	buf.WriteString(ownerPrefix)
	if json.NewEncoder(&buf).Encode(call) != nil {
		return fleet.Authority{}, nil, errRoute
	}
	out, err := cmd.output(ctx, remoteControl, &buf)
	if err != nil {
		return fleet.Authority{}, nil, errRoute
	}
	return host, out, nil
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

// SpotProbe supplies the two protected ServiceReader command ports. Each
// invocation uses a new SSH process. Preserve the literal probe argv.
func (s SSHOwner) SpotProbe(ctx context.Context, call hostexec.CommandCall) ([]byte, error) {
	if s.SpotPin == nil || s.AuthenticatedPeer == nil || call.Dir != "/" || len(call.Argv) == 0 {
		return nil, errRoute
	}
	peer, ok := s.AuthenticatedPeer()
	if !ok || peer.LaunchedClass == "" {
		return nil, errRoute
	}
	routes := workerRoutes{LinkConfig{SSHExecutable: s.Executable, SpotPin: s.SpotPin}}
	cmd, err := routes.ssh(ctx, s.Host, peer)
	if err != nil {
		return nil, err
	}
	out, err := cmd.output(ctx, ProbeCommand(call), nil)
	current, ok := s.AuthenticatedPeer()
	if err != nil || !ok || !sameOwner(peer, current) {
		return nil, errRoute
	}
	return out, nil
}

// ProbeCommand quotes the literal argv of a service-owned probe.
func ProbeCommand(call hostexec.CommandCall) string {
	var command strings.Builder
	command.WriteString("cd / && exec")
	for _, arg := range call.Argv {
		command.WriteString(" '")
		command.WriteString(strings.ReplaceAll(arg, "'", "'\\''"))
		command.WriteString("'")
	}
	return command.String()
}

func (c *sshCall) output(ctx context.Context, command string, input io.Reader) ([]byte, error) {
	if c.origin == nil {
		c.cmd.Args[len(c.cmd.Args)-1] = command
		c.cmd.Dir = "/"
		c.cmd.Stdin = input
		data, err := c.cmd.Output()
		return data, errors.Join(err, c.cmd.ExtraFiles[0].Close())
	}
	c.request.Command = command
	stream, err := c.origin.Open(ctx, c.request)
	if err != nil {
		return nil, err
	}
	writer := httputil.NewChunkedWriter(stream)
	if input != nil {
		if _, err = io.Copy(writer, input); err != nil {
			return nil, errors.Join(err, stream.Close())
		}
	}
	if err = writer.Close(); err != nil {
		return nil, errors.Join(err, stream.Close())
	}
	data, err := io.ReadAll(httputil.NewChunkedReader(stream))
	return data, errors.Join(err, stream.Close())
}

func (c *sshCall) start(ctx context.Context, command string, fence *wire.Fence) (*sessionLink, error) {
	if c.origin == nil {
		c.cmd.Args[len(c.cmd.Args)-1] = command
		link, err := openSession(c.cmd, fence)
		closeErr := c.cmd.ExtraFiles[0].Close()
		if err != nil {
			return nil, errors.Join(err, closeErr)
		}
		if closeErr != nil {
			return nil, errors.Join(closeErr, link.Close())
		}
		return link, nil
	}
	c.request.Command = command
	stream, err := c.origin.Open(ctx, c.request)
	if err != nil {
		return nil, err
	}
	return &sessionLink{in: stream, out: stream, fence: proto.CloneOf(fence)}, nil
}

// ServeOriginSSH runs on the authorized origin. Only the private handlers
// and literal inventory probes may run. The first byte comes from the
// remote shell after strict host authentication, before any payload.
func ServeOriginSSH(
	ctx context.Context,
	executable string,
	pin SSHKey,
	req SSHRequest,
	probes []hostexec.CommandCall,
	stream io.ReadWriteCloser,
) error {
	return serveOriginSSH(ctx, executable, pin, req, probes, stream, false)
}

// ServeEquipmentSSH is the equipment-only origin path. It admits only the
// literal service-owned probes, refuses request input before anything is
// forwarded, and never reaches the owner, export, bootstrap or install commands.
func ServeEquipmentSSH(
	ctx context.Context,
	executable string,
	pin SSHKey,
	req SSHRequest,
	probes []hostexec.CommandCall,
	stream io.ReadWriteCloser,
) error {
	return serveOriginSSH(ctx, executable, pin, req, probes, stream, true)
}

func serveOriginSSH(
	ctx context.Context,
	executable string,
	pin SSHKey,
	req SSHRequest,
	probes []hostexec.CommandCall,
	stream io.ReadWriteCloser,
	equipment bool,
) error {
	if req.Key == "" || req.Key != pin.Key || req.Session != pin.Session {
		return errRoute
	}
	unary := false
	switch req.Command {
	case remoteSpotBootstrap, remoteSpotBootstrap + " export", remoteOwnerRead, remoteBootstrap:
		if equipment {
			return errRoute
		}
	case remoteInstall, remoteInstall + " ready", remoteControl:
		if equipment {
			return errRoute
		}
		unary = true
	default:
		for _, probe := range probes {
			if req.Command == ProbeCommand(probe) {
				unary = true
				break
			}
		}
		if !unary {
			return errRoute
		}
	}
	cmd, err := sshProcess(ctx, executable, req.Host, pin)
	if err != nil {
		return err
	}
	cmd.Args[len(cmd.Args)-1] = "printf S && " + req.Command
	cmd.Dir = "/"
	link, err := (&sshCall{cmd: cmd}).start(ctx, cmd.Args[len(cmd.Args)-1], nil)
	if err != nil {
		return err
	}
	return bridgeSSH(stream, link, unary, equipment)
}

func bridgeSSH(stream io.ReadWriteCloser, link *sessionLink, unary, equipment bool) (result error) {
	defer func() { result = errors.Join(result, link.Close()) }()
	var ack [1]byte
	if _, err := io.ReadFull(link.out, ack[:]); err != nil || ack[0] != 'S' {
		return errRoute
	}
	if _, err := stream.Write(ack[:]); err != nil {
		return errRoute
	}
	if unary {
		return bridgeUnary(stream, link, equipment)
	}
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(link.in, stream)
		done <- errors.Join(err, link.Close())
	}()
	_, err := io.Copy(stream, link.out)
	closeErr := stream.Close()
	return errors.Join(err, closeErr, <-done)
}

// bridgeUnary carries one chunked request to the remote command and its chunked
// reply back. Equipment probes take no input, so any byte before the end refuses.
func bridgeUnary(stream io.ReadWriteCloser, link *sessionLink, equipment bool) error {
	input := httputil.NewChunkedReader(stream)
	if equipment {
		// Probes take no input. Refuse any byte before it reaches the remote command.
		var probe [1]byte
		if n, err := input.Read(probe[:]); n != 0 || err != io.EOF {
			return errRoute
		}
	}
	if _, err := io.Copy(link.in, input); err != nil || link.in.Close() != nil {
		return errRoute
	}
	writer := httputil.NewChunkedWriter(stream)
	if _, err := io.Copy(writer, link.out); err != nil {
		return errRoute
	}
	err := link.cmd.Wait()
	link.closeOnce.Do(func() { link.closeErr = err })
	if err != nil || writer.Close() != nil {
		return errRoute
	}
	return nil
}
