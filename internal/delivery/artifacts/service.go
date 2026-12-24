package artifacts

import (
	"context"
	"os"

	"github.com/joshsymonds/orrery/internal/clock"
)

// Config supplies what a Service works with.
type Config struct {
	Ledger   Ledger
	Commands Commands
	// Source is trusted storage. It may be nil where every artifact is built.
	Source Source
	// Holdings keeps the verified content on the controller.
	Holdings *Directory
	// Staging is an existing private directory where a build leaves its output for the controller.
	Staging string
	// Clock is the wall clock when nil.
	Clock clock.Clock
}

// Service coordinates artifacts.
type Service struct{ Config }

// New returns a Service. It holds no state that a restart would lose.
func New(c Config) (*Service, error) { return &Service{Config: c}, nil }

// Request records what is wanted.
func (s *Service) Request(_ context.Context, _ Request) (Record, error) { return Record{}, errUnbuilt }

// Advance performs what the Record owes.
func (s *Service) Advance(_ context.Context, _ string) (Record, error) { return Record{}, errUnbuilt }

// Retry permits one new build.
func (s *Service) Retry(_ context.Context, _, _ string) (Record, error) { return Record{}, errUnbuilt }

// Distribute carries the artifact to each destination.
func (s *Service) Distribute(_ context.Context, _, _ string, _ map[string]Destination) (Record, error) {
	return Record{}, errUnbuilt
}

// Open returns the verified content.
func (s *Service) Open(_ context.Context, _, _ string) (*os.File, error) { return nil, errUnbuilt }
