package fleetinstall

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	"github.com/joshsymonds/orrery/internal/fleettransport"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// RuntimeRelease comes from the authenticated release record for the whole
// immutable closure. Never populate it by inspecting the deployment.
type RuntimeRelease struct {
	Output, Commit, DescriptorSHA256 string
}

// RuntimeReader requires independent service sources for the current deployed
// output and the accepted release. Neither is selected by a work request.
type RuntimeReader struct {
	Deployment func(context.Context) (string, error)
	Release    func(context.Context) (RuntimeRelease, error)
}

const (
	commitLength = 40
	digestLength = 64
	writeBits    = 0o222
	executeBits  = 0o111
)

var errRuntime = errors.New("unavailable or incompatible installed fleet runtime")

// Verify implements VerifyRuntime. Reopen and measure on every call.
func (r RuntimeReader) Verify(ctx context.Context, commit string) (Runtime, error) {
	if r.Deployment == nil || r.Release == nil || runtime.GOOS != "linux" || !lowerHex(commit, commitLength) {
		return Runtime{}, errRuntime
	}
	output, err := r.Deployment(ctx)
	if err != nil || !filepath.IsAbs(output) || filepath.Clean(output) != output || output == "/" {
		return Runtime{}, errRuntime
	}
	release, err := r.Release(ctx)
	if err != nil || release.Output != output || release.Commit != commit ||
		!lowerHex(release.DescriptorSHA256, digestLength) {
		return Runtime{}, errRuntime
	}
	return release.measure(ctx)
}

func lowerHex(value string, size int) bool {
	_, err := hex.DecodeString(value)
	return len(value) == size && err == nil && strings.ToLower(value) == value
}

func (r RuntimeRelease) measure(ctx context.Context) (Runtime, error) {
	system := map[string]string{"amd64": "x86_64-linux", "arm64": "aarch64-linux"}[runtime.GOARCH]
	prefix := fmt.Sprintf("orrery-fleet-runtime-v1 %s %d %s ", system, fleettransport.ProtocolVersion, r.Commit)
	share := filepath.Join(r.Output, "share/orrery")
	if system == "" || !immutableLayout(r.Output) ||
		!runtimeDigest(filepath.Join(share, "commit"), runtimeHash(r.Commit+"\n"), false) {
		return Runtime{}, errRuntime
	}
	path := filepath.Join(share, "fleet-runtime")
	if !immutableFile(path, false) {
		return Runtime{}, errRuntime
	}
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil || runtimeHash(string(data)) != r.DescriptorSHA256 || !strings.HasPrefix(string(data), prefix) {
		return Runtime{}, errRuntime
	}
	images, valid := runtimeImages(string(data[len(prefix):]))
	if !valid {
		return Runtime{}, errRuntime
	}
	helper, runner, split := strings.Cut(images, " ")
	if !split || !lowerHex(helper, digestLength) || !lowerHex(runner, digestLength) {
		return Runtime{}, errRuntime
	}
	installed := Runtime{
		Commit:      r.Commit,
		Helper:      filepath.Join(r.Output, "bin/orrery-fleet-worker"),
		Provisioner: filepath.Join(r.Output, "libexec/orrery/bwrap"),
		Pins: fleet.ExecutionPins{
			Helper: &fleetv1.FleetComponent{Version: r.Commit, Sha256: helper},
			Runner: &fleetv1.FleetComponent{Version: r.Commit, Sha256: runner},
		},
	}
	if !runtimeDigest(installed.Helper, helper, true) || !runtimeDigest(installed.Provisioner, runner, true) {
		return Runtime{}, errRuntime
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return Runtime{}, fmt.Errorf("measure runtime: %w", ctxErr)
	}
	return installed, nil
}

func runtimeHash(data string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
}

func immutableLayout(root string) bool {
	for _, dir := range []string{".", "bin", "share", "share/orrery", "libexec", "libexec/orrery"} {
		info, err := os.Lstat(filepath.Join(root, dir))
		if err != nil || !info.IsDir() || info.Mode()&writeBits != 0 {
			return false
		}
	}
	return true
}

func immutableFile(path string, executable bool) bool {
	actual, err := filepath.EvalSymlinks(path)
	if err != nil || actual != path {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&(os.ModeSetuid|os.ModeSetgid|writeBits) == 0 &&
		(!executable || info.Mode().Perm()&executeBits != 0)
}

func runtimeDigest(path, digest string, executable bool) bool {
	if !immutableFile(path, executable) {
		return false
	}
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return false
	}
	h := sha256.New()
	_, err = io.Copy(h, file)
	return file.Close() == nil && err == nil && hex.EncodeToString(h.Sum(nil)) == digest
}

// RuntimeMeasurement binds destination recovery, advertisements and every
// authority sample to the locally deployed release and independent site pins.
type RuntimeMeasurement struct {
	Measurement
	Reader RuntimeReader
	Commit string
}

// Installed rechecks both executable identities before returning site pins.
func (m RuntimeMeasurement) Installed(ctx context.Context) (fleet.Authority, fleet.ExecutionPins, error) {
	if Missing(m.Measurement) {
		return fleet.Authority{}, fleet.ExecutionPins{}, errRuntime
	}
	host, pins, err := m.Measurement.Installed(ctx)
	if err != nil {
		return fleet.Authority{}, fleet.ExecutionPins{}, fmt.Errorf("installed site: %w", err)
	}
	local, err := m.Reader.Verify(ctx, m.Commit)
	if err != nil || !proto.Equal(pins.Helper, local.Pins.Helper) || !proto.Equal(pins.Runner, local.Pins.Runner) {
		return fleet.Authority{}, fleet.ExecutionPins{}, errRuntime
	}
	return host, pins, nil
}

func runtimeImages(data string) (string, bool) {
	pins, ok := strings.CutSuffix(data, "\n")
	if !ok {
		return "", false
	}
	images, tools, extended := strings.Cut(pins, "\n")
	if extended {
		bootstrap, disclosure, have := strings.Cut(tools, " ")
		if !have || !lowerHex(bootstrap, digestLength) || !lowerHex(disclosure, digestLength) {
			return "", false
		}
	}
	return images, true
}
