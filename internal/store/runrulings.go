package store

import (
	"context"
	"errors"
	"time"
)

// RunRuling is one ruling made on a grant's run: what was chosen, who chose it, and the line that woke the ruling.
type RunRuling struct {
	// ID is the ruling's id, set by AddRunRuling.
	ID int64
	// Grant is the id of the grant the ruling was made on.
	Grant string
	// Epic and Task name the work the ruling was for; each is empty when it was for none.
	Epic string
	Task string
	// At is when the ruling was made.
	At time.Time
	// Who is who made the ruling, and Woke the line that woke it; Woke is empty when none did.
	Who  string
	Woke string
	// Choice is what the ruling chose and Reason why it chose it; Reason is empty when none was given.
	Choice string
	Reason string
	// NextLook is when the grant's run is next to be looked at; zero for none.
	NextLook time.Time
}

// AddRunRuling records one ruling and returns its id. It is not built yet and returns an error.
func (s *Store) AddRunRuling(_ context.Context, _ RunRuling) (int64, error) {
	return 0, errors.New("add run ruling: not built yet")
}

// RunRulings returns the rulings made on a grant, newest first. It is not built yet and returns an error.
func (s *Store) RunRulings(_ context.Context, _ string) ([]RunRuling, error) {
	return nil, errors.New("list run rulings: not built yet")
}
