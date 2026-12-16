package fleettransport

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"

	"google.golang.org/protobuf/proto"

	fleetv1 "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ReviewedVersion is the only managed-gate exchange this build executes. A
// descriptor with any other version is refused before execution, never ignored.
const ReviewedVersion = 1

// ErrReviewed means the managed-gate exchange is absent, unknown or incomplete.
// Its message never names the rejected bytes.
var ErrReviewed = errors.New("invalid reviewed exchange")

// ErrReviewedPermission means no permission, or one for different reviewed
// material, proof, deployment or tool. Nothing reviewed starts.
var ErrReviewedPermission = errors.New("reviewed permission absent or different")

// ErrReviewedSubstitution means the grant or attempt is not the exact request
// and attempt the binding was approved for.
var ErrReviewedSubstitution = errors.New("reviewed binding does not match its grant")

// checkReviewed accepts only an absent descriptor (a legacy manifest) or a
// complete v1 descriptor. Partial support is never executed.
func checkReviewed(exchange *wire.ReviewedExchange) error {
	if exchange == nil {
		return nil
	}
	if exchange.GetVersion() != ReviewedVersion {
		return ErrReviewed
	}
	if !positiveBlob(exchange.GetSource()) || !positiveBlob(exchange.GetRequest()) {
		return ErrReviewed
	}
	if !validSHA256(exchange.GetTransferSha256()) || len(exchange.GetOutputs()) == 0 {
		return ErrReviewed
	}
	for _, output := range exchange.GetOutputs() {
		if output.GetPath() == "" || output.GetDelivery() == wire.Delivery_DELIVERY_UNSPECIFIED {
			return ErrReviewed
		}
	}
	return nil
}

func positiveBlob(blob *wire.Blob) bool {
	return blob != nil && validSHA256(blob.GetSha256()) && blob.GetSizeBytes() > 0
}

// ReviewedBinding is the typed local form of one approved reviewed occurrence.
// It is never serialized as is: Encoded derives the wire exchange and the blobs
// that the existing chunk protocol carries. The zero value has no authority.
//
// The reviewed source, the broker candidate, the proof generation and the
// deployment generation are separate facts. Only the source, the exact request
// and the approved outputs enter the transfer commitment. Candidate, proof,
// deployment and tool are checked by the independently derived permission.
type ReviewedBinding struct {
	Version    uint32
	Source     ReviewedSource
	Candidate  string
	Proof      uint64
	Deployment string
	Request    ReviewedRequest
	Tool       ReviewedTool
	Outputs    []ReviewedOutput
}

// ReviewedSource is the approved reviewed tree at one revision. Its canonical
// encoding is JSON over these fields with files strictly ordered by path, so a
// tree has exactly one blob and one digest.
type ReviewedSource struct {
	Revision string         `json:"revision"`
	Files    []ReviewedFile `json:"files"`
}

// ReviewedFile is one regular file of the reviewed tree. Content is referenced
// by digest and size, never embedded.
type ReviewedFile struct {
	Path      string `json:"path"`
	Mode      uint32 `json:"mode"`
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size"`
}

// ReviewedRequest is the exact approved Warden request and its attempt. The
// message is held locally and compared byte for byte; it is never a route.
type ReviewedRequest struct {
	RequestID string
	AttemptID string
	Message   *fleetv1.FleetRequest
}

// ReviewedTool is the reviewed environment and tool identity. The lock and the
// closure are measured digests; the entry names the trusted tool only.
type ReviewedTool struct {
	Entry         string
	LockSHA256    string
	ClosureSHA256 string
}

// ReviewedOutput maps one approved output path to its private member. Private
// is relative to the reviewed layout: either its result file or a member under
// its member directory. Private never crosses the wire.
type ReviewedOutput struct {
	Path     string
	Required bool
	Delivery wire.Delivery
	Private  string
}

// ReviewedPermission is derived independently by the Authority from approval
// facts. Matches compares it against the binding it is asked to authorize.
type ReviewedPermission struct {
	Transfer   string
	Proof      uint64
	Deployment string
	Tool       ReviewedTool
}

// ReviewedLayout is the installed private stream layout for reviewed work.
// Root is the installed reporter root and must equal Installed.Reports; Result
// and Members are relative paths beneath it and never overlap.
type ReviewedLayout struct {
	Root    string
	Result  string
	Members string
}

// Validate refuses an empty root and any layout whose result and member
// directory overlap or escape the reporter root.
func (l ReviewedLayout) Validate() error {
	if l.Root == "" || !logicalPath(l.Result) || !logicalPath(l.Members) || l.Result == l.Members ||
		strings.HasPrefix(l.Result, l.Members+"/") || strings.HasPrefix(l.Members, l.Result+"/") {
		return ErrReviewed
	}
	return nil
}

// Encode returns the canonical source blob. It refuses any tree not in strict path order.
func (s ReviewedSource) Encode() ([]byte, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return nil, ErrReviewed
	}
	return data, nil
}

func (s ReviewedSource) validate() error {
	if !validCommit(s.Revision) || len(s.Files) == 0 {
		return ErrReviewed
	}
	for i, file := range s.Files {
		if !logicalPath(file.Path) || (file.Mode != 0o644 && file.Mode != 0o755) ||
			!validSHA256(file.SHA256) || file.SizeBytes < 0 {
			return ErrReviewed
		}
		if i > 0 && s.Files[i-1].Path >= file.Path {
			return ErrReviewed
		}
	}
	return nil
}

// encode is the deterministic protobuf encoding of the exact request.
func (r ReviewedRequest) encode() ([]byte, error) {
	if r.RequestID == "" || r.AttemptID == "" || r.Message == nil || r.Message.GetRequestId() != r.RequestID {
		return nil, ErrReviewed
	}
	data, err := proto.MarshalOptions{Deterministic: true}.Marshal(r.Message)
	if err != nil || len(data) == 0 {
		return nil, ErrReviewed
	}
	return data, nil
}

func (t ReviewedTool) validate() error {
	if t.Entry == "" || strings.TrimSpace(t.Entry) != t.Entry || !validSHA256(t.LockSHA256) ||
		!validSHA256(t.ClosureSHA256) {
		return ErrReviewed
	}
	return nil
}

func (b *ReviewedBinding) validate() error {
	if b == nil || b.Version != ReviewedVersion || !validCommit(b.Candidate) || b.Proof == 0 ||
		b.Deployment == "" || strings.TrimSpace(b.Deployment) != b.Deployment {
		return ErrReviewed
	}
	if err := b.Source.validate(); err != nil {
		return err
	}
	if _, err := b.Request.encode(); err != nil {
		return err
	}
	if err := b.Tool.validate(); err != nil {
		return err
	}
	if len(b.Outputs) == 0 {
		return ErrReviewed
	}
	paths := make(map[string]bool, len(b.Outputs))
	privates := make(map[string]bool, len(b.Outputs))
	for _, out := range b.Outputs {
		if !logicalPath(out.Path) || !logicalPath(out.Private) || out.Delivery == wire.Delivery_DELIVERY_UNSPECIFIED ||
			paths[out.Path] || privates[out.Private] {
			return ErrReviewed
		}
		paths[out.Path], privates[out.Private] = true, true
	}
	return nil
}

// Encoded derives the private exchange for the manifest and the blobs it
// names, keyed by digest. The transfer commitment covers the version, both
// blobs and the approved outputs; it is the exchange's TransferSha256.
func (b *ReviewedBinding) Encoded() (*wire.ReviewedExchange, map[string][]byte, error) {
	if err := b.validate(); err != nil {
		return nil, nil, err
	}
	source, err := b.Source.Encode()
	if err != nil {
		return nil, nil, err
	}
	request, err := b.Request.encode()
	if err != nil {
		return nil, nil, err
	}
	exchange := &wire.ReviewedExchange{
		Version: ReviewedVersion,
		Source:  blobFor(source),
		Request: blobFor(request),
	}
	for _, out := range b.Outputs {
		exchange.Outputs = append(exchange.Outputs, &wire.Output{
			Path:     out.Path,
			Required: out.Required,
			Delivery: out.Delivery,
		})
	}
	commitment, err := messageDigest(exchange)
	if err != nil {
		return nil, nil, ErrReviewed
	}
	exchange.TransferSha256 = commitment
	if err := checkReviewed(exchange); err != nil {
		return nil, nil, err
	}
	blobs := map[string][]byte{exchange.GetSource().GetSha256(): source, exchange.GetRequest().GetSha256(): request}
	return exchange, blobs, nil
}

// Commitment is the transfer commitment of this binding alone.
func (b *ReviewedBinding) Commitment() (string, error) {
	exchange, _, err := b.Encoded()
	if err != nil {
		return "", err
	}
	return exchange.GetTransferSha256(), nil
}

// Matches reports whether the permission covers exactly this binding.
func (p ReviewedPermission) Matches(b *ReviewedBinding) bool {
	commitment, err := b.Commitment()
	return err == nil && p.Transfer == commitment && p.Proof == b.Proof && p.Deployment == b.Deployment && p.Tool == b.Tool
}

// CheckLayout requires every approved output to map into the result file or
// beneath the member directory of this layout.
func (b *ReviewedBinding) CheckLayout(layout ReviewedLayout) error {
	if err := b.validate(); err != nil {
		return err
	}
	if err := layout.Validate(); err != nil {
		return err
	}
	for _, out := range b.Outputs {
		if out.Private != layout.Result && !strings.HasPrefix(out.Private, layout.Members+"/") {
			return ErrReviewed
		}
	}
	return nil
}

// Authorize is the only gate for reviewed work. The binding must be complete,
// the grant's request must be byte-identical to the approved request, the fence
// must name the approved attempt, and the permission must cover this binding.
func (b *ReviewedBinding) Authorize(grant Grant, fence *wire.Fence, permission *ReviewedPermission) error {
	if err := b.validate(); err != nil {
		return err
	}
	approved, err := b.Request.encode()
	if err != nil {
		return err
	}
	if grant.Request == nil {
		return ErrReviewedSubstitution
	}
	actual, err := proto.MarshalOptions{Deterministic: true}.Marshal(grant.Request)
	if err != nil || !bytes.Equal(actual, approved) {
		return ErrReviewedSubstitution
	}
	if fence.GetRequestId() != b.Request.RequestID || fence.GetAttemptId() != b.Request.AttemptID {
		return ErrReviewedSubstitution
	}
	if permission == nil || !permission.Matches(b) {
		return ErrReviewedPermission
	}
	return nil
}

func blobFor(data []byte) *wire.Blob {
	sum := sha256.Sum256(data)
	return &wire.Blob{Sha256: hex.EncodeToString(sum[:]), SizeBytes: int64(len(data))}
}

func validCommit(value string) bool {
	return len(value) == 40 && strings.Trim(value, "0123456789abcdef") == ""
}

func logicalPath(name string) bool { return name != "." && fs.ValidPath(name) }
