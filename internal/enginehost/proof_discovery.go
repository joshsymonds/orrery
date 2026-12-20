package enginehost

import (
	"context"
	"errors"
	"fmt"
	"strings"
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
	key, receiver string,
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
		if p.err != nil {
			return nil, &discoveryError{p, receiver}
		}
		return proto.CloneOf(p.result), nil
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

// Each receiver still fails independently. Only errors from the very same
// concurrent probe may share a diagnostic, even if two probes fail alike.
type discoveryError struct {
	probe    *recipeProbe
	receiver string
}

func (e *discoveryError) Error() string { return e.probe.err.Error() }
func (e *discoveryError) Unwrap() error { return e.probe.err }

// Delivery joins receivers, each of which joins its reports. Group only an
// unbroken chain of wrappers leading to one probe. Keep other causes intact,
// including a measurement and several removals failing within that probe.
func deliveryErrors(err error) error {
	if _, ok := errors.AsType[*discoveryError](err); !ok {
		return err
	}
	var causes []error
	receivers := make(map[*recipeProbe][]string)
	indices := make(map[*recipeProbe]int)
	var collect func(error)
	collect = func(branch error) {
		if joined, ok := any(branch).(interface{ Unwrap() []error }); ok {
			for _, child := range joined.Unwrap() {
				collect(child)
			}
			return
		}
		if failed := singleDiscoveryError(branch); failed != nil {
			probe := failed.probe
			receivers[probe] = append(receivers[probe], failed.receiver)
			if _, seen := indices[probe]; seen {
				return
			}
			indices[probe] = len(causes)
		}
		causes = append(causes, branch)
	}
	collect(err)
	for probe, names := range receivers {
		if len(names) > 1 {
			group := &discoveryError{probe, strings.Join(names, ", ")}
			causes[indices[probe]] = fmt.Errorf("discovery for %s: %w", group.receiver, group)
		}
	}
	// Offer and stage wrappers must still lead to the probe at the next
	// join. A one-child errors.Join would hide it from errors.Unwrap.
	if len(causes) == 1 {
		return causes[0]
	}
	return errors.Join(causes...)
}

// Unwrap stops at a join, whose other branches must stay visible.
func singleDiscoveryError(err error) *discoveryError {
	for cause := err; cause != nil; cause = errors.Unwrap(cause) {
		if failed, ok := any(cause).(*discoveryError); ok {
			return failed
		}
	}
	return nil
}
