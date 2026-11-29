package enginehost

import (
	"context"
	"errors"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store"
)

// Leave leaves the briefs, the captured runs by id, unattached for the caller session, for reason, and returns the
// runs it left, as stored. It is not implemented yet, so it returns an error matching errors.ErrUnsupported.
func (*Evidence) Leave(_ context.Context, _, _ string, _ []string) ([]store.EvidenceRun, error) {
	return []store.EvidenceRun{}, fmt.Errorf("leave evidence: %w", errors.ErrUnsupported)
}
