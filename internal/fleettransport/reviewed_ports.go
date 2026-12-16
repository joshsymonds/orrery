package fleettransport

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"

	wire "github.com/joshsymonds/orrery/internal/gen/orrery/fleettransport/v1"
)

// ReviewedPermitter is the Authority seam that derives the permission for one
// grant from approval facts checked independently of the binding it receives.
// A nil permitter never authorizes reviewed work.
type ReviewedPermitter interface {
	Permit(context.Context, Grant, *ReviewedBinding) (*ReviewedPermission, error)
}

// PermitReviewed returns nil for ordinary work. Reviewed work needs a complete
// binding (checked before the permitter runs) and a non-nil permission.
func PermitReviewed(
	ctx context.Context,
	permitter ReviewedPermitter,
	grant Grant,
	binding *ReviewedBinding,
) (*ReviewedPermission, error) {
	if binding == nil {
		return nil, nil
	}
	if err := binding.validate(); err != nil {
		return nil, err
	}
	if permitter == nil {
		return nil, ErrReviewedPermission
	}
	permission, err := permitter.Permit(ctx, grant, binding)
	if err != nil {
		return nil, fmt.Errorf("permit reviewed work: %w", err)
	}
	if permission == nil {
		return nil, ErrReviewedPermission
	}
	return permission, nil
}

// CheckReviewedInstall requires reviewed work to name the installed reporter
// root and a layout that holds every approved output. Ordinary work is unaffected.
func CheckReviewedInstall(installed Installed, binding *ReviewedBinding) error {
	if binding == nil {
		return nil
	}
	if installed.Reviewed == nil || installed.Reviewed.Root != installed.Reports {
		return ErrReviewed
	}
	return binding.CheckLayout(*installed.Reviewed)
}

// ReadReviewedBlob reads one reviewed blob through the existing Blobs port and
// returns its bytes only after the exact size and digest match. Caller-supplied
// blobs are never trusted by name alone.
func ReadReviewedBlob(ctx context.Context, blobs Blobs, blob *wire.Blob) ([]byte, error) {
	if blobs == nil || !positiveBlob(blob) {
		return nil, ErrReviewed
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("read reviewed blob: %w", err)
	}
	reader, err := blobs.Open(ctx, blob.GetSha256())
	if err != nil {
		return nil, fmt.Errorf("open reviewed blob: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(reader, blob.GetSizeBytes()+1))
	closeErr := reader.Close()
	if readErr != nil {
		return nil, fmt.Errorf("read reviewed blob: %w", readErr)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("close reviewed blob: %w", closeErr)
	}
	if int64(len(data)) != blob.GetSizeBytes() {
		return nil, ErrReviewed
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != blob.GetSha256() {
		return nil, ErrReviewed
	}
	return data, nil
}
