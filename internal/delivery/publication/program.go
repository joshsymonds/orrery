package publication

import (
	"context"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
)

// Capture runs the program at the destination.
func (t Target) Capture(ctx context.Context, argv []string) (capture.Result, error) {
	return capture.Run(ctx, filepath.Dir(t.Destination), argv) //nolint:wrapcheck // The baseline the tests fail on.
}
