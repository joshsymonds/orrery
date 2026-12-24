package publication

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/joshsymonds/orrery/internal/delivery/capture"
)

// Capture observes the installed behavior, including path-dependent behavior.
// Verification brackets the command. It cannot exclude a transient replacement
// that leaves no trace at either endpoint.
func (t Target) Capture(ctx context.Context, argv []string) (capture.Result, error) {
	unseen := capture.Result{ExitCode: -1}
	if len(argv) == 0 || argv[0] != t.Destination {
		return unseen, fmt.Errorf("publication: the command must start with the destination %s", t.Destination)
	}
	program, err := t.resolve(ctx)
	if err != nil {
		return unseen, err
	}
	before, err := t.observe(program)
	if err != nil {
		return unseen, err
	}
	if !before.confirmed {
		source := fmt.Sprintf("%q of revision %s", t.Artifact, t.Revision)
		if t.Package != "" {
			source = "package " + t.Digest
		}
		return unseen, fmt.Errorf(
			"publication: %s does not hold %s as a program its owner can run", t.Destination, source)
	}
	result, err := capture.Run(ctx, filepath.Dir(t.Destination), argv)
	if err != nil {
		return result, fmt.Errorf("publication: run %s: %w", t.Destination, err)
	}
	after, err := t.observe(program)
	if err != nil || !after.confirmed || !before.same(after) {
		return result, errors.Join(ErrUncertain, err)
	}
	return result, nil
}
