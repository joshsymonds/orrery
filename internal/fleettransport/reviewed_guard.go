package fleettransport

import (
	"bytes"
	"context"
	"fmt"
	"io"

	"google.golang.org/protobuf/proto"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// attestReviewed checks a manifest's reviewed descriptor against a permission
// derived independently of the manifest. Both must be absent for ordinary work;
// a descriptor needs a permission whose transfer commitment it reproduces. A
// side without the approved binding can check only this commitment.
func attestReviewed(manifest *wire.Manifest, permission *ReviewedPermission) error {
	descriptor := manifest.GetReviewed()
	if descriptor == nil {
		if permission != nil {
			return ErrReviewedPermission
		}
		return nil
	}
	if permission == nil || checkReviewed(descriptor) != nil {
		return ErrReviewedPermission
	}
	commitment, err := reviewedCommitment(descriptor)
	if err != nil || commitment != descriptor.GetTransferSha256() || permission.Transfer != commitment {
		return ErrReviewedPermission
	}
	return nil
}

// reviewedAccess is the controller's gate for reviewed work. A session with no
// approved binding is ordinary: it refuses any permission and any descriptor.
// With a binding, the permission must match it, the built descriptor must be
// exactly its exchange, and the grant and fence must authorize it.
func (x *exchange) reviewedAccess(access Access) error {
	manifest, fence := x.Plan.Manifest, x.Plan.Fence
	binding := x.reviewed
	if binding == nil {
		if access.Reviewed != nil || manifest.GetReviewed() != nil {
			return ErrReviewedPermission
		}
		return nil
	}
	if access.Reviewed == nil || !access.Reviewed.Matches(binding) {
		return ErrReviewedPermission
	}
	if manifest == nil && fence == nil {
		// Before the build there is no descriptor or fence to compare yet.
		return nil
	}
	exchange, _, err := binding.Encoded()
	if err != nil || manifest == nil || fence == nil || !proto.Equal(manifest.GetReviewed(), exchange) {
		return ErrReviewed
	}
	return binding.Authorize(x.Grant, fence, access.Reviewed)
}

// reviewedCommitment recomputes the transfer commitment that Encoded set, which
// is the digest of the exchange with its commitment field empty.
func reviewedCommitment(descriptor *wire.ReviewedExchange) (string, error) {
	bare, ok := proto.Clone(descriptor).(*wire.ReviewedExchange)
	if !ok {
		return "", ErrReviewed
	}
	bare.TransferSha256 = ""
	return messageDigest(bare)
}

// reviewedBlobs serves the two reviewed blobs of an approved binding by digest
// and defers every other digest to the builder's blobs.
type reviewedBlobs struct {
	Blobs
	exact map[string][]byte
}

func (b reviewedBlobs) Open(ctx context.Context, digest string) (io.ReadCloser, error) {
	if data, ok := b.exact[digest]; ok {
		return io.NopCloser(bytes.NewReader(data)), nil
	}
	reader, err := b.Blobs.Open(ctx, digest)
	if err != nil {
		return reader, fmt.Errorf("open blob: %w", err)
	}
	return reader, nil
}
