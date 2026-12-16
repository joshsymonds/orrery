package proof

import (
	"context"
	"fmt"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// Version is the supported declaration, record and inspection version.
const Version = 1

// Record uses the same typed operation envelopes on disk and in inspection.
type Record = v1.ProofRecord

// CheckVersion rejects absent and unsupported versions before interpreting the payload.
func CheckVersion(version uint32) error {
	if version != Version {
		return fmt.Errorf("%w: %d", ErrUnsupportedVersion, version)
	}
	return nil
}

// ProtocolError is a stable category for errors.Is across storage and transport.
type ProtocolError string

// ProtocolErrors deliberately carry no artifact contents or principal details.
const (
	ErrUnsupportedVersion ProtocolError = "unsupported proof version"
	ErrInvalid            ProtocolError = "invalid proof"
	ErrNotFound           ProtocolError = "proof not found"
	ErrForbidden          ProtocolError = "proof access denied"
	ErrStale              ProtocolError = "stale proof snapshot or generation"
	ErrConflict           ProtocolError = "conflicting proof identity"
	ErrOutstanding        ProtocolError = "proof outstanding for planner"
	ErrMissingProgress    ProtocolError = "proof progress missing"
	ErrUnavailable        ProtocolError = "proof service unavailable"
	ErrIntegrity          ProtocolError = "proof integrity failure"
)

func (failure ProtocolError) Error() string { return string(failure) }

// Encode serializes one immutable v1 envelope, not a judgment of its contents.
func Encode(record *Record) ([]byte, error) {
	if err := checkRecord(record); err != nil {
		return nil, err
	}
	data, err := proto.Marshal(record)
	if err != nil {
		return nil, fmt.Errorf("%w: encode record: %w", ErrInvalid, err)
	}
	return data, nil
}

// Decode keeps unknown additive fields but never interprets an unknown payload as success.
func Decode(data []byte) (*Record, error) {
	record := new(Record)
	if err := proto.Unmarshal(data, record); err != nil {
		return nil, fmt.Errorf("%w: decode record: %w", ErrInvalid, err)
	}
	if err := checkRecord(record); err != nil {
		return nil, err
	}
	return record, nil
}

func checkRecord(record *Record) error {
	if err := CheckVersion(record.GetVersion()); err != nil {
		return err
	}
	if record.GetId() == "" || record.GetPayload() == nil {
		return ErrInvalid
	}
	if request := record.GetRequest(); request != nil && request.GetOperation() == nil {
		return ErrInvalid
	}
	if decision := record.GetDecision(); decision != nil && decision.GetOperation() == nil {
		return ErrInvalid
	}
	if result := record.GetResult(); result != nil && result.GetOperation() == nil {
		return ErrInvalid
	}
	return nil
}

// ConsumerKey groups fully resolved v1 consumers in memory. It is not a
// portable id, an authority check, or a substitute for verifying membership.
func ConsumerKey(consumer *v1.ProofRecord_Consumer) (string, error) {
	if consumer.GetScope().GetChange() == "" {
		return "", ErrInvalid
	}
	data, err := (proto.MarshalOptions{Deterministic: true}).Marshal(consumer)
	if err != nil {
		return "", fmt.Errorf("%w: encode consumer: %w", ErrInvalid, err)
	}
	return string(data), nil
}

// Append is one trusted, atomic write. WriteID identifies an idempotent
// submission, distinct from the request being answered by the records.
type Append struct {
	Version  uint32
	WriteID  string
	Scope    *v1.ProofRecord_Scope
	Previous int64
	Actor    string
	Records  []*Record
}

// Receipt identifies the committed snapshot and the next Change fence.
type Receipt struct {
	Snapshot string
	Sequence int64
}

// Appender is internal only; no RPC accepts a proof write.
type Appender interface {
	AppendProofs(context.Context, Append) (Receipt, error)
}

// Principal identifies the authenticated session or guarded public caller.
// Never derive it from the request or caller-controlled metadata.
type Principal struct {
	Kind string
	ID   string
}

// Authorizer checks the current principal against each resolved scope. Output
// is non-nil for a byte read, including legacy run access.
type Authorizer interface {
	AuthorizeProof(context.Context, Principal, *v1.ProofRecord_Scope, *v1.ProofRecord_Output) error
}

// ScopeAuthorizer is an Authorizer whose answer does not depend on the output. A write verifying an observation asks it
// once for the scope rather than once per output; every output's content is still checked. Implement it only for a
// policy that ignores the output.
type ScopeAuthorizer interface {
	Authorizer
	AuthorizeProofScope(context.Context, Principal, *v1.ProofRecord_Scope) error
}

// Access is injected by the service on each request, never serialized.
type Access struct {
	// PromptSession binds tokens issued during trusted prompt preparation to
	// the new step. It never changes who must authorize the read.
	PromptSession string
	// Stage narrows internal submissions to a registered lifecycle receiver.
	Stage      StageKey
	Principal  Principal
	Authorizer Authorizer
}

// Reader serves a scoped page, detail, link or verified artifact.
type Reader interface {
	ReadProofs(context.Context, Access, *v1.ProofsGetRequest) (*v1.ProofsGetResponse, error)
}

// ArtifactGuard protects alternate paths to linked run bytes. Only a verified
// unlinked run or a permitted linked output can return nil.
type ArtifactGuard interface {
	AuthorizeProofArtifact(context.Context, Access, *v1.ProofRecord_Output) error
}
