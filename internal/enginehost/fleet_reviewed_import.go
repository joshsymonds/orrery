package enginehost

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"

	"google.golang.org/protobuf/proto"

	"github.com/joshsymonds/orrery/internal/fleet"
	ft "github.com/joshsymonds/orrery/internal/fleettransport"
	fv "github.com/joshsymonds/orrery/internal/gen/orrery/fleet/v1"
	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ErrReviewedReturn means the committed reviewed return fails transport integrity: its fence, records, receipt, member
// identities or member bytes do not verify. It says nothing about whether the proof passed. A whole return whose inner
// outcome is negative imports without this error.
var ErrReviewedReturn = errors.New("committed reviewed return does not verify")

// ReviewedExpectedFile is one output the reviewed selector expects, named independently of the committed receipt: its
// path, its committed artifact ID, and the exact size and SHA-256 of its bytes.
type ReviewedExpectedFile struct {
	Path       string
	ArtifactID string
	Size       int64
	Sha256     string
}

// ReviewedImported is a verified committed return. Files hold the exact authorized member bytes. Result and Readings are the
// full committed records, and Receipt keeps its stream blobs as metadata only: stream tails and diagnostics are never read
// here, so they cannot stand in for a member.
type ReviewedImported struct {
	Digest   string
	Fence    *wire.Fence
	Receipt  *wire.Receipt
	Result   *fv.FleetRecord
	Readings *fv.FleetRecord
	Files    map[string][]byte
}

// reviewedResults is the committed-return reader the import needs. FleetTransport satisfies it, so the import takes no
// other part of the transport.
type reviewedResults interface {
	ReadResult(context.Context, ft.Key) (ft.Committed, error)
	OpenResult(context.Context, ft.Key, string) (io.ReadCloser, error)
}

// importReviewed verifies one committed attempt, binds it to the durable placement, makes its exact bytes available to consume,
// and then commits the receipt exactly once through the ports. The selector must be reopened in this process and the attempt
// must be the one the selector names. Nothing is accepted before every check and the binding pass, and the binding runs
// before consume sees a byte. If consume or the commit fails, the import returns the error and a replay verifies the same
// committed attempt again, so consume must accept one receipt more than once.
func importReviewed(
	ctx context.Context,
	ports ReviewedPorts,
	results reviewedResults,
	sel ReviewedSelector,
	attempt fleet.AttemptFence,
	expected []ReviewedExpectedFile,
	consume func(context.Context, ReviewedImported) error,
) (ReviewedImported, error) {
	if !ports.complete() || !sel.authorized() || !sel.Identity.complete() || consume == nil {
		return ReviewedImported{}, ErrReviewedAuthority
	}
	if !completeFence(attempt) || attempt.RequestID != sel.Identity.Request {
		return ReviewedImported{}, ErrReviewedSubstitution
	}
	key := transportKey(attempt)
	commit, err := results.ReadResult(ctx, key)
	if err != nil {
		return ReviewedImported{}, errors.Join(ErrReviewedReturn, fmt.Errorf("read committed result: %w", err))
	}
	if err := verifyReviewedRecords(commit, attempt); err != nil {
		return ReviewedImported{}, err
	}
	files, err := verifyReviewedMembers(ctx, results, key, commit, expected)
	if err != nil {
		return ReviewedImported{}, err
	}
	// The members were read after the first commit, so the whole return must still be the same one before anything is consumed.
	if reread, err := results.ReadResult(ctx, key); err != nil || !sameReviewedCommit(commit, reread) {
		return ReviewedImported{}, errors.Join(ErrReviewedReturn, err)
	}
	digest, err := ft.ReceiptSHA256(commit.Fence, commit.Receipt)
	if err != nil {
		return ReviewedImported{}, errors.Join(ErrReviewedReturn, err)
	}
	imported := ReviewedImported{
		Digest:   digest,
		Fence:    commit.Fence,
		Receipt:  commit.Receipt,
		Result:   commit.Result,
		Readings: commit.Readings,
		Files:    files,
	}
	if err := ports.Accept(ctx, sel, imported); err != nil {
		return ReviewedImported{}, err
	}
	if err := consume(ctx, imported); err != nil {
		return ReviewedImported{}, fmt.Errorf("consume verified return: %w", err)
	}
	if err := ports.Commit(ctx, sel, imported); err != nil {
		return ReviewedImported{}, err
	}
	return imported, nil
}

// verifyReviewedRecords checks the fence against the attempt, then the result and readings records against the fence and
// against the receipt that carries the same records. It does not read the outcome: that is proof, not transport.
func verifyReviewedRecords(commit ft.Committed, attempt fleet.AttemptFence) error {
	if !matchingFence(commit.Fence, attempt) || commit.Receipt == nil || commit.Result == nil ||
		commit.Readings == nil ||
		commit.Result.GetResult() == nil ||
		commit.Readings.GetReadings() == nil ||
		commit.Result.RequestId != attempt.RequestID ||
		commit.Readings.RequestId != attempt.RequestID ||
		commit.Result.RecordId == "" ||
		commit.Readings.RecordId == "" ||
		!proto.Equal(commit.Receipt.Result, commit.Result.GetResult()) ||
		!proto.Equal(commit.Receipt.Readings, commit.Readings.GetReadings()) {
		return ErrReviewedReturn
	}
	return nil
}

// verifyReviewedMembers matches the receipt's return artifacts one-to-one with the expected identities and the result's
// evidence, then reopens each member by its committed artifact ID and checks its exact size and hash.
func verifyReviewedMembers(
	ctx context.Context,
	results reviewedResults,
	key ft.Key,
	commit ft.Committed,
	expected []ReviewedExpectedFile,
) (map[string][]byte, error) {
	seenPath := make(map[string]bool, len(expected))
	seenID := make(map[string]bool, len(expected))
	for _, want := range expected {
		// Equal counts do not make a bijection: a repeated expectation would stand in for a missing output.
		if seenPath[want.Path] || seenID[want.ArtifactID] {
			return nil, ErrReviewedReturn
		}
		seenPath[want.Path], seenID[want.ArtifactID] = true, true
	}
	byPath := make(map[string]*wire.Artifact, len(commit.Receipt.Artifacts))
	for _, artifact := range commit.Receipt.Artifacts {
		path := artifact.GetOutput().GetPath()
		if _, dup := byPath[path]; dup {
			return nil, ErrReviewedReturn
		}
		byPath[path] = artifact
	}
	byID := make(map[string]*fv.FleetEvidence, len(commit.Result.Evidence))
	for _, ref := range commit.Result.Evidence {
		if _, dup := byID[ref.GetArtifactId()]; dup {
			return nil, ErrReviewedReturn
		}
		byID[ref.GetArtifactId()] = ref
	}
	if len(byPath) != len(expected) || len(byID) != len(expected) {
		return nil, ErrReviewedReturn
	}
	files := make(map[string][]byte, len(expected))
	for _, want := range expected {
		artifact := byPath[want.Path]
		if artifact == nil || artifact.GetOutput().GetDelivery() != wire.Delivery_DELIVERY_RETURN ||
			!fleet.ValidSnapshotPath(want.Path) || want.Size < 0 {
			return nil, ErrReviewedReturn
		}
		ref := artifact.GetEvidence()
		if ref.GetArtifactId() != want.ArtifactID || ref.GetSha256() != want.Sha256 ||
			ref.GetSizeBytes() != want.Size ||
			!proto.Equal(byID[want.ArtifactID], ref) {
			return nil, ErrReviewedReturn
		}
		data, err := openReviewedMember(ctx, results, key, want)
		if err != nil {
			return nil, err
		}
		files[want.Path] = data
	}
	return files, nil
}

// openReviewedMember reopens one member by its committed artifact ID and checks it against the expected identity.
func openReviewedMember(
	ctx context.Context,
	results reviewedResults,
	key ft.Key,
	want ReviewedExpectedFile,
) ([]byte, error) {
	data, err := readCommittedMember(ctx, results, key, want.ArtifactID, want.Size, want.Sha256)
	if err != nil {
		return nil, errors.Join(ErrReviewedReturn, err)
	}
	return data, nil
}

// errCommittedMember means a reopened member's exact size or SHA-256 differs from its committed identity.
var errCommittedMember = errors.New("committed member does not match its identity")

// readCommittedMember reopens one member by its committed artifact ID once. It reads at most one byte past the size, so a
// longer member fails the size check instead of being truncated silently. Open and read failures are returned as they are;
// a member that cannot be read completely or whose bytes differ wraps errCommittedMember.
func readCommittedMember(
	ctx context.Context,
	results reviewedResults,
	key ft.Key,
	id string,
	size int64,
	sum string,
) ([]byte, error) {
	reader, err := results.OpenResult(ctx, key, id)
	if err != nil {
		return nil, fmt.Errorf("open committed member: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(reader, size+1))
	closeErr := reader.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return nil, errors.Join(errCommittedMember, err)
	}
	if int64(len(data)) != size || fmt.Sprintf("%x", sha256.Sum256(data)) != sum {
		return nil, errCommittedMember
	}
	return data, nil
}

// sameReviewedCommit reports whether a reread names the same fence, receipt and records as the first read.
func sameReviewedCommit(first, reread ft.Committed) bool {
	return proto.Equal(first.Fence, reread.Fence) && proto.Equal(first.Receipt, reread.Receipt) &&
		proto.Equal(first.Result, reread.Result) && proto.Equal(first.Readings, reread.Readings)
}
