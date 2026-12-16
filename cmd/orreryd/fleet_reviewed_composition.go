package main

import (
	"context"
	"sync/atomic"

	"github.com/joshsymonds/orrery/internal/enginehost"
)

// reviewedComposer supplies the reviewed ports of one composition. The proof coordinator has this method once the enginehost
// writer lands it. Until then no coordinator satisfies the interface, so the source stays refused.
type reviewedComposer interface {
	ReviewedPorts(origins enginehost.FleetOrigins) enginehost.ReviewedPorts
}

type reviewedBinding struct{ composer reviewedComposer }

// reviewedSource is the composition's late-bound reviewed authority. The fleet starts before the proof coordinator exists,
// so the composition is built over this source and its composer is installed afterwards. Callbacks ask the installed
// composer at each call, so ports captured before installation delegate to it once installed. Until then nothing is asked,
// and every callback refuses with enginehost.ErrReviewedAuthority.
type reviewedSource struct {
	binding atomic.Pointer[reviewedBinding]
}

// install binds c when it has the reviewed ports method and is not a nil coordinator. Any other value installs nothing.
func (s *reviewedSource) install(c any) {
	if s == nil {
		return
	}
	if coordinator, ok := c.(*enginehost.ProofCoordinator); ok && coordinator == nil {
		return
	}
	composer, ok := c.(reviewedComposer)
	if !ok {
		return
	}
	s.binding.Store(&reviewedBinding{composer: composer})
}

// installed reports whether a composer has been installed.
func (s *reviewedSource) installed() bool {
	return s != nil && s.binding.Load() != nil
}

// readyPorts returns ports for origins only once a composer is installed. Before that it returns zero ports, so reviewed
// work is refused before any row is read, exactly as a composition without reviewed authority refuses it.
func (s *reviewedSource) readyPorts(origins enginehost.FleetOrigins) enginehost.ReviewedPorts {
	if !s.installed() {
		return enginehost.ReviewedPorts{}
	}
	return s.ports(origins)
}

// ports returns ports for origins whose callbacks ask the installed composer at each call. A nil or uninstalled source
// refuses, and so does a composer whose ports are incomplete.
func (s *reviewedSource) ports(origins enginehost.FleetOrigins) enginehost.ReviewedPorts {
	if s == nil {
		return enginehost.ReviewedPorts{}
	}
	current := func() (enginehost.ReviewedPorts, error) {
		binding := s.binding.Load()
		if binding == nil {
			return enginehost.ReviewedPorts{}, enginehost.ErrReviewedAuthority
		}
		p := binding.composer.ReviewedPorts(origins)
		if p.Reopen == nil || p.Compare == nil || p.Checkpoint == nil || p.VerifyReclaim == nil || p.Bind == nil ||
			p.Consume == nil {
			return enginehost.ReviewedPorts{}, enginehost.ErrReviewedAuthority
		}
		return p, nil
	}
	return enginehost.ReviewedPorts{
		Reopen: func(ctx context.Context, sel enginehost.ReviewedSelector) (enginehost.ReviewedReservation, error) {
			p, err := current()
			if err != nil {
				return enginehost.ReviewedReservation{}, err
			}
			return p.Reopen(ctx, sel)
		},
		Compare: func(ctx context.Context, sel enginehost.ReviewedSelector, placement enginehost.ReviewedPlacement) error {
			p, err := current()
			if err != nil {
				return err
			}
			return p.Compare(ctx, sel, placement)
		},
		Checkpoint: func(ctx context.Context, grant enginehost.ReviewedGrant) error {
			p, err := current()
			if err != nil {
				return err
			}
			return p.Checkpoint(ctx, grant)
		},
		VerifyReclaim: func(ctx context.Context, sel enginehost.ReviewedSelector, placement enginehost.ReviewedPlacement) error {
			p, err := current()
			if err != nil {
				return err
			}
			return p.VerifyReclaim(ctx, sel, placement)
		},
		Bind: func(ctx context.Context, commit enginehost.ReviewedCommit) error {
			p, err := current()
			if err != nil {
				return err
			}
			return p.Bind(ctx, commit)
		},
		Consume: func(ctx context.Context, commit enginehost.ReviewedCommit) error {
			p, err := current()
			if err != nil {
				return err
			}
			return p.Consume(ctx, commit)
		},
	}
}
