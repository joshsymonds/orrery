package enginehost

import (
	"context"
	"fmt"
	"sync"

	"google.golang.org/protobuf/proto"

	v1 "github.com/joshsymonds/orrery/internal/gen/orrery/v1"
)

// RecipeDiscovery shares concurrent probes of the same reviewed request.
// Nothing survives completion. A later Apply, Check or restart probes again.
type RecipeDiscovery struct {
	mu     sync.Mutex
	active map[string]*recipeProbe
}

type recipeProbe struct {
	ready   chan struct{}
	cancel  context.CancelFunc
	callers int
	result  *v1.ProofRecord_Manifest
	err     error
}

func (d *RecipeDiscovery) resolve(
	ctx context.Context,
	key string,
	measure func(context.Context) (*v1.ProofRecord_Manifest, error),
) (*v1.ProofRecord_Manifest, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("discover: %w", err)
	}
	d.mu.Lock()
	p := d.active[key]
	if p == nil {
		if d.active == nil {
			d.active = make(map[string]*recipeProbe)
		}
		shared, cancel := context.WithCancel(context.WithoutCancel(ctx))
		p = &recipeProbe{ready: make(chan struct{}), cancel: cancel}
		d.active[key] = p
		go func() {
			defer cancel()
			p.result, p.err = measure(shared)
			d.mu.Lock()
			if d.active[key] == p {
				delete(d.active, key)
			}
			close(p.ready)
			d.mu.Unlock()
		}()
	}
	p.callers++
	d.mu.Unlock()
	select {
	case <-p.ready:
		return proto.CloneOf(p.result), p.err
	case <-ctx.Done():
		d.mu.Lock()
		p.callers--
		if p.callers == 0 && d.active[key] == p {
			delete(d.active, key)
			p.cancel()
		}
		d.mu.Unlock()
		return nil, fmt.Errorf("discover: %w", ctx.Err())
	}
}
