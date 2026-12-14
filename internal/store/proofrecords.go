package store

import (
	"context"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
	"github.com/joshsymonds/orrery/internal/proof"
)

var (
	_ proof.Appender      = (*Store)(nil)
	_ proof.Reader        = (*Store)(nil)
	_ proof.ArtifactGuard = (*Store)(nil)
)

// AppendProofs fails closed until the trusted graph writer is installed.
func (*Store) AppendProofs(context.Context, proof.Append) (proof.Receipt, error) {
	return proof.Receipt{}, proof.ErrUnavailable
}

// ReadProofs refuses a read rather than returning an apparently empty graph.
func (*Store) ReadProofs(context.Context, proof.Access, *v1.ProofsGetRequest) (*v1.ProofsGetResponse, error) {
	return nil, proof.ErrUnavailable
}

// AuthorizeProofArtifact must not treat an unavailable index as an unlinked run.
func (*Store) AuthorizeProofArtifact(context.Context, proof.Access, *v1.ProofRecord_Output) error {
	return proof.ErrUnavailable
}
