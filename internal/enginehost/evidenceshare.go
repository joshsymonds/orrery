package enginehost

import (
	"context"
	"errors"
	"fmt"
)

// ListCaptures returns one rendered line per capture at commit, for the caller session. It is not implemented yet,
// so it returns an error matching errors.ErrUnsupported.
func (*Evidence) ListCaptures(_ context.Context, _, _ string) ([]string, error) {
	return []string{}, fmt.Errorf("list captures: %w", errors.ErrUnsupported)
}
