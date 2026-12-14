package fleet

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
)

// Selection comes from the requester and trusted controller installation,
// never the project file. An empty InstalledCommit means no installed source
// was selected. CommonDir belongs to Repository, not an arbitrary ref supplier.
type Selection struct {
	Repository      string
	CommonDir       string
	CodeCommit      string
	InstalledCommit string
	RequiredProfile string
	RequiredSource  fleetv1.FleetSource
	Edits           []Edit
}

// Edit binds the allowed delta from the code commit, including deletions.
type Edit struct {
	Path    string
	SHA256  string
	Deleted bool
}

// Resolution is the result of read-only local object lookup. No declaration
// is different from a failed lookup. Draft bytes never enter this interface.
type Resolution struct {
	Source      fleetv1.FleetSource
	Code        *fleetv1.FleetRevision
	Declaration *fleetv1.FleetRevision
	Manifest    *Declaration
	LockSHA256  map[string]string // by lock path in the pinned code tree
}

// Resolver reads only immutable local Git objects from the requesting repository.
type Resolver interface {
	Resolve(context.Context, Selection) (Resolution, error)
}

// Binding carries the real occurrence keys and independent controller pins.
// A reproduction has its own key and a reference to the original work.
type Binding struct {
	Checkout     Checkout // private revalidation selectors; never a source of authority
	Submitted    *fleetv1.FleetDimensions
	Provenance   *fleetv1.FleetProvenance
	Prior        []*fleetv1.FleetFeedback
	Selection    Selection
	RequestID    string
	Arrived      time.Time
	Keys         []*fleetv1.FleetWorkKey
	Reproduces   *fleetv1.FleetWorkKey
	Argv         []string
	Minimum      Dimensions // existing gate requirements cannot be relaxed by a profile
	Files        []string   // requested capture artifacts
	Origin       *fleetv1.FleetMachine
	Runner       *fleetv1.FleetComponent
	Capabilities *fleetv1.FleetComponent
	Policy       *fleetv1.FleetComponent
}

// Checkout identifies the working copy and any shell client on its origin.
type Checkout struct {
	Host, Directory, StepBase, Comparison string
	BootID, Mapping, Material             string
	PID                                   int
	Start                                 int64
}

// Binder resolves anew for Revalidate and refuses every changed pin. Only
// genuinely unconfigured work may produce a legacy, origin-only request.
// Failure yields no request, never an instruction to execute locally.
type Binder interface {
	Bind(context.Context, Binding) (*fleetv1.FleetRequest, error)
	Revalidate(context.Context, Binding, *fleetv1.FleetRequest) error
}

// LocalBinder always obtains its own trusted resolution. No caller-supplied
// draft, parsed profile or previously resolved pin can stand in for that read.
type LocalBinder struct{ Resolver LocalResolver }

// Bind builds an immutable request, not a grant or a dispatch decision.
func (binder LocalBinder) Bind(ctx context.Context, binding Binding) (*fleetv1.FleetRequest, error) {
	request, _, err := binder.BindProfile(ctx, binding)
	return request, err
}

// BindProfile returns the exact declaration policy selected by Bind, so a
// caller can verify live workspace bytes against that same resolution.
func (binder LocalBinder) BindProfile(ctx context.Context, binding Binding) (*fleetv1.FleetRequest, Profile, error) {
	if err := binding.validate(); err != nil {
		return nil, Profile{}, err
	}
	resolved, err := binder.Resolver.Resolve(ctx, binding.Selection)
	if err != nil {
		return nil, Profile{}, err
	}
	return resolved.bindProfile(binding)
}

// BindApprovedProfile reconstructs a request from a destination's trusted
// snapshot without opening the origin repository on that machine.
func (resolved Resolution) BindApprovedProfile(binding Binding) (*fleetv1.FleetRequest, Profile, error) {
	if err := binding.validate(); err != nil {
		return nil, Profile{}, err
	}
	sel := binding.Selection
	if resolved.Source != sel.RequiredSource || resolved.Code.GetCommit() != sel.CodeCommit ||
		sel.InstalledCommit != "" && resolved.Declaration.GetCommit() != sel.InstalledCommit ||
		resolved.Source == projectSource && resolved.Declaration.GetCommit() != sel.CodeCommit {
		return nil, Profile{}, errors.New("changed approved resolution")
	}
	return resolved.bindProfile(binding)
}

func (resolved Resolution) bindProfile(binding Binding) (*fleetv1.FleetRequest, Profile, error) {
	name, profile, err := resolved.match(binding)
	if err != nil {
		return nil, Profile{}, err
	}
	pins := &fleetv1.FleetPins{CodeRevision: resolved.Code, Runner: binding.Runner, Capabilities: binding.Capabilities,
		Policy: binding.Policy, Source: originSource}
	request := &fleetv1.FleetRequest{
		RequestId: binding.RequestID, Arrived: timestamppb.New(binding.Arrived), Keys: binding.Keys,
		Argv: binding.Argv, Origin: binding.Origin, Pins: pins, Reproduces: binding.Reproduces,
		Minimum: binding.Minimum.Wire(), OriginOnly: true,
		Submitted: binding.Submitted, Provenance: binding.Provenance, Prior: binding.Prior,
	}
	if name != "" {
		pins.Source = resolved.Source
		if pins.Source == installedSource {
			pins.DeclarationRef = InstalledRef
		}
		pins.Declaration = resolved.Declaration
		pins.DeclarationVersion = resolved.Manifest.Version
		pins.Profile = name
		pins.ToolEntry = profile.Toolchain.Entry
		pins.LockPath = path.Join(profile.Tree, profile.Toolchain.Lock)
		pins.LockSha256 = resolved.LockSHA256[pins.LockPath]
		request.OriginOnly = profile.Locality == LocalityOrigin
		request.Minimum = binding.Minimum.withFloor(profile.Minimum).Wire()
		request.Estimate = profile.Estimate.Wire()
	}
	request = proto.CloneOf(request)
	if request.Provenance != nil {
		Size(request)
	}
	return request, profile, nil
}

func (d Dimensions) withFloor(floor Dimensions) Dimensions {
	return Dimensions{CPUCores: larger(d.CPUCores, floor.CPUCores), RAMBytes: larger(d.RAMBytes, floor.RAMBytes),
		GPUCount: larger(d.GPUCount, floor.GPUCount), VRAMBytes: larger(d.VRAMBytes, floor.VRAMBytes)}
}

func larger[T int64 | float64](first, second *T) *T {
	if first == nil || (second != nil && *second > *first) {
		return second
	}
	return first
}

func (r Resolution) match(binding Binding) (string, Profile, error) {
	sel := binding.Selection
	var profiles map[string]Profile
	if r.Manifest != nil {
		profiles = r.Manifest.Profiles
	}
	for name, profile := range profiles {
		if !slices.Equal(profile.Argv, binding.Argv) {
			continue
		}
		if sel.RequiredProfile != "" && name != sel.RequiredProfile {
			return "", Profile{}, errors.New("command differs from required profile")
		}
		if !allowsEdits(profile, sel.Edits) || !allowsFiles(profile, binding.Files) {
			return "", Profile{}, errors.New("edit or artifact outside profile policy")
		}
		return name, profile, nil
	}
	if sel.RequiredProfile != "" || (sel.RequiredSource != 0 && sel.RequiredSource != originSource) ||
		len(sel.Edits) != 0 {
		return "", Profile{}, errors.New("missing required command profile")
	}
	return "", Profile{}, nil
}

func allowsEdits(profile Profile, edits []Edit) bool {
	seen := make(map[string]bool)
	for _, edit := range edits {
		if seen[edit.Path] || !slices.Contains(profile.Edits, edit.Path) {
			return false
		}
		if (edit.Deleted && edit.SHA256 != "") || (!edit.Deleted && !validDigest(edit.SHA256)) {
			return false
		}
		seen[edit.Path] = true
	}
	return true
}

func allowsFiles(profile Profile, files []string) bool {
	for _, file := range files {
		// Capture files use repository paths; the profile uses tree-relative paths.
		allowed := slices.ContainsFunc(profile.Outputs.Paths, func(name string) bool {
			return file == path.Join(profile.Tree, name)
		})
		if profile.Outputs.Return == DeliveryDeny || !allowed {
			return false
		}
	}
	return true
}

func (b Binding) validate() error {
	if !ValidSubmission(b.Submitted) {
		return errors.New("invalid submitted estimate")
	}
	if strings.TrimSpace(b.RequestID) == "" || b.Arrived.IsZero() || !timestamppb.New(b.Arrived).IsValid() ||
		!literal(b.Argv) ||
		!b.Minimum.valid() {
		return errors.New("invalid request identity, arrival, command or minimum")
	}
	if b.Origin.GetMachineId() == "" || b.Origin.GetIncarnation() == "" {
		return errors.New("missing bound origin")
	}
	for _, pin := range []*fleetv1.FleetComponent{b.Runner, b.Capabilities, b.Policy} {
		if strings.TrimSpace(pin.GetVersion()) == "" || !validDigest(pin.GetSha256()) {
			return errors.New("invalid runner, capability or policy provenance")
		}
	}
	return b.validateKeys()
}

func (b Binding) validateKeys() error {
	const reproduction = fleetv1.FleetWorkKind_FLEET_WORK_KIND_REPRODUCTION
	if len(b.Keys) == 0 || (b.Keys[0].GetKind() == reproduction) != (b.Reproduces != nil) {
		return errors.New("missing occurrence or invalid reproduction link")
	}
	if b.Reproduces != nil && !b.validKey(b.Reproduces) {
		return errors.New("invalid original work key")
	}
	for i, key := range b.Keys {
		if !b.validKey(key) || proto.Equal(key, b.Reproduces) {
			return errors.New("invalid occurrence key")
		}
		if i > 0 &&
			(b.Keys[0].Kind != fleetv1.FleetWorkKind_FLEET_WORK_KIND_CAPTURE || key.Kind != fleetv1.FleetWorkKind_FLEET_WORK_KIND_EVIDENCE_RUN) {
			return errors.New("only a capture can group evidence runs")
		}
		for _, earlier := range b.Keys[:i] {
			if earlier.Kind == key.Kind && earlier.WorkId == key.WorkId {
				return errors.New("duplicate occurrence key")
			}
		}
	}
	return nil
}

func (b Binding) validKey(key *fleetv1.FleetWorkKey) bool {
	_, known := fleetv1.FleetWorkKind_name[int32(key.GetKind())]
	return known && key.GetKind() != 0 && key.Repository == b.Selection.Repository &&
		strings.TrimSpace(key.WorkId) != ""
}

// Revalidate compares the entire independently rebuilt message, including
// optional field presence, occurrence identities and controller components.
func (binder LocalBinder) Revalidate(ctx context.Context, binding Binding, previous *fleetv1.FleetRequest) error {
	current, err := binder.Bind(ctx, binding)
	if err != nil {
		return err
	}
	if !proto.Equal(current, previous) {
		return errors.New("fleet request or pins changed; blocked pending fresh binding")
	}
	return nil
}

// ValidSubmission also checks the broker's microseconds per second representation.
func ValidSubmission(d *fleetv1.FleetDimensions) bool {
	return ValidEstimate(d) && d.GetCpuCores()*1e6 < math.MaxInt64
}

// Size keeps measured, submitted, default and minimum dimensions independent. Prior is newest first.
func Size(request *fleetv1.FleetRequest) {
	provenance := request.Provenance
	provenance.SizingSources = map[string]string{}
	measured := new(fleetv1.FleetDimensions)
	for _, pair := range request.Prior {
		if !Comparable(provenance, pair) {
			continue
		}
		actual := pair.Actual
		if measured.CpuCores == nil {
			measured.CpuCores = actual.CpuCores
		}
		if measured.RamBytes == nil {
			measured.RamBytes = actual.RamBytes
		}
		if measured.GpuCount == nil {
			measured.GpuCount = actual.GpuCount
		}
		if measured.VramBytes == nil {
			measured.VramBytes = actual.VramBytes
		}
	}
	submitted, profile, minimum := amounts(request.Submitted), amounts(request.Estimate), amounts(request.Minimum)
	sources := provenance.SizingSources
	provenance.Sizing = &fleetv1.FleetDimensions{
		CpuCores: sizeAmount(
			sources,
			"cpu_cores",
			measured.CpuCores,
			submitted.CpuCores,
			profile.CpuCores,
			minimum.CpuCores,
		),
		RamBytes: sizeAmount(
			sources,
			"ram_bytes",
			measured.RamBytes,
			submitted.RamBytes,
			profile.RamBytes,
			minimum.RamBytes,
		),
		GpuCount: sizeAmount(
			sources,
			"gpu_count",
			measured.GpuCount,
			submitted.GpuCount,
			profile.GpuCount,
			minimum.GpuCount,
		),
		VramBytes: sizeAmount(
			sources,
			"vram_bytes",
			measured.VramBytes,
			submitted.VramBytes,
			profile.VramBytes,
			minimum.VramBytes,
		),
	}
}

func amounts(d *fleetv1.FleetDimensions) *fleetv1.FleetDimensions {
	if d == nil {
		return new(fleetv1.FleetDimensions)
	}
	return d
}

func sizeAmount[T int64 | float64](sources map[string]string, name string, history, submitted, profile, floor *T) *T {
	value, source := profile, "profile"
	if submitted != nil {
		value, source = submitted, "requester"
	}
	if history != nil {
		value, source = history, "history"
	}
	if floor != nil && (value == nil || *floor > *value) {
		value, source = floor, "minimum"
	}
	if value == nil {
		source = "fallback"
	}
	sources[name] = source
	return copyAmount(value)
}

// Comparable excludes unsuccessful attempts and unknown or different environments.
func Comparable(p *fleetv1.FleetProvenance, pair *fleetv1.FleetFeedback) bool {
	other := pair.GetProvenance()
	return p != nil && other != nil && p.Project != "" && p.Project == other.Project && p.Workload != "" &&
		p.Workload == other.Workload &&
		p.Environment != "" &&
		p.Environment == other.Environment &&
		pair.Outcome == fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED &&
		pair.Actual != nil &&
		proto.Size(pair.Actual) > 0
}

// Comparisons turns attributable execution counters into like-for-like feedback.
type Comparisons struct{}

// Compare computes actual minus submitted for each known pair.
func (Comparisons) Compare(comparison Comparison) (*fleetv1.FleetFeedback, error) {
	key := comparison.Key
	if key.AttemptID == "" || key.RequestID == "" || comparison.Request.GetRequestId() != key.RequestID ||
		comparison.Result.GetAttemptId() != key.AttemptID ||
		comparison.Result.LeaseId != key.LeaseID ||
		!ValidSubmission(comparison.Request.Submitted) {
		return nil, errors.New("invalid attempt comparison")
	}
	readings := proto.CloneOf(comparison.Readings)
	if readings == nil {
		readings = new(fleetv1.FleetReadings)
	}
	if readings.AttemptId != "" && readings.AttemptId != key.AttemptID {
		return nil, errors.New("readings from another attempt")
	}
	readings.AttemptId = key.AttemptID
	actual := executionAmounts(readings)
	if !ValidEstimate(actual) {
		return nil, errors.New("invalid actual")
	}
	outcome := comparison.Result.Outcome
	if comparison.Result.EffectUncertain {
		outcome = fleetv1.FleetOutcome_FLEET_OUTCOME_UNCERTAIN
	}
	pair := &fleetv1.FleetFeedback{
		RequestId:   key.RequestID,
		AttemptId:   key.AttemptID,
		GrantId:     key.GrantID,
		Provenance:  comparison.Request.Provenance,
		Submitted:   comparison.Request.Submitted,
		Actual:      actual,
		Readings:    readings,
		SignedError: estimateError(actual, comparison.Request.Submitted),
		Outcome:     outcome,
	}
	if outcome == fleetv1.FleetOutcome_FLEET_OUTCOME_SUCCEEDED {
		pair.Estimate = actual
	}
	return proto.CloneOf(pair), nil
}

func executionAmounts(readings *fleetv1.FleetReadings) *fleetv1.FleetDimensions {
	actual := amounts(readings.Actual)
	if readings.CpuUsec != nil || readings.WallUsec != nil {
		actual.CpuCores = nil
		if readings.CpuUsec != nil && readings.GetWallUsec() > 0 && readings.GetCpuUsec() >= 0 {
			actual.CpuCores = proto.Float64(float64(readings.GetCpuUsec()) / float64(readings.GetWallUsec()))
		}
	}
	ids := map[string]bool{}
	for _, id := range readings.DeviceIds {
		if id != "" {
			ids[id] = true
		}
	}
	for _, device := range readings.Devices {
		if id := device.GetDeviceId(); id != "" {
			ids[id] = true
		}
	}
	if len(ids) > 0 {
		actual.GpuCount = proto.Int64(int64(len(ids)))
	}
	if proto.Size(actual) == 0 {
		return nil
	}
	readings.Actual = actual
	return actual
}

func estimateError(actual, submitted *fleetv1.FleetDimensions) *fleetv1.FleetDimensions {
	if actual == nil || submitted == nil {
		return nil
	}
	delta := &fleetv1.FleetDimensions{
		CpuCores:  difference(actual.CpuCores, submitted.CpuCores),
		RamBytes:  difference(actual.RamBytes, submitted.RamBytes),
		GpuCount:  difference(actual.GpuCount, submitted.GpuCount),
		VramBytes: difference(actual.VramBytes, submitted.VramBytes),
	}
	if proto.Size(delta) == 0 {
		return nil
	}
	return delta
}

func difference[T int64 | float64](actual, submitted *T) *T {
	if actual == nil || submitted == nil {
		return nil
	}
	delta := *actual - *submitted
	return &delta
}

// PairText intentionally excludes command, requester and raw machine data.
func PairText(pair *fleetv1.FleetFeedback) string {
	return fmt.Sprintf(
		"%s submitted [%s] actual [%s] error (actual-submitted) [%s] sizing %v",
		pair.GetOutcome(),
		amountText(pair.GetSubmitted()),
		amountText(pair.GetActual()),
		amountText(pair.GetSignedError()),
		pair.GetProvenance().GetSizingSources(),
	)
}

func amountText(dimensions *fleetv1.FleetDimensions) string {
	if dimensions == nil {
		return "unknown"
	}
	var fields []string
	if dimensions.CpuCores != nil {
		fields = append(fields, fmt.Sprintf("%g cores", *dimensions.CpuCores))
	}
	if dimensions.RamBytes != nil {
		fields = append(fields, fmt.Sprintf("%d RAM bytes", *dimensions.RamBytes))
	}
	if dimensions.GpuCount != nil {
		fields = append(fields, fmt.Sprintf("%d GPUs", *dimensions.GpuCount))
	}
	if dimensions.VramBytes != nil {
		fields = append(fields, fmt.Sprintf("%d VRAM bytes", *dimensions.VramBytes))
	}
	return strings.Join(fields, ", ")
}

// PublicPair allows only dimensions and execution counters across the presentation boundary.
func PublicPair(pair *fleetv1.FleetFeedback, self bool) *fleetv1.FleetFeedback {
	if pair == nil {
		return nil
	}
	safe := &fleetv1.FleetFeedback{
		Submitted:   pair.Submitted,
		Actual:      pair.Actual,
		SignedError: pair.SignedError,
		Estimate:    pair.Estimate,
		Outcome:     pair.Outcome,
		Completed:   pair.Completed,
		Provenance:  proto.CloneOf(pair.Provenance),
	}
	if self {
		safe.RequestId, safe.AttemptId, safe.GrantId = pair.RequestId, pair.AttemptId, pair.GrantId
		safe.ReadingsId, safe.ResultId = pair.ReadingsId, pair.ResultId
	} else if safe.Provenance != nil {
		safe.Provenance.Session = ""
		safe.Provenance.Role = ""
	}
	if r := pair.Readings; r != nil {
		safe.Readings = &fleetv1.FleetReadings{
			CpuUsec:        r.CpuUsec,
			WallUsec:       r.WallUsec,
			GpuUtilization: r.GpuUtilization,
		}
	}
	return safe
}
