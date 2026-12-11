package store

import (
	"context"
	"fmt"

	"github.com/joshsymonds/orrery/internal/store/sqlcgen"
)

// StepWorked reports whether the step id's session did work: it stored a tool call block, or an assistant block
// that carries no API error. A session whose only assistant blocks carry an API error, such as the refusal of an
// oversized prompt, did none.
func (s *Store) StepWorked(ctx context.Context, id string) (bool, error) {
	worked, err := sqlcgen.New(s.read).HasStepWork(ctx, id)
	if err != nil {
		return false, fmt.Errorf("read whether step %s did work: %w", id, err)
	}
	return worked != 0, nil
}
