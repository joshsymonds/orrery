package fleetinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// ReleaseOutput measures the accepted package selected by the installer.
// The running process is observed separately by RuntimeReader.
func ReleaseOutput(ctx context.Context, output, commit string) (RuntimeRelease, error) {
	if !filepath.IsAbs(output) || filepath.Clean(output) != output || !lowerHex(commit, commitLength) {
		return RuntimeRelease{}, ErrApprovalAbsent
	}
	data, err := os.ReadFile(filepath.Clean(filepath.Join(output, "share/orrery/fleet-runtime")))
	if err != nil {
		return RuntimeRelease{}, fmt.Errorf("read release descriptor: %w", err)
	}
	release := RuntimeRelease{Output: output, Commit: commit, DescriptorSHA256: runtimeHash(string(data))}
	if _, err = release.measure(ctx); err != nil {
		return RuntimeRelease{}, err
	}
	return release, nil
}

// ProfileRelease resolves the package from the system-managed Home Manager
// profile. Neither PATH nor the running unit is an installation selector.
func ProfileRelease(ctx context.Context, profile string) (RuntimeRelease, error) {
	exe, err := filepath.EvalSymlinks(filepath.Join(profile, "bin/orrery"))
	if err != nil {
		return RuntimeRelease{}, fmt.Errorf("resolve installed package: %w", err)
	}
	root := filepath.Dir(filepath.Dir(exe))
	if filepath.Dir(root) != "/nix/store" || exe != filepath.Join(root, "bin/orrery") || !immutableFile(exe, true) {
		return RuntimeRelease{}, ErrApprovalAbsent
	}
	data, err := os.ReadFile(filepath.Clean(filepath.Join(root, "share/orrery/commit")))
	if err != nil {
		return RuntimeRelease{}, fmt.Errorf("read package commit: %w", err)
	}
	return ReleaseOutput(ctx, root, strings.TrimSuffix(string(data), "\n"))
}

// Publication verifies both sources again before committing the generation.
type Publication struct {
	Root    string
	Sources StartupSources
	Running func(context.Context) (string, error)
}

var _ DeploymentPublisher = Publication{}

const (
	installationDir  = os.ModeDir | 0700
	installationFile = 0600
)

type generationSeal struct {
	Commit           string `json:"commit"`
	DescriptorSHA256 string `json:"descriptorSha256"`
	PolicySHA256     string `json:"policySha256"`
	Generation       string `json:"generation"`
	ReleaseSHA256    string `json:"releaseSha256"`
	RecordSHA256     string `json:"recordSha256"`
	Record           string `json:"record"`
}

func (p Publication) verify(ctx context.Context, id DeploymentID, release RuntimeRelease) (Runtime, error) {
	current, err := p.Sources.Current(ctx)
	if err != nil {
		return Runtime{}, err
	}
	if current != id {
		return Runtime{}, ErrApprovalStale
	}
	reader := RuntimeReader{Release: p.Sources.Release, Deployment: p.Running}
	accepted, err := reader.Release(ctx)
	if err != nil || accepted != release {
		return Runtime{}, ErrApprovalStale
	}
	return reader.Verify(ctx, id.Commit)
}

// Digest binds the exact protected file, including private service fields.
func (policy ServicePolicy) Digest() (string, error) {
	data, err := encodeScope(policy)
	if err != nil {
		return "", err
	}
	return runtimeHash(string(data)), nil
}

// Controller publishes only the complete policy matching both independent pins.
func (p Publication) Controller(
	ctx context.Context,
	id DeploymentID,
	release AcceptedRelease,
	policy ServicePolicy,
) error {
	data, err := encodeScope(policy)
	if err != nil || runtimeHash(string(data)) != id.PolicySHA256 || release.PolicySHA256 != id.PolicySHA256 {
		return ErrApprovalStale
	}
	return p.publish(ctx, id, release.Runtime, release, "policy.json", data)
}

// Worker publishes the local measurement and the authenticated commitment.
func (p Publication) Worker(ctx context.Context, id DeploymentID, release RuntimeRelease, record WorkerRecord) error {
	measured, err := p.verify(ctx, id, release)
	if err != nil {
		return err
	}
	deployment := record.Deployment
	peer := deployment.Expected

	pins := deployment.Pins
	if !record.MatchesCommitment(id) || !record.Binding.Valid() || !deployment.Eligible || !peer.Node || !peer.Local ||
		!peer.eligible(record.Binding.Worker.Name) || peer.ServiceIdentity != record.Binding.Owner ||
		!proto.Equal(measured.Pins.Helper, pins.Helper) || !proto.Equal(measured.Pins.Runner, pins.Runner) {
		return ErrApprovalStale
	}
	data, err := encodeScope(record)
	if err != nil {
		return fmt.Errorf("encode worker installation: %w", err)
	}
	return p.publish(ctx, id, release, release, "fixed.json", data)
}

func privateEntry(path string, mode os.FileMode) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != mode {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}

func (p Publication) publish(
	ctx context.Context,
	id DeploymentID,
	release RuntimeRelease,
	record any,
	name string,
	data []byte,
) (err error) {
	if !filepath.IsAbs(p.Root) || filepath.Clean(p.Root) != p.Root {
		return ErrApprovalAbsent
	}
	if err = os.Mkdir(p.Root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("create private installation: %w", err)
	}
	physical, err := filepath.EvalSymlinks(p.Root)
	if err != nil || physical != p.Root || !privateEntry(p.Root, installationDir) {
		return ErrApprovalAbsent
	}
	dir, err := os.Open(p.Root)
	if err != nil {
		return fmt.Errorf("open private installation: %w", err)
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	if err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("serialize publication: %w", err)
	}
	if _, err = p.verify(ctx, id, release); err != nil {
		return err
	}
	raw, err := encodeScope(record)
	if err != nil {
		return fmt.Errorf("encode accepted release: %w", err)
	}
	seal := generationSeal{
		Commit:           id.Commit,
		DescriptorSHA256: id.DescriptorSHA256,
		PolicySHA256:     id.PolicySHA256,
		Generation:       id.Generation,
		ReleaseSHA256:    runtimeHash(string(raw)),
		Record:           name,
		RecordSHA256:     runtimeHash(string(data)),
	}
	encoded, err := json.Marshal(seal)
	if err != nil {
		return fmt.Errorf("encode generation: %w", err)
	}
	for _, entry := range []struct {
		name string
		data []byte
	}{
		{"generation.json", []byte("pending\n")}, {name, data}, {"release.json", raw}, {"generation.json", encoded},
	} {
		if err = replaceRecord(dir, entry.name, entry.data); err != nil {
			return fmt.Errorf("publish %s: %w", entry.name, err)
		}
	}
	return nil
}

func replaceRecord(dir *os.File, name string, data []byte) (err error) {
	staged, err := os.CreateTemp(dir.Name(), ".installation-*")
	if err != nil {
		return fmt.Errorf("stage installation: %w", err)
	}
	defer func() {
		if err != nil {
			if removeErr := os.Remove(staged.Name()); !errors.Is(removeErr, os.ErrNotExist) {
				err = errors.Join(err, removeErr)
			}
		}
	}()
	_, err = staged.Write(data)
	if writeErr := errors.Join(err, staged.Sync(), staged.Close()); writeErr != nil {
		return writeErr
	}
	if err = os.Rename(staged.Name(), filepath.Join(dir.Name(), name)); err != nil {
		return fmt.Errorf("replace installation: %w", err)
	}
	if err = dir.Sync(); err != nil {
		return fmt.Errorf("sync installation directory: %w", err)
	}
	return nil
}

// Published checks both private files against the committed generation.
// Callers retain the returned identity across the lifetime of a service.
func Published(root, name string) (DeploymentID, error) {
	read := func(file string) ([]byte, error) {
		path := filepath.Join(root, file)
		if !privateEntry(path, installationFile) {
			return nil, ErrApprovalAbsent
		}
		return os.ReadFile(filepath.Clean(path))
	}
	physical, err := filepath.EvalSymlinks(root)
	if err != nil || physical != root || !privateEntry(root, installationDir) {
		return DeploymentID{}, ErrApprovalAbsent
	}
	raw, err := read("generation.json")
	var seal generationSeal
	if err != nil || json.Unmarshal(raw, &seal) != nil || seal.Record != name || seal.Generation == "" {
		return DeploymentID{}, ErrApprovalStale
	}
	for file, digest := range map[string]string{"release.json": seal.ReleaseSHA256, name: seal.RecordSHA256} {
		data, readErr := read(file)
		if readErr != nil || runtimeHash(string(data)) != digest {
			return DeploymentID{}, ErrApprovalStale
		}
	}
	after, err := read("generation.json")
	if err != nil || string(raw) != string(after) {
		return DeploymentID{}, ErrApprovalStale
	}
	return DeploymentID{
		Commit:           seal.Commit,
		DescriptorSHA256: seal.DescriptorSHA256,
		PolicySHA256:     seal.PolicySHA256,
		Generation:       seal.Generation,
	}, nil
}

// InstalledRelease resolves Home Manager's system-selected package, separately
// from the executable that systemd still has open during a switch.
func InstalledRelease(ctx context.Context) (RuntimeRelease, error) {
	account, err := user.Current()
	if err != nil || account.Username == "" || filepath.Base(account.Username) != account.Username {
		return RuntimeRelease{}, ErrApprovalAbsent
	}
	return ProfileRelease(ctx, filepath.Join("/etc/profiles/per-user", account.Username))
}

// MatchesCommitment checks the authenticated installation snapshot. Legacy
// deployments continue to require the entire local policy.
func (record WorkerRecord) MatchesCommitment(id DeploymentID) bool {
	commitment := record.Commitment
	if commitment == nil || record.Local == nil {
		return false
	}
	_, err := commitment.Canonical()
	pins := record.Deployment.Pins
	if err != nil || commitment.Deployment != id || record.Binding.Journal.Revision != id.Generation ||
		!record.Deployment.Scoped {
		return false
	}
	return proto.Equal(commitment.Destination, record.Binding.Worker.Machine) &&
		proto.Equal(commitment.WorkPolicy, pins.Policy) && proto.Equal(commitment.Capabilities, pins.Capabilities) &&
		reflect.DeepEqual(record.Policy, PolicyDeployment{})
}

// ServiceDefaults grants no source, output, device or cache disclosure.
// Only the verified offline bootstrap can name tool members and a lock.
func (r RuntimeReader) ServiceDefaults(ctx context.Context, release RuntimeRelease) (LocalPolicy, error) {
	var local LocalPolicy
	local.Limits.Outputs = fleet.Outputs{Return: fleet.DeliveryDeny, Dump: fleet.DeliveryDeny}
	installed, err := r.Verify(ctx, release.Commit)
	if err != nil || filepath.Dir(filepath.Dir(installed.Helper)) != release.Output {
		return local, ErrApprovalStale
	}
	if !r.HasBootstrap(ctx, release.Commit) {
		return local, nil
	}
	file := filepath.Join(release.Output, "share/orrery/fleet-bootstrap")
	data, err := os.ReadFile(filepath.Clean(file))
	var selector map[string]json.RawMessage
	var pins fv.FleetPins
	if err != nil || json.Unmarshal(data, &selector) != nil ||
		json.Unmarshal(selector["Lock"], &pins.LockSha256) != nil ||
		json.Unmarshal(selector["Entry"], &pins.ToolEntry) != nil {
		return local, ErrApprovalStale
	}
	tools, err := r.ReleasedTools(ctx, release.Commit, &pins)
	if err != nil {
		return local, err
	}
	local.Limits.Tools, err = tools.Select(&pins)
	if err != nil {
		return local, err
	}
	local.Tool.Runner = installed.Pins.Runner
	local.Tool.Entry = tools.Entry
	local.Tool.LockSHA256 = tools.Lock
	local.Tool.TrustDomain = release.DescriptorSHA256
	return local, nil
}
