package fleettransport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// Never include a peer path, diagnostic, or the underlying filesystem error.
var errReturn = errors.New("unverified attempt output")

const (
	returnFiles = wire.Delivery_DELIVERY_RETURN
	localFiles  = wire.Delivery_DELIVERY_LOCAL
	denyFiles   = wire.Delivery_DELIVERY_DENY
	blobPrefix  = "blob-"
)

type returnRules struct {
	Plan
	paths   map[string]*wire.Output
	private bool
	secrets []string
}

func deliveryCap(capability fleet.Delivery) wire.Delivery {
	switch capability {
	case fleet.DeliveryReturn:
		return returnFiles
	case fleet.DeliveryLocal:
		return localFiles
	case fleet.DeliveryDeny:
		return denyFiles
	default:
		return wire.Delivery_DELIVERY_UNSPECIFIED
	}
}

func outputRules(plan Plan, policy Policy) (*returnRules, error) {
	frame := &wire.Frame{
		Version:   ProtocolVersion,
		Fence:     plan.Fence,
		Operation: &wire.Frame_Prepare{Prepare: plan.Manifest},
	}
	if plan.Manifest == nil || checkFrame(frame) != nil || !returnPins(plan.Manifest, policy.Tool) {
		return nil, errReturn
	}
	rules := &returnRules{
		Plan:  Plan{proto.CloneOf(plan.Fence), proto.CloneOf(plan.Manifest)},
		paths: make(map[string]*wire.Output),
	}
	for _, secret := range policy.Redactions {
		if len(secret) != 0 {
			rules.secrets = append(rules.secrets, string(secret))
		}
	}
	outputs, bound := rules.Manifest.Outputs, policy.Outputs
	if !withinBounds(outputs, bound) {
		return nil, errReturn
	}
	if rules.Manifest.OriginOnly && !proto.Equal(rules.Manifest.Origin, rules.Fence.Machine) ||
		len(rules.Manifest.SiteInputIds) != 0 && (!rules.Manifest.OriginOnly || outputs.Files == returnFiles) {
		return nil, errReturn
	}
	rules.private = outputs.Files != returnFiles
	for _, item := range outputs.Outputs {
		if !rules.permits(item, bound) {
			return nil, errReturn
		}
		rules.paths[item.Path] = item
		// Arbitrary live output could include the contents of a file that
		// doesn't even exist yet. There is no safe live filter in this case.
		rules.private = rules.private || item.Delivery != returnFiles
	}
	return rules, nil
}

func withinBounds(outputs *wire.OutputPolicy, bound fleet.Outputs) bool {
	return outputs != nil && outputs.MaxBytes != nil && *outputs.MaxBytes >= 0 && *outputs.MaxBytes <= bound.MaxBytes &&
		outputs.Files >= denyFiles && outputs.Files <= deliveryCap(bound.Return) && outputs.Dumps >= denyFiles &&
		outputs.Dumps <= outputs.Files && outputs.Dumps <= deliveryCap(bound.Dump)
}

func returnPins(manifest *wire.Manifest, tool ToolConfig) bool {
	closure := manifest.Tool.GetClosureSha256()
	return manifest.Pins.GetCodeRevision().GetCommit() != "" && validSHA256(manifest.Pins.GetLockSha256()) &&
		validSHA256(manifest.InstalledTreeSha256) && validSHA256(closure) &&
		(tool.ClosureSHA256 == "" || closure == tool.ClosureSHA256) &&
		(tool.Entry == "" || tool.Entry == manifest.Pins.GetToolEntry()) &&
		(tool.LockSHA256 == "" || tool.LockSHA256 == manifest.Pins.GetLockSha256()) &&
		(tool.Runner == nil || proto.Equal(tool.Runner, manifest.Pins.GetRunner()))
}

func overlapsOutput(left, right string) bool {
	left, right = strings.ToLower(left), strings.ToLower(right)
	return left == right || strings.HasPrefix(left, right+"/") || strings.HasPrefix(right, left+"/")
}

func (r *returnRules) permits(item *wire.Output, bound fleet.Outputs) bool {
	name := item.GetPath()
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00*?[]:") ||
		slices.Contains(strings.Split(strings.ToLower(name), "/"), ".git") || !slices.Contains(bound.Paths, name) ||
		item.Delivery < denyFiles || item.Delivery > r.Manifest.Outputs.Files {
		return false
	}
	if dumpName(name) && !item.Dump || item.Dump && item.Delivery > r.Manifest.Outputs.Dumps {
		return false
	}
	for other := range r.paths {
		if overlapsOutput(name, other) {
			return false
		}
	}
	return !r.inputAlias(name) && r.clean(name) == name
}

func (r *returnRules) inputAlias(name string) bool {
	for _, input := range r.Manifest.PortableInputs {
		if overlapsOutput(input.Path, name) {
			return true
		}
	}
	for _, edit := range r.Manifest.Edits {
		if overlapsOutput(edit.Path, name) {
			return true
		}
	}
	return overlapsOutput(filepath.Join(r.Manifest.Tree, name), r.Manifest.Pins.LockPath)
}

func dumpName(name string) bool {
	for part := range strings.SplitSeq(strings.ToLower(name), "/") {
		if part == "dump" || part == "dumps" || part == "core" || strings.HasPrefix(part, "core.") ||
			strings.HasSuffix(part, ".dmp") || strings.HasSuffix(part, ".dump") || strings.HasSuffix(part, ".core") ||
			strings.HasSuffix(part, ".hprof") || strings.HasSuffix(part, ".mdmp") {
			return true
		}
	}
	return false
}

func dumpContent(data []byte) bool {
	const elfType = 16
	return bytes.HasPrefix(data, []byte("MDMP")) || bytes.HasPrefix(data, []byte("JAVA PROFILE ")) ||
		bytes.HasPrefix(data, []byte("\x7fELF")) && len(data) >= elfType+2 &&
			(data[elfType] == 4 || data[elfType+1] == 4)
}

func (r *returnRules) readings(sample *fleetv1.FleetReadings) bool {
	if sample == nil || !knownMessage(sample.ProtoReflect()) || sample.AttemptId != r.Fence.AttemptId ||
		!proto.Equal(sample.Machine, r.Fence.Machine) || sample.GetWallUsec() < 0 || sample.GetCpuUsec() < 0 {
		return false
	}
	for index, device := range sample.DeviceIds {
		if !slices.Contains(r.Manifest.DeviceIds, device) || slices.Contains(sample.DeviceIds[:index], device) {
			return false
		}
	}
	actual := sample.Actual
	return finiteReading(actual.GetCpuCores()) && finiteReading(sample.GetGpuUtilization()) &&
		actual.GetRamBytes() >= 0 && actual.GetGpuCount() >= 0 && actual.GetVramBytes() >= 0
}

func finiteReading(value float64) bool { return value >= 0 && !math.IsInf(value, 1) }

func (r *returnRules) validResult(result *fleetv1.FleetResult) bool {
	if result == nil || result.AttemptId != r.Fence.AttemptId || result.LeaseId != r.Fence.LeaseId ||
		!proto.Equal(result.Machine, r.Fence.Machine) || r.diagnostic(result.Explanation) != result.Explanation {
		return false
	}
	switch result.Outcome {
	case fleetv1.FleetOutcome_FLEET_OUTCOME_UNSPECIFIED:
		return false
	case fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED:
		return result.ExitStatus != nil && *result.ExitStatus == 0 && !result.EffectUncertain
	case fleetv1.FleetOutcome_FLEET_OUTCOME_FAILED:
		return result.ExitStatus == nil || *result.ExitStatus != 0
	default:
		return true
	}
}

func outputSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// The peer cannot choose the storage key or caller's evidence identity.
func evidenceID(fence *wire.Fence, name string) (string, error) {
	owner, err := messageDigest(fence)
	if err != nil {
		return "", errReturn
	}
	return outputSHA([]byte(owner + "/" + name)), nil
}

func (r *returnRules) validate(receipt *wire.Receipt) error {
	if receipt == nil || !r.validResult(receipt.Result) || !r.readings(receipt.Readings) ||
		receipt.InstalledTreeSha256 != r.Manifest.InstalledTreeSha256 || receipt.ClosureSha256 != r.Manifest.Tool.ClosureSha256 ||
		!proto.Equal(receipt.Base, r.Manifest.Comparison.GetBase()) {
		return errReturn
	}
	if _, err := ReceiptSHA256(r.Fence, receipt); err != nil {
		return errReturn
	}
	return r.validateFiles(receipt.Artifacts)
}

func (r *returnRules) validateFiles(artifacts []*wire.Artifact) error {
	remaining := r.Manifest.Outputs.GetMaxBytes()
	seen := make(map[string]bool)
	sizes := make(map[string]int64)
	for _, artifact := range artifacts {
		name, ref := artifact.Output.GetPath(), artifact.Evidence
		id, err := evidenceID(r.Fence, name)
		if err != nil || seen[name] || artifact.Output.GetDelivery() != returnFiles ||
			!proto.Equal(r.paths[name], artifact.Output) || ref.GetArtifactId() != id {
			return errReturn
		}
		if !validSHA256(ref.Sha256) || ref.SizeBytes < 0 || ref.SizeBytes > remaining {
			return errReturn
		}
		if size, ok := sizes[ref.Sha256]; ok && size != ref.SizeBytes {
			return errReturn
		}
		sizes[ref.Sha256], seen[name] = ref.SizeBytes, true
		remaining -= ref.SizeBytes
	}
	return r.required(seen, true)
}

func (r *returnRules) required(seen map[string]bool, returning bool) error {
	for name, output := range r.paths {
		if output.Required && !seen[name] && (!returning || output.Delivery == returnFiles) {
			return errReturn
		}
	}
	return nil
}

// Each step opens a single component relative to an already pinned directory.
// O_NOFOLLOW on just the final pathname would still permit an ancestor redirect.
const artifactDirectoryMode = 0o700

type outputDir struct{ *os.File }

func directoryAt(parent int, part string, create bool) (outputDir, error) {
	if create {
		err := unix.Mkdirat(parent, part, artifactDirectoryMode)
		if err == nil && unix.Fsync(parent) != nil || err != nil && !errors.Is(err, unix.EEXIST) {
			return outputDir{}, errReturn
		}
	}
	fd, err := unix.Openat(parent, part, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return outputDir{}, errReturn
	}
	return outputDir{os.NewFile(uintptr(fd), part)}, nil
}

func outputRoot(path string, create bool) (outputDir, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return outputDir{}, errReturn
	}
	dir, err := directoryAt(unix.AT_FDCWD, "/", false)
	if err != nil {
		return outputDir{}, err
	}
	parts := strings.Split(path[1:], "/")
	for index, part := range parts {
		next, openErr := directoryAt(dir.fd(), part, create && index == len(parts)-1)
		closeErr := dir.Close()
		if openErr != nil {
			return outputDir{}, openErr
		}
		if closeErr != nil {
			return outputDir{}, errors.Join(errReturn, next.Close())
		}
		dir = next
	}
	return dir, nil
}

func (d outputDir) fd() int { return int(d.Fd()) }

func (d outputDir) private() bool {
	var info unix.Stat_t
	return unix.Fstat(d.fd(), &info) == nil && int(info.Uid) == os.Geteuid() && info.Mode&0o077 == 0
}

func (d outputDir) stat(name string) (unix.Stat_t, error) {
	var info unix.Stat_t
	err := unix.Fstatat(d.fd(), name, &info, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.ENOENT) {
		return info, fs.ErrNotExist
	}
	if err != nil {
		return info, errReturn
	}
	return info, nil
}

func unchanged(before, after unix.Stat_t) bool {
	return before.Ino == after.Ino && before.Dev == after.Dev && before.Ctim == after.Ctim &&
		before.Size == after.Size && before.Mode == after.Mode && before.Nlink == after.Nlink
}

func (d outputDir) read(name string, limit int64) ([]byte, error) {
	before, err := d.stat(name)
	if err != nil {
		return nil, err
	}
	if before.Mode&unix.S_IFMT != unix.S_IFREG || before.Nlink != 1 || before.Size < 0 || before.Size > limit {
		return nil, errReturn
	}
	fd, err := unix.Openat(d.fd(), name, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, errReturn
	}
	file := os.NewFile(uintptr(fd), name)
	defer file.Close()
	var opened unix.Stat_t
	if unix.Fstat(fd, &opened) != nil || !unchanged(before, opened) {
		return nil, errReturn
	}
	data, err := io.ReadAll(io.LimitReader(file, before.Size))
	after, statErr := d.stat(name)
	if err != nil || statErr != nil || int64(len(data)) != before.Size || !unchanged(before, after) ||
		unix.Fstat(fd, &opened) != nil || !unchanged(before, opened) {
		return nil, errReturn
	}
	return data, nil
}

// Read the *whole* reports tree after drain. A second inventory checks for
// replacements during the walk, including changes to earlier siblings.
type reportSet struct {
	*returnRules
	remaining int64
	files     map[string][]byte
	stats     map[string]unix.Stat_t
}

func (s *reportSet) walk(ctx context.Context, dir outputDir, prefix string, verify bool) error {
	defer dir.Close()
	before, err := dir.stat(".")
	if err != nil {
		return errReturn
	}
	names, err := dir.Readdirnames(-1)
	if err != nil {
		return errReturn
	}
	for _, part := range names {
		name := prefix + part
		info, statErr := dir.stat(part)
		if statErr != nil || ctx.Err() != nil || verify && !unchanged(s.stats[name], info) {
			return errReturn
		}
		s.stats[name] = info
		if info.Mode&unix.S_IFMT == unix.S_IFDIR {
			err = s.subtree(ctx, dir, name, part, verify)
		} else if !verify {
			err = s.take(dir, name, part, info)
		}
		if err != nil {
			return err
		}
		after, statErr := dir.stat(part)
		if statErr != nil || !unchanged(info, after) {
			return errReturn
		}
	}
	after, err := dir.stat(".")
	if err != nil || !unchanged(before, after) {
		return errReturn
	}
	return nil
}

func (s *reportSet) subtree(ctx context.Context, dir outputDir, name, part string, verify bool) error {
	for path := range s.paths {
		if strings.HasPrefix(path, name+"/") {
			child, err := directoryAt(dir.fd(), part, false)
			if err != nil {
				return err
			}
			return s.walk(ctx, child, name+"/", verify)
		}
	}
	return errReturn
}

func (s *reportSet) take(dir outputDir, name, part string, info unix.Stat_t) error {
	item := s.paths[name]
	if item == nil || item.Delivery == denyFiles || info.Size > s.remaining {
		return errReturn
	}
	data, err := dir.read(part, s.remaining)
	if err != nil || !item.Dump && dumpContent(data) {
		return errReturn
	}
	s.remaining -= int64(len(data))
	s.files[name] = data
	return nil
}

func (r *returnRules) inspect(ctx context.Context, path string) (map[string][]byte, error) {
	set := reportSet{r, r.Manifest.Outputs.GetMaxBytes(), make(map[string][]byte), make(map[string]unix.Stat_t)}
	var root unix.Stat_t
	for pass := range 2 {
		dir, err := outputRoot(path, false)
		if err != nil {
			return nil, err
		}
		info, err := dir.stat(".")
		if err != nil || pass != 0 && !unchanged(root, info) {
			return nil, errors.Join(errReturn, dir.Close())
		}
		root = info
		if walkErr := set.walk(ctx, dir, "", pass != 0); walkErr != nil {
			return nil, walkErr
		}
	}
	seen := make(map[string]bool)
	for name := range set.files {
		seen[name] = true
	}
	return set.files, r.required(seen, false)
}
