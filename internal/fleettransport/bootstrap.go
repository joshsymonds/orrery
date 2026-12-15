package fleettransport

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// SessionBootstrap holds the destination's persistent busy marker across
// reconnects. Use a separate namespace from supervisor ownership. The only
// temporary executable is anonymous, held by the session itself; after a
// controller restart only the marker needs recovery, from the saved fence.
type SessionBootstrap struct{ Busy Busy }

func bootstrapID(digest string) string { return outputSHA([]byte("bootstrap-" + digest)) }

// Installed markers are tied to the same transport as the work session.
func (b SessionBootstrap) matches(endpoint Endpoint) bool {
	bound, ok := b.Busy.(interface{ matchesEndpoint(Endpoint) bool })
	return b.Busy != nil && (!ok || bound.matchesEndpoint(endpoint))
}

// Ensure acquires (or verifies) the same marker before any helper transfer.
func (b SessionBootstrap) Ensure(ctx context.Context, fence *wire.Fence, endpoint Endpoint) error {
	owner, err := messageDigest(fence)
	if err != nil || !b.matches(endpoint) || !completeFence(fence) ||
		b.Busy.Acquire(ctx, fence, bootstrapID(owner)) != nil {
		return errRoute
	}
	return nil
}

// Cleanup releases only bootstrap protection, never attempt resources.
func (b SessionBootstrap) Cleanup(ctx context.Context, fence *wire.Fence, endpoint Endpoint) error {
	owner, err := messageDigest(fence)
	if err != nil || !b.matches(endpoint) || !completeFence(fence) ||
		b.Busy.Release(ctx, fence, bootstrapID(owner)) != nil {
		return errRoute
	}
	return nil
}

// The private distribution artifact is a standalone Linux executable. Refuse
// a dynamic closure rather than resolving any dependencies on a cold host.
func pinnedImage(path, digest string) (*os.File, error) {
	if !filepath.IsAbs(path) {
		return nil, errRoute
	}
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, errRoute
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errRoute
	}
	// Both exec and transfer read only the sealed copy, never a changing
	// source inode between pin verification and use.
	fd, err := unix.MemfdCreate("orrery-fleet-helper", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, errRoute
	}
	image := os.NewFile(uintptr(fd), "private helper")
	if !sealImage(image, file, digest) {
		if closeErr := image.Close(); closeErr != nil {
			return nil, ErrLinkLost
		}
		return nil, errRoute
	}
	return image, nil
}

func sealImage(file, source *os.File, digest string) bool {
	h := sha256.New()
	_, err := io.Copy(io.MultiWriter(file, h), source)
	if err != nil || hex.EncodeToString(h.Sum(nil)) != digest {
		return false
	}
	const seals = unix.F_SEAL_WRITE | unix.F_SEAL_SHRINK | unix.F_SEAL_GROW | unix.F_SEAL_SEAL
	if _, err = unix.FcntlInt(file.Fd(), unix.F_ADD_SEALS, seals); err != nil {
		return false
	}
	image, err := elf.NewFile(file)
	if err != nil {
		return false
	}
	for _, segment := range image.Progs {
		if segment.Type == elf.PT_INTERP || segment.Type == elf.PT_DYNAMIC {
			return false
		}
	}
	_, err = file.Seek(0, io.SeekStart)
	return err == nil
}

// Freeze the initial pin on this session's private config copy. The SSH
// dial and every subsequent transfer must still resolve to that pin.
func pinSpotSession(ctx context.Context, cfg *LinkConfig, endpoint Endpoint) (func(context.Context) bool, error) {
	if endpoint.Local || cfg.SpotPin == nil {
		return nil, errRoute
	}
	resolve := cfg.SpotPin
	pin, pinErr := resolve(ctx, endpoint.SSHHost, endpoint.Worker)
	if pinErr != nil {
		return nil, errRoute
	}
	current := func(call context.Context) bool {
		now, checkErr := resolve(call, endpoint.SSHHost, endpoint.Worker)
		return checkErr == nil && now == pin
	}
	cfg.SpotPin = func(call context.Context, _ string, _ fleet.Authority) (SSHKey, error) {
		if !current(call) {
			return SSHKey{}, errRoute
		}
		return pin, nil
	}
	return current, nil
}

func (r workerRoutes) start(ctx context.Context, binding OwnerConnection, owner OwnerHandoff) (*sessionLink, error) {
	endpoint, fence := binding.Endpoint, binding.Fence
	var current func(context.Context) bool
	if endpoint.Worker.LaunchedClass != "" {
		var err error
		current, err = pinSpotSession(ctx, &r.config, endpoint)
		if err != nil {
			return nil, err
		}
	}
	image, err := pinnedImage(r.config.HelperExecutable, endpoint.Helper.Sha256)
	if err != nil {
		return nil, err
	}
	defer image.Close()
	// Execute the verified descriptor, never a second path lookup. No ambient
	// environment, working tree, or stderr goes to/from the helper.
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3", "fleet-stdio")
	cmd.Args[0] = "orrery-fleet-helper"
	cmd.ExtraFiles = []*os.File{image}
	cmd.Env = []string{}
	if endpoint.Local && owner == nil {
		return nil, errRoute
	}
	var link *sessionLink
	if endpoint.Local {
		peer, connectErr := owner.ConnectOwner(ctx, binding)
		if peer == nil {
			return nil, errRoute
		}
		defer peer.Close()
		if connectErr != nil {
			return nil, errRoute
		}
		cmd.ExtraFiles = append(cmd.ExtraFiles, peer)
		cmd.Dir = "/"
		link, err = openSession(cmd, fence)
	} else {
		remote, openErr := r.ssh(ctx, endpoint.SSHHost, endpoint.Worker)
		if openErr != nil {
			return nil, openErr
		}
		link, err = remote.start(ctx, remoteBootstrap, fence)
	}
	if err != nil {
		return nil, err
	}
	link.current = current
	if !endpoint.Local {
		if err = link.provide(ctx, image, binding); err != nil {
			return nil, errors.Join(err, link.Close())
		}
	}
	return link, nil
}

func openSession(cmd *exec.Cmd, fence *wire.Fence) (*sessionLink, error) {
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, errRoute
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, errors.Join(errRoute, in.Close())
	}
	if err = cmd.Start(); err != nil {
		return nil, errRoute
	}
	return &sessionLink{cmd: cmd, in: in, out: out, fence: proto.CloneOf(fence)}, nil
}

// SpotReadiness performs local recovery under the owner lifetime lock without
// publishing a handoff socket. No journal or work authority is installed.
func SpotReadiness(
	ctx context.Context,
	root string,
	auth DestinationAuthority,
	host fleet.Authority,
	pins fleet.ExecutionPins,
) (fleet.OwnerStatus, error) {
	if host.LaunchedClass == "" || host.Controller || !host.Worker || auth.Clock == nil || auth.Sample == nil ||
		privateDirectory(root, false) != nil {
		return fleet.OwnerStatus{}, errWorkerAuthority
	}
	dir, err := outputRoot(root, false)
	if err != nil {
		return fleet.OwnerStatus{}, errResidue
	}
	defer dir.Close()
	lock, err := directoryAt(dir.fd(), "owner", true)
	if err != nil {
		return fleet.OwnerStatus{}, errResidue
	}
	defer lock.Close()
	if !lock.private() || unix.Flock(lock.fd(), unix.LOCK_EX|unix.LOCK_NB) != nil || !spotSettled(ctx, root, nil) {
		return fleet.OwnerStatus{}, errResidue
	}
	local := &DestinationAuthority{Clock: auth.Clock, Sample: auth.Sample, Site: measurementOnly{},
		Evidence: func(context.Context, Key) (OwnerEvidence, error) { return OwnerEvidence{}, errWorkerAuthority }}
	service := &OwnerService{auth: local, host: host.Snapshot(), pins: copyPins(pins), done: ctx.Done()}
	if _, err = NewWorker(ctx, WorkerConfig{Authority: local, PrivateRoot: root, Clock: auth.Clock}); err != nil {
		return fleet.OwnerStatus{}, err
	}
	return service.Owner(ctx)
}

type measurementOnly struct{}

func (measurementOnly) Current(context.Context, Grant, fleet.Route) (Access, error) {
	return Access{}, errWorkerAuthority
}

// A new session may recover the exact pending attempt, never take over
// another attempt's marker, unresolved launch or incomplete cleanup.
func spotSettled(ctx context.Context, root string, fence *wire.Fence) bool {
	files := ownershipFiles{root}
	keys, err := files.List(ctx)
	if err != nil {
		return false
	}
	for _, key := range keys {
		record, _, loadErr := files.Load(ctx, key)
		if loadErr != nil ||
			(!proto.Equal(record.Plan.Fence, fence) && (record.Cleanup == nil || !record.Cleanup.BusyReleased)) {
			return false
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	var prefix string
	if fence != nil {
		digest, digestErr := messageDigest(fence)
		if digestErr != nil {
			return false
		}
		prefix = "busy-" + digest + "-"
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "busy-") && (prefix == "" || !strings.HasPrefix(entry.Name(), prefix)) {
			return false
		}
	}
	return ctx.Err() == nil
}
